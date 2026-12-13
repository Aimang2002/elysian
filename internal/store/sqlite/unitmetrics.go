package sqlite

import (
	"context"
	"fmt"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

var _ core.UnitMetricsStore = (*Store)(nil)

// SaveUnitMinutes implements core.UnitMetricsStore: all rows in one
// transaction.
func (s *Store) SaveUnitMinutes(ctx context.Context, rows []core.UnitMinute) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("save unit minutes: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	st, err := tx.PrepareContext(ctx, `INSERT INTO unit_minutes(unit, minute, cpu, cpu_max, rss, rss_max, cpu_seconds, procs)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(unit, minute) DO UPDATE SET cpu = excluded.cpu, cpu_max = excluded.cpu_max, rss = excluded.rss,
			rss_max = excluded.rss_max, cpu_seconds = excluded.cpu_seconds, procs = excluded.procs`)
	if err != nil {
		return fmt.Errorf("save unit minutes: %w", err)
	}
	defer st.Close()
	for _, r := range rows {
		if _, err := st.ExecContext(ctx, r.Unit, r.Minute.Unix(), r.CPU, r.CPUMax, int64(r.RSS), int64(r.RSSMax), r.CPUSeconds, r.Processes); err != nil {
			return fmt.Errorf("save unit minute: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("save unit minutes: %w", err)
	}
	return nil
}

const unitMinuteCols = `unit, minute, cpu, cpu_max, rss, rss_max, cpu_seconds, procs`

// UnitMinutes implements core.UnitMetricsStore.
func (s *Store) UnitMinutes(ctx context.Context, unit string, from, to time.Time) ([]core.UnitMinute, error) {
	return s.unitMinutes(ctx, `SELECT `+unitMinuteCols+` FROM unit_minutes WHERE unit = ? AND minute >= ? AND minute < ? ORDER BY minute`,
		unit, from.Unix(), to.Unix())
}

// UnitBuckets implements core.UnitMetricsStore: the aggregation runs in
// SQLite, so only the buckets cross into Go. The bare cpu_seconds and procs
// come from the row holding MAX(minute) (SQLite's rule for bare columns).
func (s *Store) UnitBuckets(ctx context.Context, unit string, step time.Duration, from, to time.Time) ([]core.UnitMinute, error) {
	sec := int64(step / time.Second)
	if sec <= 0 {
		return nil, fmt.Errorf("unit buckets: step %v", step)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT (minute / ?) * ? AS b, AVG(cpu), MAX(cpu_max), CAST(AVG(rss) AS INTEGER), MAX(rss_max),
			MAX(minute), cpu_seconds, procs
		FROM unit_minutes WHERE unit = ? AND minute >= ? AND minute < ? GROUP BY b ORDER BY b`,
		sec, sec, unit, from.Unix(), to.Unix())
	if err != nil {
		return nil, fmt.Errorf("list unit buckets: %w", err)
	}
	defer rows.Close()
	var out []core.UnitMinute
	for rows.Next() {
		m := core.UnitMinute{Unit: unit}
		var b, rss, rssMax, last int64
		if err := rows.Scan(&b, &m.CPU, &m.CPUMax, &rss, &rssMax, &last, &m.CPUSeconds, &m.Processes); err != nil {
			return nil, fmt.Errorf("scan unit bucket: %w", err)
		}
		m.Minute, m.RSS, m.RSSMax = time.Unix(b, 0).UTC(), uint64(max(rss, 0)), uint64(max(rssMax, 0))
		out = append(out, m)
	}
	return out, rows.Err()
}

// AllUnitMinutes implements core.UnitMetricsStore.
func (s *Store) AllUnitMinutes(ctx context.Context, from, to time.Time) ([]core.UnitMinute, error) {
	return s.unitMinutes(ctx, `SELECT `+unitMinuteCols+` FROM unit_minutes WHERE minute >= ? AND minute < ? ORDER BY unit, minute`,
		from.Unix(), to.Unix())
}

func (s *Store) unitMinutes(ctx context.Context, q string, args ...any) ([]core.UnitMinute, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list unit minutes: %w", err)
	}
	defer rows.Close()
	var out []core.UnitMinute
	for rows.Next() {
		var m core.UnitMinute
		var sec, rss, rssMax int64
		if err := rows.Scan(&m.Unit, &sec, &m.CPU, &m.CPUMax, &rss, &rssMax, &m.CPUSeconds, &m.Processes); err != nil {
			return nil, fmt.Errorf("scan unit minute: %w", err)
		}
		m.Minute, m.RSS, m.RSSMax = time.Unix(sec, 0).UTC(), uint64(max(rss, 0)), uint64(max(rssMax, 0))
		out = append(out, m)
	}
	return out, rows.Err()
}

// PruneUnitMinutes implements core.UnitMetricsStore.
func (s *Store) PruneUnitMinutes(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM unit_minutes WHERE minute < ?`, before.Unix())
	if err != nil {
		return 0, fmt.Errorf("prune unit minutes: %w", err)
	}
	return res.RowsAffected()
}
