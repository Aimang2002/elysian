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

var _ core.AlertStore = (*Store)(nil)

// --- alerts -------------------------------------------------------------------

// SaveAlert implements core.AlertStore (insert or replace by id).
func (s *Store) SaveAlert(ctx context.Context, a core.Alert) error {
	body, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("encode alert: %w", err)
	}
	unit := ""
	if !a.Unit.IsZero() {
		unit = a.Unit.String()
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO alerts (id, fingerprint, rule, unit, target, severity, state, starts_at, fired_at, resolved_at, body)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET severity = excluded.severity, state = excluded.state, fired_at = excluded.fired_at,
	resolved_at = excluded.resolved_at, body = excluded.body`,
		a.ID, a.Fingerprint, a.RuleID, nullStr(unit), a.Target, string(a.Severity), string(a.State), ts(a.StartsAt),
		ts(a.FiredAt), ts(a.ResolvedAt), string(body))
	if err != nil {
		return fmt.Errorf("save alert %s: %w", a.ID, err)
	}
	return nil
}

func scanAlertBodies(rows *sql.Rows) ([]core.Alert, error) {
	defer rows.Close()
	out := []core.Alert{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, fmt.Errorf("scan alert: %w", err)
		}
		var a core.Alert
		if err := json.Unmarshal([]byte(body), &a); err != nil {
			return nil, fmt.Errorf("decode alert: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetAlert implements core.AlertStore.
func (s *Store) GetAlert(ctx context.Context, id string) (*core.Alert, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT body FROM alerts WHERE id = ?`, id)
	if err != nil {
		return nil, fmt.Errorf("get alert: %w", err)
	}
	list, err := scanAlertBodies(rows)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, core.Errorf(core.CodeNotFound, "alert %q not found", id)
	}
	return &list[0], nil
}

func inClause(col string, vals []string, where *[]string, args *[]any) {
	if len(vals) == 0 {
		return
	}
	marks := make([]string, len(vals))
	for i, v := range vals {
		marks[i] = "?"
		*args = append(*args, v)
	}
	*where = append(*where, col+" IN ("+strings.Join(marks, ", ")+")")
}

// ListAlerts implements core.AlertStore: newest first (by start time).
func (s *Store) ListAlerts(ctx context.Context, q core.AlertQuery) ([]core.Alert, error) {
	var where []string
	var args []any
	var states []string
	for _, st := range q.States {
		if st == "active" {
			states = append(states, string(core.AlertPending), string(core.AlertFiring), string(core.AlertAcknowledged))
			continue
		}
		states = append(states, string(st))
	}
	inClause("state", states, &where, &args)
	sev := make([]string, len(q.Severities))
	for i, v := range q.Severities {
		sev[i] = string(v)
	}
	inClause("severity", sev, &where, &args)
	inClause("unit", q.Units, &where, &args)
	inClause("rule", q.Rules, &where, &args)
	query := `SELECT body FROM alerts`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY starts_at DESC, id DESC"
	if q.Limit > 0 {
		query += fmt.Sprintf(" LIMIT %d OFFSET %d", q.Limit, max(q.Offset, 0))
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list alerts: %w", err)
	}
	return scanAlertBodies(rows)
}

// AlertsBetween implements core.AlertStore.
func (s *Store) AlertsBetween(ctx context.Context, from, to time.Time) ([]core.Alert, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT body FROM alerts
WHERE (fired_at >= ? AND fired_at < ?) OR (resolved_at >= ? AND resolved_at < ?) ORDER BY fired_at, id`,
		ts(from), ts(to), ts(from), ts(to))
	if err != nil {
		return nil, fmt.Errorf("list alerts between: %w", err)
	}
	return scanAlertBodies(rows)
}

// AppendAlertTimeline implements core.AlertStore.
func (s *Store) AppendAlertTimeline(ctx context.Context, e core.AlertTimelineEntry) error {
	body, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode timeline entry: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO alert_timeline (alert_id, time, kind, body) VALUES (?, ?, ?, ?)`,
		e.AlertID, ts(e.Time), e.Kind, string(body))
	if err != nil {
		return fmt.Errorf("append alert timeline: %w", err)
	}
	return nil
}

// AlertTimeline implements core.AlertStore (oldest first).
func (s *Store) AlertTimeline(ctx context.Context, alertID string) ([]core.AlertTimelineEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, body FROM alert_timeline WHERE alert_id = ? ORDER BY id`, alertID)
	if err != nil {
		return nil, fmt.Errorf("alert timeline: %w", err)
	}
	defer rows.Close()
	out := []core.AlertTimelineEntry{}
	for rows.Next() {
		var id int64
		var body string
		if err := rows.Scan(&id, &body); err != nil {
			return nil, fmt.Errorf("scan timeline: %w", err)
		}
		var e core.AlertTimelineEntry
		if err := json.Unmarshal([]byte(body), &e); err != nil {
			return nil, fmt.Errorf("decode timeline: %w", err)
		}
		e.ID = id
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- silences -----------------------------------------------------------------

// SaveSilence implements core.AlertStore.
func (s *Store) SaveSilence(ctx context.Context, sl core.Silence) error {
	body, err := json.Marshal(sl)
	if err != nil {
		return fmt.Errorf("encode silence: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO silences (id, ends_at, body) VALUES (?, ?, ?)
ON CONFLICT(id) DO UPDATE SET ends_at = excluded.ends_at, body = excluded.body`, sl.ID, ts(sl.EndsAt), string(body))
	if err != nil {
		return fmt.Errorf("save silence: %w", err)
	}
	return nil
}

// DeleteSilence implements core.AlertStore.
func (s *Store) DeleteSilence(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM silences WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete silence: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return core.Errorf(core.CodeNotFound, "silence %q not found", id)
	}
	return nil
}

// ListSilences implements core.AlertStore (by end time).
func (s *Store) ListSilences(ctx context.Context) ([]core.Silence, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT body FROM silences ORDER BY ends_at, id`)
	if err != nil {
		return nil, fmt.Errorf("list silences: %w", err)
	}
	defer rows.Close()
	out := []core.Silence{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, fmt.Errorf("scan silence: %w", err)
		}
		var sl core.Silence
		if err := json.Unmarshal([]byte(body), &sl); err != nil {
			return nil, fmt.Errorf("decode silence: %w", err)
		}
		out = append(out, sl)
	}
	return out, rows.Err()
}

// --- meta ---------------------------------------------------------------------

// GetAlertMeta implements core.AlertStore.
func (s *Store) GetAlertMeta(ctx context.Context, key string) (string, bool, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM alert_meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("get alert meta: %w", err)
	}
	return v, true, nil
}

// SetAlertMeta implements core.AlertStore.
func (s *Store) SetAlertMeta(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO alert_meta (key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	if err != nil {
		return fmt.Errorf("set alert meta: %w", err)
	}
	return nil
}
