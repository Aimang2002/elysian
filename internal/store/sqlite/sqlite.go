// Package sqlite implements core.StateStore on SQLite using the pure-Go
// modernc.org/sqlite driver (no CGO). The schema is versioned with
// PRAGMA user_version and migrated automatically on Open.
package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Aimang2002/elysian/internal/core"

	_ "modernc.org/sqlite" // database/sql driver "sqlite"
)

// maxListLimit bounds one list query. The API pages by at most 200
// (SPEC-0010); callers that need every row to filter them (visibility)
// ask for up to this many.
const maxListLimit = 100000

// Store is the SQLite state store. It is safe for concurrent use.
type Store struct {
	db    *sql.DB
	clock core.Clock
}

var _ core.StateStore = (*Store)(nil)

// maxOpenConns is the size of the connection pool.
const maxOpenConns = 4

// Open opens (creating if needed) the database at path and migrates it to
// the latest schema version.
func Open(ctx context.Context, path string, clock core.Clock) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(10000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Set("_txlock", "immediate")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	db.SetMaxOpenConns(maxOpenConns)
	s := &Store{db: db, clock: clock}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("restrict database permissions: %w", err)
	}
	return s, nil
}

// SchemaVersion returns the current schema version.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return v, nil
}

// LatestSchemaVersion is the version Open migrates to.
func LatestSchemaVersion() int { return len(migrations) }

func (s *Store) migrate(ctx context.Context) error {
	cur, err := s.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	if cur > len(migrations) {
		return fmt.Errorf("database schema version %d is newer than this binary supports (%d)", cur, len(migrations))
	}
	for v := cur; v < len(migrations); v++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("migrate to v%d: %w", v+1, err)
		}
		if _, err := tx.ExecContext(ctx, migrations[v]); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate to v%d: %w", v+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", v+1)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate to v%d: %w", v+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("migrate to v%d: %w", v+1, err)
		}
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// SetQueryOnly makes every connection refuse writes (on) or accept them
// again (off), with SQLite's query_only pragma. It exists for
// fault-injection tests (SPEC-0013 A5: a failed write never stops the
// panel); the panel itself never calls it.
func (s *Store) SetQueryOnly(ctx context.Context, on bool) error {
	conns := make([]*sql.Conn, 0, maxOpenConns)
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	// Holding every connection of the pool reaches each of them once.
	for range maxOpenConns {
		c, err := s.db.Conn(ctx)
		if err != nil {
			return err
		}
		conns = append(conns, c)
		if _, err := c.ExecContext(ctx, fmt.Sprintf("PRAGMA query_only = %t", on)); err != nil {
			return err
		}
	}
	return nil
}

func ts(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(tsLayout)
}

// tsLayout is fixed-width so that stored times sort correctly as text.
const tsLayout = "2006-01-02T15:04:05.000000000Z07:00"

func parseTS(v sql.NullString) time.Time {
	if !v.Valid || v.String == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, v.String)
	if err != nil {
		return time.Time{}
	}
	return t
}

func jsonText(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode json: %w", err)
	}
	if string(b) == "null" {
		return nil, nil
	}
	return string(b), nil
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// --- events -----------------------------------------------------------------

