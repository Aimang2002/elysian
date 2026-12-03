package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

var (
	_ core.ApprovalStore = (*Store)(nil)
	_ core.UsageStore    = (*Store)(nil)
	_ core.SettingsStore = (*Store)(nil)
)

// --- approvals ------------------------------------------------------------------

// SaveApproval implements core.ApprovalStore (insert or replace by id).
func (s *Store) SaveApproval(ctx context.Context, a core.Approval) error {
	body, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("encode approval: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO approvals (id, job_id, state, created_at, expires_at, body) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET state = excluded.state, expires_at = excluded.expires_at, body = excluded.body`,
		a.ID, a.JobID, string(a.State), ts(a.CreatedAt), ts(a.ExpiresAt), string(body))
	if err != nil {
		return fmt.Errorf("save approval %s: %w", a.ID, err)
	}
	return nil
}

func scanApprovals(rows *sql.Rows) ([]core.Approval, error) {
	defer rows.Close()
	out := []core.Approval{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, fmt.Errorf("scan approval: %w", err)
		}
		var a core.Approval
		if err := json.Unmarshal([]byte(body), &a); err != nil {
			return nil, fmt.Errorf("decode approval: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetApproval implements core.ApprovalStore.
func (s *Store) GetApproval(ctx context.Context, id string) (*core.Approval, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT body FROM approvals WHERE id = ?`, id)
	if err != nil {
		return nil, fmt.Errorf("get approval: %w", err)
	}
	list, err := scanApprovals(rows)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, core.Errorf(core.CodeNotFound, "approval %q not found", id)
	}
	return &list[0], nil
}

// ListApprovals implements core.ApprovalStore: newest first.
func (s *Store) ListApprovals(ctx context.Context, q core.ApprovalQuery) ([]core.Approval, error) {
	var where []string
	var args []any
	var states []string
	for _, st := range q.States {
		states = append(states, string(st))
	}
	inClause("state", states, &where, &args)
	if q.BeforeID != "" {
		where = append(where, "(created_at, id) < (SELECT created_at, id FROM approvals WHERE id = ?)")
		args = append(args, q.BeforeID)
	}
	query := `SELECT body FROM approvals`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	limit := q.Limit
	if limit <= 0 || limit > maxListLimit {
		limit = 100
	}
	query += fmt.Sprintf(" ORDER BY created_at DESC, id DESC LIMIT %d", limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list approvals: %w", err)
	}
	return scanApprovals(rows)
}

// CountApprovals implements core.ApprovalStore.
func (s *Store) CountApprovals(ctx context.Context, state core.ApprovalState) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM approvals WHERE state = ?`, string(state)).Scan(&n); err != nil {
		return 0, fmt.Errorf("count approvals: %w", err)
	}
	return n, nil
}

// --- policy usage ---------------------------------------------------------------

// AddUsage implements core.UsageStore.
func (s *Store) AddUsage(ctx context.Context, recs []core.UsageRecord) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("add usage: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, r := range recs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO policy_usage (principal, statement, unit, time) VALUES (?, ?, ?, ?)`,
			r.Principal, r.Statement, r.Unit, ts(r.Time)); err != nil {
			return fmt.Errorf("add usage: %w", err)
		}
	}
	return tx.Commit()
}

// ListUsage implements core.UsageStore.
func (s *Store) ListUsage(ctx context.Context, since time.Time) ([]core.UsageRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT principal, statement, unit, time FROM policy_usage WHERE time > ? ORDER BY time, id`, ts(since))
	if err != nil {
		return nil, fmt.Errorf("list usage: %w", err)
	}
	defer rows.Close()
	var out []core.UsageRecord
	for rows.Next() {
		var r core.UsageRecord
		var t sql.NullString
		if err := rows.Scan(&r.Principal, &r.Statement, &r.Unit, &t); err != nil {
			return nil, fmt.Errorf("scan usage: %w", err)
		}
		r.Time = parseTS(t)
		out = append(out, r)
	}
	return out, rows.Err()
}

// PruneUsage implements core.UsageStore.
func (s *Store) PruneUsage(ctx context.Context, before time.Time) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM policy_usage WHERE time < ?`, ts(before)); err != nil {
		return fmt.Errorf("prune usage: %w", err)
	}
	return nil
}

// --- settings -------------------------------------------------------------------

// GetSetting implements core.SettingsStore.
func (s *Store) GetSetting(ctx context.Context, key string) (string, bool, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("get setting %s: %w", key, err)
	}
	return v, true, nil
}

// SetSetting implements core.SettingsStore.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
		return fmt.Errorf("set setting %s: %w", key, err)
	}
	return nil
}
