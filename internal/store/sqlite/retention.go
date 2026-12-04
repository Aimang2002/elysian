package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Retention (SPEC-0012 3.3): the events and audit tables are cleaned by
// time only, in batches, so that no statement holds the database for long.
// Nothing that is still open lives in them: alerts, approval tickets and
// jobs have their own tables.

// PruneEvents deletes the events recorded before before, at most batch
// rows per statement, and returns how many it deleted. Event ids grow
// with time, so the rows to delete are the ones below the first event at
// or after before; the newest event is always kept, because the bus
// continues numbering after it when the panel restarts.
func (s *Store) PruneEvents(ctx context.Context, before time.Time, batch int) (int64, error) {
	if batch <= 0 {
		return 0, fmt.Errorf("prune events: batch must be positive")
	}
	var bound int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM events WHERE time >= ? ORDER BY id LIMIT 1`, ts(before)).Scan(&bound)
	if errors.Is(err, sql.ErrNoRows) {
		var top sql.NullInt64
		if err := s.db.QueryRowContext(ctx, `SELECT MAX(id) FROM events`).Scan(&top); err != nil {
			return 0, fmt.Errorf("prune events: %w", err)
		}
		bound = top.Int64
	} else if err != nil {
		return 0, fmt.Errorf("prune events: %w", err)
	}
	return pruneBatches(ctx, func() (sql.Result, error) {
		return s.db.ExecContext(ctx, `DELETE FROM events WHERE id IN (SELECT id FROM events WHERE id < ? ORDER BY id LIMIT ?)`, bound, batch)
	}, batch, "events")
}

// PruneAudit deletes the audit records written before before, at most
// batch rows per statement (by the audit_time index), and returns how
// many it deleted.
func (s *Store) PruneAudit(ctx context.Context, before time.Time, batch int) (int64, error) {
	if batch <= 0 {
		return 0, fmt.Errorf("prune audit: batch must be positive")
	}
	return pruneBatches(ctx, func() (sql.Result, error) {
		return s.db.ExecContext(ctx, `DELETE FROM audit WHERE id IN (SELECT id FROM audit WHERE time < ? ORDER BY time LIMIT ?)`, ts(before), batch)
	}, batch, "audit")
}

// pruneBatches runs del until a batch deletes fewer than batch rows.
func pruneBatches(ctx context.Context, del func() (sql.Result, error), batch int, what string) (int64, error) {
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		res, err := del()
		if err != nil {
			return total, fmt.Errorf("prune %s: %w", what, err)
		}
		n, _ := res.RowsAffected()
		total += n
		if n < int64(batch) {
			return total, nil
		}
	}
}
