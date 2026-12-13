package host

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// Aggregates of the minutes (SPEC-0019 3.2): every 10 minutes and every
// hour, written to the store as each bucket closes and kept in memory for
// the 7-day and 30-day curves, which never read the minutes.
const (
	Step10m = 10 * time.Minute
	Step1h  = time.Hour
	// keep10m is how much of the 10-minute aggregates stays in memory: the
	// 7-day range is the only one that reads them.
	keep10m = 7 * 24 * time.Hour
	// seedWindow is how far back the start-up backfill reaches.
	seedWindow = time.Hour
	// maxCached bounds the encoded responses kept (range x categories).
	maxCached = 16
)

// rollMem is one step's aggregates in memory and how far they are complete.
type rollMem struct {
	pts []point // oldest first
	// to is the end of the last window rolled up (the next bucket to
	// close starts here); zero until the first catch-up.
	to time.Time
}

// cachedSeries is an encoded long-range response and its ETag.
type cachedSeries struct {
	etag string
	body []byte
}

// encodePoint writes a point the way minutes are stored: {"key": [mean] |
// [mean, max]}, the maximum only for gauges and only when it differs.
func encodePoint(p point) ([]byte, error) {
	out := make(map[string][]float64, len(p.mean))
	for k, mean := range p.mean {
		mean = round2(mean)
		mx := round2(p.max[k])
		if m, ok := MetricOf(k); ok && m.Kind == Gauge && mx != mean {
			out[k] = []float64{mean, mx}
			continue
		}
		out[k] = []float64{mean}
	}
	return json.Marshal(out)
}

// decodePoints turns stored rows into points (rows that do not decode are
// skipped and logged).
func (s *Service) decodePoints(rows []core.HostMinute) []point {
	pts := make([]point, 0, len(rows))
	for _, row := range rows {
		m, err := decodeMinute(row.Data)
		if err != nil {
			s.o.Logger.Warn("skip host aggregate", "time", row.Minute, "err", err)
			continue
		}
		p := point{t: row.Minute, mean: make(map[string]float64, len(m)), max: make(map[string]float64, len(m))}
		for k, v := range m {
			if len(v) == 0 {
				continue
			}
			p.mean[k], p.max[k] = v[0], v[0]
			if len(v) > 1 {
				p.max[k] = v[1]
			}
		}
		pts = append(pts, p)
	}
	return pts
}

// initHistory runs once before the first sample: it writes the aggregates
// missing from the store (first start of this version, or buckets that
// closed while the panel was down), loads them into memory, and seeds the
// hour in memory with the stored minutes (SPEC-0019 3.3).
func (s *Service) initHistory(ctx context.Context) {
	if s.o.Store == nil {
		return
	}
	now := s.o.Clock.Now()
	floor := now.Add(-s.o.Retention)
	for _, step := range []time.Duration{Step10m, Step1h} {
		last, ok, err := s.o.Store.LastHostRollup(ctx, step)
		if err != nil {
			s.o.Logger.Warn("read host aggregates", "step", step, "err", err)
			continue
		}
		from := floor.Truncate(step)
		if ok && last.Add(step).After(from) {
			from = last.Add(step)
		}
		// Load what is stored, then catch up from there.
		keep := s.o.Retention
		if step == Step10m {
			keep = min(keep, keep10m)
		}
		rows, err := s.o.Store.HostRollups(ctx, step, now.Add(-keep), from)
		if err != nil {
			s.o.Logger.Warn("read host aggregates", "step", step, "err", err)
			continue
		}
		s.rmu.Lock()
		s.roll[step] = &rollMem{pts: s.decodePoints(rows), to: from}
		s.rmu.Unlock()
		s.closeBuckets(ctx, step, now)
	}
	rows, err := s.o.Store.HostMinutes(ctx, now.Add(-seedWindow), now)
	if err != nil {
		s.o.Logger.Warn("read host minutes", "err", err)
		return
	}
	seed := make([]Sample, 0, len(rows))
	for _, p := range s.decodePoints(rows) {
		seed = append(seed, Sample{Time: p.t, Values: p.mean})
	}
	s.mu.Lock()
	s.seed = seed
	s.mu.Unlock()
}