// AppendEvents implements core.EventLog.
func (s *Store) AppendEvents(ctx context.Context, events []core.Event) error {
	if len(events) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("append events: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO events(id, type, version, time, unit, job_id, actor, data) VALUES (?,?,?,?,?,?,?,?)`)
	if err != nil {
		return fmt.Errorf("append events: %w", err)
	}
	defer stmt.Close()
	for _, e := range events {
		data, err := jsonText(e.Data)
		if err != nil {
			return err
		}
		if _, err := stmt.ExecContext(ctx, int64(e.ID), string(e.Type), e.Version, ts(e.Time), nullStr(e.Unit.String()), nullStr(e.JobID), nullStr(e.Actor), data); err != nil {
			return fmt.Errorf("append event %d: %w", e.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("append events: %w", err)
	}
	return nil
}

// ListEvents implements core.EventLog. Events are returned in id order.
// eventFilter is the WHERE part of an event query for its Unit and Types.
func eventFilter(q core.EventQuery) ([]string, []any) {
	var where []string
	var args []any
	if !q.Unit.IsZero() {
		where = append(where, "unit = ?")
		args = append(args, q.Unit.String())
	}
	if len(q.Types) > 0 {
		ph := make([]string, len(q.Types))
		for i, t := range q.Types {
			ph[i] = "?"
			args = append(args, string(t))
		}
		where = append(where, "type IN ("+strings.Join(ph, ",")+")")
	}
	return where, args
}

// CountEvents implements core.EventLog.
func (s *Store) CountEvents(ctx context.Context, q core.EventQuery) (int, error) {
	where, args := eventFilter(q)
	sqlq := `SELECT COUNT(*) FROM events`
	if len(where) > 0 {
		sqlq += " WHERE " + strings.Join(where, " AND ")
	}
	var n int
	if err := s.db.QueryRowContext(ctx, sqlq, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("count events: %w", err)
	}
	return n, nil
}

func (s *Store) ListEvents(ctx context.Context, q core.EventQuery) ([]core.Event, error) {
	where := []string{"id > ?"}
	args := []any{int64(q.AfterID)}
	if q.BeforeID > 0 {
		where = append(where, "id < ?")
		args = append(args, int64(q.BeforeID))
	}
	fw, fa := eventFilter(q)
	where, args = append(where, fw...), append(args, fa...)
	limit := q.Limit
	if limit <= 0 || limit > 10000 {
		limit = 1000
	}
	args = append(args, limit, max(q.Offset, 0))
	order := "ASC"
	if q.Desc {
		order = "DESC"
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, type, version, time, unit, job_id, actor, data FROM events WHERE `+strings.Join(where, " AND ")+` ORDER BY id `+order+` LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	defer rows.Close()
	var out []core.Event
	for rows.Next() {
		var (
			e                         core.Event
			id                        int64
			typ                       string
			tm, unit, job, actor, dat sql.NullString
		)
		if err := rows.Scan(&id, &typ, &e.Version, &tm, &unit, &job, &actor, &dat); err != nil {
			return nil, fmt.Errorf("list events: %w", err)
		}
		e.ID, e.Type, e.Time, e.JobID, e.Actor = uint64(id), core.EventType(typ), parseTS(tm), job.String, actor.String
		if unit.Valid {
			e.Unit, _ = core.ParseUnitID(unit.String)
		}
		if dat.Valid {
			_ = json.Unmarshal([]byte(dat.String), &e.Data)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// LastEventID implements core.EventLog.
func (s *Store) LastEventID(ctx context.Context) (uint64, error) {
	var id sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(id) FROM events`).Scan(&id); err != nil {
		return 0, fmt.Errorf("last event id: %w", err)
	}
	return uint64(id.Int64), nil
}

// --- jobs -------------------------------------------------------------------

// SaveJob implements core.JobStore (insert or replace).
func (s *Store) SaveJob(ctx context.Context, j *core.Job) error {
	body, err := json.Marshal(j)
	if err != nil {
		return fmt.Errorf("encode job: %w", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("save job: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `INSERT INTO jobs(id, action, state, principal_kind, principal_id, reason, idempotency_key, created_at, finished_at, body)
		VALUES (?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET state=excluded.state, finished_at=excluded.finished_at, body=excluded.body`,
		j.ID, string(j.Action), string(j.State), string(j.Principal.Kind), j.Principal.ID, nullStr(j.Reason), nullStr(j.IdempotencyKey), ts(j.CreatedAt), ts(j.FinishedAt), string(body))
	if err != nil {
		return fmt.Errorf("save job %s: %w", j.ID, err)
	}
	for _, u := range j.Targets {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO job_units(job_id, unit) VALUES (?,?)`, j.ID, u.String()); err != nil {
			return fmt.Errorf("save job %s units: %w", j.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("save job %s: %w", j.ID, err)
	}
	return nil
}

// GetJob implements core.JobStore.
func (s *Store) GetJob(ctx context.Context, id string) (*core.Job, error) {
	var body string
	err := s.db.QueryRowContext(ctx, `SELECT body FROM jobs WHERE id = ?`, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, core.Errorf(core.CodeNotFound, "job %q not found", id)
	}
	if err != nil {
		return nil, fmt.Errorf("get job %s: %w", id, err)
	}
	var j core.Job
	if err := json.Unmarshal([]byte(body), &j); err != nil {
		return nil, fmt.Errorf("decode job %s: %w", id, err)
	}
	return &j, nil
}

// ListJobs implements core.JobStore, newest first.
// jobFilter is the WHERE part of a job query for its Unit and States.
func jobFilter(q core.JobQuery) ([]string, []any) {
	var where []string
	var args []any
	if !q.Unit.IsZero() {
		where = append(where, "id IN (SELECT job_id FROM job_units WHERE unit = ?)")
		args = append(args, q.Unit.String())
	}
	if len(q.States) > 0 {
		ph := make([]string, len(q.States))
		for i, st := range q.States {
			ph[i] = "?"
			args = append(args, string(st))
		}
		where = append(where, "state IN ("+strings.Join(ph, ",")+")")
	}
	return where, args
}

// CountJobs implements core.JobStore.
func (s *Store) CountJobs(ctx context.Context, q core.JobQuery) (int, error) {
	where, args := jobFilter(q)
	sqlq := `SELECT COUNT(*) FROM jobs`
	if len(where) > 0 {
		sqlq += " WHERE " + strings.Join(where, " AND ")
	}
	var n int
	if err := s.db.QueryRowContext(ctx, sqlq, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("count jobs: %w", err)
	}
	return n, nil
}

func (s *Store) ListJobs(ctx context.Context, q core.JobQuery) ([]*core.Job, error) {
	where, args := jobFilter(q)
	if !q.BeforeCreated.IsZero() {
		where = append(where, "(created_at < ? OR (created_at = ? AND id < ?))")
		c := ts(q.BeforeCreated)
		args = append(args, c, c, q.BeforeID)
	}
	sqlq := `SELECT body FROM jobs`
	if len(where) > 0 {
		sqlq += " WHERE " + strings.Join(where, " AND ")
	}
	limit := q.Limit
	if limit <= 0 || limit > maxListLimit {
		limit = 100
	}
	sqlq += " ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?"
	args = append(args, limit, max(q.Offset, 0))
	rows, err := s.db.QueryContext(ctx, sqlq, args...)
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	defer rows.Close()
	var out []*core.Job
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, fmt.Errorf("list jobs: %w", err)
		}
		var j core.Job
		if err := json.Unmarshal([]byte(body), &j); err != nil {
			return nil, fmt.Errorf("decode job: %w", err)
		}
		out = append(out, &j)
	}
	return out, rows.Err()
}

// LookupIdempotencyKey implements core.JobStore.
func (s *Store) LookupIdempotencyKey(ctx context.Context, principalID, key string) (core.IdempotencyRecord, bool, error) {
	var rec core.IdempotencyRecord
	var exp sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT principal_id, key, request_hash, job_id, expires_at FROM idempotency_keys WHERE principal_id = ? AND key = ? AND expires_at >= ?`,
		principalID, key, ts(s.clock.Now())).Scan(&rec.PrincipalID, &rec.Key, &rec.RequestHash, &rec.JobID, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return core.IdempotencyRecord{}, false, nil
	}
	if err != nil {
		return core.IdempotencyRecord{}, false, fmt.Errorf("lookup idempotency key: %w", err)
	}
	rec.ExpiresAt = parseTS(exp)
	return rec, true, nil
}

// ReserveIdempotencyKey implements core.JobStore. Expired records are
// replaced.
func (s *Store) ReserveIdempotencyKey(ctx context.Context, rec core.IdempotencyRecord) (core.IdempotencyRecord, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return core.IdempotencyRecord{}, false, fmt.Errorf("reserve idempotency key: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	now := ts(s.clock.Now())
	if _, err := tx.ExecContext(ctx, `DELETE FROM idempotency_keys WHERE expires_at < ?`, now); err != nil {
		return core.IdempotencyRecord{}, false, fmt.Errorf("reserve idempotency key: %w", err)
	}
	var existing core.IdempotencyRecord
	var exp sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT principal_id, key, request_hash, job_id, expires_at FROM idempotency_keys WHERE principal_id = ? AND key = ?`, rec.PrincipalID, rec.Key).
		Scan(&existing.PrincipalID, &existing.Key, &existing.RequestHash, &existing.JobID, &exp)
	if err == nil {
		existing.ExpiresAt = parseTS(exp)
		return existing, false, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return core.IdempotencyRecord{}, false, fmt.Errorf("reserve idempotency key: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO idempotency_keys(principal_id, key, request_hash, job_id, expires_at) VALUES (?,?,?,?,?)`,
		rec.PrincipalID, rec.Key, rec.RequestHash, rec.JobID, ts(rec.ExpiresAt)); err != nil {
		return core.IdempotencyRecord{}, false, fmt.Errorf("reserve idempotency key: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return core.IdempotencyRecord{}, false, fmt.Errorf("reserve idempotency key: %w", err)
	}
	return rec, true, nil
}

// ReleaseIdempotencyKey implements core.JobStore.
func (s *Store) ReleaseIdempotencyKey(ctx context.Context, principalID, key string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM idempotency_keys WHERE principal_id = ? AND key = ?`, principalID, key); err != nil {
		return fmt.Errorf("release idempotency key: %w", err)
	}
	return nil
}

// --- audit ------------------------------------------------------------------

// AppendAudit implements core.AuditLog.
func (s *Store) AppendAudit(ctx context.Context, e core.AuditEntry) error {
	if e.Time.IsZero() {
		e.Time = s.clock.Now()
	}
	targets, err := jsonText(e.Targets)
	if err != nil {
		return err
	}
	details, err := jsonText(e.Details)
	if err != nil {
		return err
	}
	chain := "|" + strings.Join(e.Principal.ChainList(), "|") + "|"
	_, err = s.db.ExecContext(ctx, `INSERT INTO audit(time, principal_kind, principal_id, principal_name, action, targets, reason, decision, result, job_id, request_id, details, chain)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		ts(e.Time), string(e.Principal.Kind), e.Principal.ID, nullStr(e.Principal.Name), e.Action, targets, nullStr(e.Reason), nullStr(string(e.Decision)), e.Result, nullStr(e.JobID), nullStr(e.RequestID), details, chain)
	if err != nil {
		return fmt.Errorf("append audit: %w", err)
	}
	return nil
}

// ListAudit implements core.AuditLog, newest first.
// CountAudit implements core.AuditLog.
func (s *Store) CountAudit(ctx context.Context, q core.AuditQuery) (int, error) {
	q.BeforeID = 0
	where, args := auditFilter(q)
	sqlq := `SELECT COUNT(*) FROM audit`
	if len(where) > 0 {
		sqlq += " WHERE " + strings.Join(where, " AND ")
	}
	var n int
	if err := s.db.QueryRowContext(ctx, sqlq, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("count audit: %w", err)
	}
	return n, nil
}

func (s *Store) ListAudit(ctx context.Context, q core.AuditQuery) ([]core.AuditEntry, error) {
	where, args := auditFilter(q)
	sqlq := `SELECT id, time, principal_kind, principal_id, principal_name, action, targets, reason, decision, result, job_id, request_id, details, chain FROM audit`
	if len(where) > 0 {
		sqlq += " WHERE " + strings.Join(where, " AND ")
	}
	limit := q.Limit
	if limit <= 0 || limit > maxListLimit {
		limit = 100
	}
	sqlq += " ORDER BY id DESC LIMIT ? OFFSET ?"
	args = append(args, limit, max(q.Offset, 0))
	return s.scanAudit(ctx, sqlq, args)
}

// auditFilter is the WHERE part of an audit query (filters and BeforeID).
func auditFilter(q core.AuditQuery) ([]string, []any) {
	var where []string
	var args []any
	if q.PrincipalID != "" {
		where = append(where, "principal_id = ?")
		args = append(args, q.PrincipalID)
	}
	if !q.Unit.IsZero() {
		where = append(where, "targets LIKE ?")
		args = append(args, `%"`+q.Unit.String()+`"%`)
	}
	if q.BeforeID > 0 {
		where = append(where, "id < ?")
		args = append(args, q.BeforeID)
	}
	if q.JobID != "" {
		where = append(where, "job_id = ?")
		args = append(args, q.JobID)
	}
	if q.Chain != "" {
		// Any member of the chain: "agent:a_1" finds everything the agent
		// did, whoever delegated to it.
		where = append(where, "(chain LIKE ? ESCAPE '\\' OR (chain IS NULL AND principal_kind || ':' || principal_id = ?))")
		esc := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q.Chain)
		args = append(args, "%|"+esc+"|%", q.Chain)
	}
	return where, args
}

func (s *Store) scanAudit(ctx context.Context, sqlq string, args []any) ([]core.AuditEntry, error) {
	rows, err := s.db.QueryContext(ctx, sqlq, args...)
	if err != nil {
		return nil, fmt.Errorf("list audit: %w", err)
	}
	defer rows.Close()
	var out []core.AuditEntry
	for rows.Next() {
		var (
			e                                                        core.AuditEntry
			tm, name, targets, reason, dec, job, req, details, chain sql.NullString
			kind                                                     string
		)
		if err := rows.Scan(&e.ID, &tm, &kind, &e.Principal.ID, &name, &e.Action, &targets, &reason, &dec, &e.Result, &job, &req, &details, &chain); err != nil {
			return nil, fmt.Errorf("list audit: %w", err)
		}
		e.Time, e.Principal.Kind, e.Principal.Name = parseTS(tm), core.PrincipalKind(kind), name.String
		e.Reason, e.Decision, e.JobID, e.RequestID = reason.String, core.Effect(dec.String), job.String, req.String
		if targets.Valid {
			_ = json.Unmarshal([]byte(targets.String), &e.Targets)
		}
		if details.Valid {
			_ = json.Unmarshal([]byte(details.String), &e.Details)
		}
		if c := strings.Trim(chain.String, "|"); c != "" && strings.Contains(c, "|") {
			e.Principal.Chain = strings.Split(c, "|")
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- boots ------------------------------------------------------------------

// SaveBoot implements core.BootStore (insert or update; units untouched).
func (s *Store) SaveBoot(ctx context.Context, b core.BootSession) error {
	extra, err := json.Marshal(bootExtra{Simulated: b.Simulated, JobIDs: b.JobIDs, Summary: b.Summary})
	if err != nil {
		return err
	}
	// A settled session is final: its settled_at and summary never change.
	_, err = s.db.ExecContext(ctx, `INSERT INTO boots(id, started_at, detected_at, settled_at, extra) VALUES (?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET settled_at=COALESCE(boots.settled_at, excluded.settled_at),
		extra=CASE WHEN boots.settled_at IS NULL THEN excluded.extra ELSE boots.extra END`,
		b.ID, ts(b.StartedAt), ts(b.DetectedAt), ts(b.SettledAt), string(extra))
	if err != nil {
		return fmt.Errorf("save boot %s: %w", b.ID, err)
	}
	return nil
}

// SaveBootUnit implements core.BootStore.
func (s *Store) SaveBootUnit(ctx context.Context, bootID string, u core.BootUnit) error {
	var reason any
	if u.ReasonCode != "" || u.SkipCode != "" {
		b, _ := json.Marshal(bootReason{Code: u.ReasonCode, Params: u.ReasonParams, Skip: u.SkipCode})
		reason = string(b)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO boot_units(boot_id, unit, ready_at, outcome, started_at, reason) VALUES (?,?,?,?,?,?)
		ON CONFLICT(boot_id, unit) DO UPDATE SET ready_at=excluded.ready_at, outcome=excluded.outcome,
		started_at=COALESCE(excluded.started_at, boot_units.started_at), reason=excluded.reason`,
		bootID, u.Unit.String(), ts(u.ReadyAt), u.Outcome, ts(u.StartedAt), reason)
	if err != nil {
		return fmt.Errorf("save boot unit: %w", err)
	}
	return nil
}

func (s *Store) bootUnits(ctx context.Context, bootID string) ([]core.BootUnit, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT unit, ready_at, outcome, started_at, reason FROM boot_units WHERE boot_id = ? ORDER BY ready_at, unit`, bootID)
	if err != nil {
		return nil, fmt.Errorf("boot units: %w", err)
	}
	defer rows.Close()
	var out []core.BootUnit
	for rows.Next() {
		var unit string
		var ready, started, reason sql.NullString
		var u core.BootUnit
		if err := rows.Scan(&unit, &ready, &u.Outcome, &started, &reason); err != nil {
			return nil, fmt.Errorf("boot units: %w", err)
		}
		u.Unit, _ = core.ParseUnitID(unit)
		u.ReadyAt = parseTS(ready)
		u.StartedAt = parseTS(started)
		if reason.Valid && reason.String != "" {
			var r bootReason
			if json.Unmarshal([]byte(reason.String), &r) == nil {
				u.ReasonCode, u.ReasonParams, u.SkipCode = r.Code, r.Params, r.Skip
			}
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// bootExtra is the JSON in boots.extra.
type bootExtra struct {
	Simulated bool              `json:"simulated,omitempty"`
	JobIDs    []string          `json:"job_ids,omitempty"`
	Summary   *core.BootSummary `json:"summary,omitempty"`
}

// bootReason is the JSON in boot_units.reason.
type bootReason struct {
	Code   string            `json:"code,omitempty"`
	Params map[string]string `json:"params,omitempty"`
	Skip   string            `json:"skip,omitempty"`
}

func (s *Store) scanBoots(ctx context.Context, query string, args ...any) ([]core.BootSession, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list boots: %w", err)
	}
	var out []core.BootSession
	for rows.Next() {
		var b core.BootSession
		var st, det, set, extra sql.NullString
		if err := rows.Scan(&b.ID, &st, &det, &set, &extra); err != nil {
			rows.Close()
			return nil, fmt.Errorf("list boots: %w", err)
		}
		b.StartedAt, b.DetectedAt, b.SettledAt = parseTS(st), parseTS(det), parseTS(set)
		if extra.Valid && extra.String != "" {
			var x bootExtra
			if json.Unmarshal([]byte(extra.String), &x) == nil {
				b.Simulated, b.JobIDs, b.Summary = x.Simulated, x.JobIDs, x.Summary
			}
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("list boots: %w", err)
	}
	rows.Close()
	for i := range out {
		units, err := s.bootUnits(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Units = units
	}
	return out, nil
}

// GetBoot implements core.BootStore.
func (s *Store) GetBoot(ctx context.Context, id string) (*core.BootSession, error) {
	bs, err := s.scanBoots(ctx, `SELECT id, started_at, detected_at, settled_at, extra FROM boots WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(bs) == 0 {
		return nil, core.Errorf(core.CodeNotFound, "boot %q not found", id)
	}
	return &bs[0], nil
}

// LatestBoot implements core.BootStore; it returns nil, nil when there is
// no boot recorded yet.
func (s *Store) LatestBoot(ctx context.Context) (*core.BootSession, error) {
	bs, err := s.scanBoots(ctx, `SELECT id, started_at, detected_at, settled_at, extra FROM boots ORDER BY detected_at DESC LIMIT 1`)
	if err != nil || len(bs) == 0 {
		return nil, err
	}
	return &bs[0], nil
}

// ListBoots implements core.BootStore, newest first.
func (s *Store) ListBoots(ctx context.Context, limit int) ([]core.BootSession, error) {
	if limit <= 0 || limit > maxListLimit {
		limit = 50
	}
	return s.scanBoots(ctx, `SELECT id, started_at, detected_at, settled_at, extra FROM boots ORDER BY detected_at DESC LIMIT ?`, limit)
}

// --- intents ----------------------------------------------------------------

// LoadIntents implements core.IntentStore.
func (s *Store) LoadIntents(ctx context.Context) (map[core.UnitID]core.Intent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT unit, intent FROM unit_intents`)
	if err != nil {
		return nil, fmt.Errorf("load intents: %w", err)
	}
	defer rows.Close()
	out := map[core.UnitID]core.Intent{}
	for rows.Next() {
		var unit, intent string
		if err := rows.Scan(&unit, &intent); err != nil {
			return nil, fmt.Errorf("load intents: %w", err)
		}
		if id, err := core.ParseUnitID(unit); err == nil {
			out[id] = core.Intent(intent)
		}
	}
	return out, rows.Err()
}

// SaveIntent implements core.IntentStore.
func (s *Store) SaveIntent(ctx context.Context, id core.UnitID, intent core.Intent) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO unit_intents(unit, intent, updated_at) VALUES (?,?,?)
		ON CONFLICT(unit) DO UPDATE SET intent=excluded.intent, updated_at=excluded.updated_at`, id.String(), string(intent), ts(s.clock.Now()))
	if err != nil {
		return fmt.Errorf("save intent: %w", err)
	}
	return nil
}

// DeleteIntent implements core.IntentStore.
func (s *Store) DeleteIntent(ctx context.Context, id core.UnitID) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM unit_intents WHERE unit = ?`, id.String()); err != nil {
		return fmt.Errorf("delete intent: %w", err)
	}
	return nil
}

// ClearIntents implements core.IntentStore.
func (s *Store) ClearIntents(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM unit_intents`); err != nil {
		return fmt.Errorf("clear intents: %w", err)
	}
	return nil
}

// --- discovery ignore list ----------------------------------------------------

// ListIgnored implements core.IgnoreStore.
func (s *Store) ListIgnored(ctx context.Context) ([]core.IgnoredObject, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT provider, name, ignored_at, actor FROM discovered_ignored ORDER BY provider, name`)
	if err != nil {
		return nil, fmt.Errorf("list ignored: %w", err)
	}
	defer rows.Close()
	var out []core.IgnoredObject
	for rows.Next() {
		var o core.IgnoredObject
		var at, actor sql.NullString
		if err := rows.Scan(&o.Provider, &o.Name, &at, &actor); err != nil {
			return nil, fmt.Errorf("list ignored: %w", err)
		}
		o.IgnoredAt, o.Actor = parseTS(at), actor.String
		out = append(out, o)
	}
	return out, rows.Err()
}

// Ignore implements core.IgnoreStore.
func (s *Store) Ignore(ctx context.Context, o core.IgnoredObject) error {
	if o.IgnoredAt.IsZero() {
		o.IgnoredAt = s.clock.Now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO discovered_ignored(provider, name, ignored_at, actor) VALUES (?,?,?,?)
		ON CONFLICT(provider, name) DO UPDATE SET ignored_at=excluded.ignored_at, actor=excluded.actor`,
		o.Provider, o.Name, ts(o.IgnoredAt), nullStr(o.Actor))
	if err != nil {
		return fmt.Errorf("ignore %s/%s: %w", o.Provider, o.Name, err)
	}
	return nil
}

// Unignore implements core.IgnoreStore.
func (s *Store) Unignore(ctx context.Context, provider, name string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM discovered_ignored WHERE provider = ? AND name = ?`, provider, name); err != nil {
		return fmt.Errorf("unignore %s/%s: %w", provider, name, err)
	}
	return nil
}
