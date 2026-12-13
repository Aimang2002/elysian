package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

var _ core.HostMetricsStore = (*Store)(nil)

// SaveHostMinute implements core.HostMetricsStore (a minute written again
// replaces the earlier row).
func (s *Store) SaveHostMinute(ctx context.Context, m core.HostMinute) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO host_minutes(minute, data) VALUES (?, ?)
		ON CONFLICT(minute) DO UPDATE SET data = excluded.data`, m.Minute.Unix(), string(m.Data))
	if err != nil {
		return fmt.Errorf("save host minute: %w", err)
	}
	return nil
}

// HostMinutes implements core.HostMetricsStore.
func (s *Store) HostMinutes(ctx context.Context, from, to time.Time) ([]core.HostMinute, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT minute, data FROM host_minutes WHERE minute >= ? AND minute < ? ORDER BY minute`, from.Unix(), to.Unix())
	if err != nil {
		return nil, fmt.Errorf("list host minutes: %w", err)
	}
	defer rows.Close()
	var out []core.HostMinute
	for rows.Next() {
		var sec int64
		var data string
		if err := rows.Scan(&sec, &data); err != nil {
			return nil, fmt.Errorf("scan host minute: %w", err)
		}
		out = append(out, core.HostMinute{Minute: time.Unix(sec, 0).UTC(), Data: []byte(data)})
	}
	return out, rows.Err()
}

// PruneHostMinutes implements core.HostMetricsStore.
func (s *Store) PruneHostMinutes(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM host_minutes WHERE minute < ?`, before.Unix())
	if err != nil {
		return 0, fmt.Errorf("prune host minutes: %w", err)
	}
	return res.RowsAffected()
}

// SaveHostRollups implements core.HostMetricsStore.
func (s *Store) SaveHostRollups(ctx context.Context, step time.Duration, rows []core.HostMinute) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("save host rollups: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	st, err := tx.PrepareContext(ctx, `INSERT INTO host_rollups(step, bucket, data) VALUES (?, ?, ?)
		ON CONFLICT(step, bucket) DO UPDATE SET data = excluded.data`)
	if err != nil {
		return fmt.Errorf("save host rollups: %w", err)
	}
	defer st.Close()
	sec := int64(step / time.Second)
	for _, r := range rows {
		if _, err := st.ExecContext(ctx, sec, r.Minute.Unix(), string(r.Data)); err != nil {
			return fmt.Errorf("save host rollup: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("save host rollups: %w", err)
	}
	return nil
}

// HostRollups implements core.HostMetricsStore.
func (s *Store) HostRollups(ctx context.Context, step time.Duration, from, to time.Time) ([]core.HostMinute, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT bucket, data FROM host_rollups WHERE step = ? AND bucket >= ? AND bucket < ? ORDER BY bucket`,
		int64(step/time.Second), from.Unix(), to.Unix())
	if err != nil {
		return nil, fmt.Errorf("list host rollups: %w", err)
	}
	defer rows.Close()
	var out []core.HostMinute
	for rows.Next() {
		var sec int64
		var data string
		if err := rows.Scan(&sec, &data); err != nil {
			return nil, fmt.Errorf("scan host rollup: %w", err)
		}
		out = append(out, core.HostMinute{Minute: time.Unix(sec, 0).UTC(), Data: []byte(data)})
	}
	return out, rows.Err()
}

// LastHostRollup implements core.HostMetricsStore.
func (s *Store) LastHostRollup(ctx context.Context, step time.Duration) (time.Time, bool, error) {
	var sec sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT MAX(bucket) FROM host_rollups WHERE step = ?`, int64(step/time.Second)).Scan(&sec)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("last host rollup: %w", err)
	}
	if !sec.Valid {
		return time.Time{}, false, nil
	}
	return time.Unix(sec.Int64, 0).UTC(), true, nil
}

// PruneHostRollups implements core.HostMetricsStore.
func (s *Store) PruneHostRollups(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM host_rollups WHERE bucket < ?`, before.Unix())
	if err != nil {
		return 0, fmt.Errorf("prune host rollups: %w", err)
	}
	return res.RowsAffected()
}