// closeBuckets writes the aggregates of step whose buckets end by upTo and
// are not written yet: 10 minutes from the stored minutes, an hour from
// the stored 10-minute aggregates. A bucket without any source row is a
// gap and is not written.
func (s *Service) closeBuckets(ctx context.Context, step time.Duration, upTo time.Time) {
	s.rmu.Lock()
	rm := s.roll[step]
	s.rmu.Unlock()
	if rm == nil || s.o.Store == nil {
		return
	}
	from, end := rm.to, upTo.Truncate(step)
	if !end.After(from) {
		return
	}
	var rows []core.HostMinute
	var err error
	if step == Step10m {
		rows, err = s.o.Store.HostMinutes(ctx, from, end)
	} else {
		rows, err = s.o.Store.HostRollups(ctx, Step10m, from, end)
	}
	if err != nil {
		s.o.Logger.Warn("read host aggregate sources", "step", step, "err", err)
		return
	}
	buckets := bucket(s.decodePoints(rows), step)
	out := make([]core.HostMinute, 0, len(buckets))
	for _, b := range buckets {
		data, err := encodePoint(b)
		if err != nil {
			s.o.Logger.Warn("encode host aggregate", "err", err)
			continue
		}
		out = append(out, core.HostMinute{Minute: b.t, Data: data})
	}
	if core.StorageLevelOf(s.o.Storage) < core.StorageLow {
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		err = s.o.Store.SaveHostRollups(wctx, step, out)
		cancel()
		if err != nil {
			s.o.Logger.Warn("save host aggregates", "step", step, "err", err)
			return // try the same window again next time
		}
	}
	s.rmu.Lock()
	rm.pts = append(rm.pts, buckets...)
	rm.to = end
	s.trimLocked(step, upTo)
	clear(s.cache)
	s.rmu.Unlock()
	if step == Step10m {
		s.closeBuckets(ctx, Step1h, upTo)
	}
}

// trimLocked drops the aggregates older than what memory keeps.
func (s *Service) trimLocked(step time.Duration, now time.Time) {
	rm := s.roll[step]
	keep := s.o.Retention
	if step == Step10m {
		keep = min(keep, keep10m)
	}
	cut := now.Add(-keep)
	i := 0
	for i < len(rm.pts) && rm.pts[i].t.Before(cut) {
		i++
	}
	if i > 0 {
		rm.pts = slices.Clone(rm.pts[i:])
	}
}

// rolledPoints returns the aggregates of step that start at or after from.
func (s *Service) rolledPoints(step time.Duration, from time.Time) ([]point, time.Time) {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	rm := s.roll[step]
	if rm == nil {
		return nil, time.Time{}
	}
	i, _ := slices.BinarySearchFunc(rm.pts, from, func(p point, t time.Time) int { return p.t.Compare(t) })
	return slices.Clone(rm.pts[i:]), rm.to
}

// SeriesJSON is GET /host/series for the 7-day and 30-day ranges: the
// encoded response and its ETag, from a cache that a newly closed bucket
// empties (SPEC-0019 3.7). The ETag changes only when a bucket closes.
func (s *Service) SeriesJSON(ctx context.Context, r Range, categories []string) ([]byte, string, error) {
	cats := slices.Clone(categories)
	slices.Sort(cats)
	key := string(r) + "|" + strings.Join(cats, ",")
	s.rmu.Lock()
	if c, ok := s.cache[key]; ok {
		s.rmu.Unlock()
		return c.body, c.etag, nil
	}
	var to time.Time
	if rm := s.roll[r.step()]; rm != nil {
		to = rm.to
	}
	s.rmu.Unlock()
	res, err := s.SeriesFor(ctx, r, categories)
	if err != nil {
		return nil, "", err
	}
	body, err := json.Marshal(res)
	if err != nil {
		return nil, "", fmt.Errorf("encode host series: %w", err)
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	etag := fmt.Sprintf(`W/"%s-%d-%08x"`, r, to.Unix(), h.Sum32())
	s.rmu.Lock()
	if len(s.cache) >= maxCached {
		clear(s.cache)
	}
	s.cache[key] = cachedSeries{etag: etag, body: body}
	s.rmu.Unlock()
	return body, etag, nil
}

// roundFor rounds a long-range value to what is ever shown: whole bytes,
// one decimal for everything else (SPEC-0019 3.7).
func roundFor(unit string, v float64) float64 {
	switch unit {
	case UnitBytes, UnitBytesPerSecond:
		return math.Round(v)
	}
	return math.Round(v*10) / 10
}
