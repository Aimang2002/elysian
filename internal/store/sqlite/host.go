package sqlite

import (
	"context"
	"fmt"
	"time"

	"github.com/Aimang2002/operations/internal/core"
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
