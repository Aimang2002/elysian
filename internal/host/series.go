package host

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"time"
)

// --- minute aggregates ----------------------------------------------------------

type agg struct {
	sum, max float64
	n        int
}

// minuteData is one minute's aggregate: per key the mean and the maximum.
type minuteData struct {
	minute time.Time
	vals   map[string]agg
}

// minuteAcc builds the current minute from the samples that fall into it.
type minuteAcc struct {
	cur minuteData
}

// add adds a sample; when it belongs to a later minute, the minute built
// so far is returned (finished true) and a new one starts.
func (a *minuteAcc) add(t time.Time, values map[string]float64) (minuteData, bool) {
	m := t.Truncate(time.Minute)
	var done minuteData
	finished := false
	if a.cur.vals != nil && !m.Equal(a.cur.minute) {
		done, finished = a.cur, true
		a.cur = minuteData{}
	}
	if a.cur.vals == nil {
		a.cur = minuteData{minute: m, vals: map[string]agg{}}
	}
	for k, v := range values {
		x, seen := a.cur.vals[k]
		if !seen || v > x.max {
			x.max = v
		}
		x.sum += v
		x.n++
		a.cur.vals[k] = x
	}
	return done, finished
}

// take returns the minute being built and clears it.
func (a *minuteAcc) take() (minuteData, bool) {
	if a.cur.vals == nil {
		return minuteData{}, false
	}
	d := a.cur
	a.cur = minuteData{}
	return d, true
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// encode writes {"key": [mean] | [mean, max]}: rates store the mean only,
// gauges the maximum too when it differs.
func (d minuteData) encode() ([]byte, error) {
	out := make(map[string][]float64, len(d.vals))
	for k, a := range d.vals {
		mean := round2(a.sum / float64(a.n))
		m, ok := MetricOf(k)
		if ok && m.Kind == Gauge && round2(a.max) != mean {
			out[k] = []float64{mean, round2(a.max)}
			continue
		}
		out[k] = []float64{mean}
	}
	return json.Marshal(out)
}

func decodeMinute(data []byte) (map[string][]float64, error) {
	var m map[string][]float64
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("decode host minute: %w", err)
	}
	return m, nil
}

// --- series queries ------------------------------------------------------------

// Range is how far back GET /host/series looks.
type Range string

// The ranges: 1h from the 5-second samples (after a restart, the stored
// minutes before the first sample), 6h and 24h from the minute aggregates,
// 7d and 30d from the 10-minute and 1-hour aggregates in memory
// (SPEC-0019).
const (
	Range1h  Range = "1h"
	Range6h  Range = "6h"
	Range24h Range = "24h"
	Range7d  Range = "7d"
	Range30d Range = "30d"
)

// Long reports whether the range reads the aggregates (7d, 30d).
func (r Range) Long() bool { return r == Range7d || r == Range30d }

// step is the aggregate a long range reads.
func (r Range) step() time.Duration {
	if r == Range30d {
		return Step1h
	}
	return Step10m
}

// ParseRange validates a range ("" is 1h).
func ParseRange(v string) (Range, bool) {
	switch Range(v) {
	case "":
		return Range1h, true
	case Range1h, Range6h, Range24h, Range7d, Range30d:
		return Range(v), true
	}
	return "", false
}

func (r Range) window() time.Duration {
	switch r {
	case Range6h:
		return 6 * time.Hour
	case Range24h:
		return 24 * time.Hour
	case Range7d:
		return 7 * 24 * time.Hour
	case Range30d:
		return 30 * 24 * time.Hour
	}
	return time.Hour
}

// Series is one curve. Values (the mean for aggregated points) and Max
// (gauges from minute aggregates only) are aligned with SeriesResult.Times;
// null is a gap.
type Series struct {
	Key      string     `json:"key"`
	Metric   string     `json:"metric"`
	Label    string     `json:"label,omitempty"`
	Unit     string     `json:"unit"`
	Kind     Kind       `json:"kind"`
	Interval string     `json:"interval"`
	Values   []*float64 `json:"values"`
	Max      []*float64 `json:"max,omitempty"`
}

// SeriesResult is GET /host/series.
type SeriesResult struct {
	Range    Range     `json:"range"`
	Interval string    `json:"interval"`
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	// Times are the points' times in Unix seconds, oldest first. Where
	// the panel was not sampling (restarts) a point whose values are all
	// null marks the gap: clients draw a break, never a line across.
	Times  []int64  `json:"times"`
	Series []Series `json:"series"`
}

// point is one time with values (mean, optional max).
type point struct {
	t    time.Time
	mean map[string]float64
	max  map[string]float64
}

// SeriesFor returns the curves of the categories (all when empty).
func (s *Service) SeriesFor(ctx context.Context, r Range, categories []string) (SeriesResult, error) {
	now := s.o.Clock.Now()
	from := now.Add(-r.window())
	res := SeriesResult{Range: r, From: from, To: now, Times: []int64{}, Series: []Series{}}
	var pts []point
	var step time.Duration
	// seeded is how many leading points are stored minutes (the 1h range
	// after a restart): between them a gap is a missing minute, not a
	// missing sample.
	seeded := 0
	switch r {
	case Range1h:
		step = s.o.Interval
		s.mu.Lock()
		first := now
		if len(s.ring) > 0 {
			first = s.ring[0].Time
		}
		for _, smp := range s.seed {
			if !smp.Time.Before(from) && smp.Time.Before(first) {
				pts = append(pts, point{t: smp.Time, mean: smp.Values})
			}
		}
		seeded = len(pts)
		for _, smp := range s.ring {
			if !smp.Time.Before(from) && !smp.Time.After(now) {
				pts = append(pts, point{t: smp.Time, mean: smp.Values})
			}
		}
		s.mu.Unlock()
	case Range7d, Range30d:
		step = r.step()
		pts, _ = s.rolledPoints(step, from)
	default:
		step = time.Minute
		if s.o.Store == nil {
			break
		}
		rows, err := s.o.Store.HostMinutes(ctx, from, now)
		if err != nil {
			return res, err
		}
		for _, row := range rows {
			m, err := decodeMinute(row.Data)
			if err != nil {
				s.o.Logger.Warn("skip host minute", "minute", row.Minute, "err", err)
				continue
			}
			p := point{t: row.Minute, mean: map[string]float64{}, max: map[string]float64{}}
			for k, v := range m {
				if len(v) == 0 {
					continue
				}
				p.mean[k] = v[0]
				p.max[k] = v[0]
				if len(v) > 1 {
					p.max[k] = v[1]
				}
			}
			pts = append(pts, p)
		}
	}
	res.Interval = durationName(step)
	want := map[string]bool{}
	for _, c := range categories {
		want[c] = true
	}
	keys := map[string]bool{}
	for _, p := range pts {
		for k := range p.mean {
			if m, ok := MetricOf(k); ok && (len(want) == 0 || want[m.Category]) {
				keys[k] = true
			}
		}
	}
	ordered := sortedKeys(keys)
	// Times, with a null point where consecutive points are further apart
	// than one and a half steps.
	type row struct {
		t   time.Time
		gap bool
		p   point
	}
	var rows []row
	for i, p := range pts {
		gapStep := step
		if i > 0 && i-1 < seeded {
			gapStep = time.Minute // from a stored minute to the next point
		}
		if i > 0 && p.t.Sub(pts[i-1].t) > gapStep*3/2 {
			rows = append(rows, row{t: pts[i-1].t.Add(gapStep), gap: true})
		}
		rows = append(rows, row{t: p.t, p: p})
	}
	for _, rw := range rows {
		res.Times = append(res.Times, rw.t.Unix())
	}
	aggregated := r != Range1h
	for _, k := range ordered {
		m, _ := MetricOf(k)
		name, label := SplitKey(k)
		se := Series{Key: k, Metric: name, Label: label, Unit: m.Unit, Kind: m.Kind, Interval: res.Interval,
			Values: make([]*float64, len(rows))}
		withMax := aggregated && m.Kind == Gauge
		if withMax {
			se.Max = make([]*float64, len(rows))
		}
		long := r.Long()
		for i, rw := range rows {
			if rw.gap {
				continue
			}
			if v, ok := rw.p.mean[k]; ok {
				if long {
					v = roundFor(m.Unit, v)
				}
				se.Values[i] = &v
			}
			if withMax {
				if v, ok := rw.p.max[k]; ok {
					if long {
						v = roundFor(m.Unit, v)
					}
					se.Max[i] = &v
				}
			}
		}
		res.Series = append(res.Series, se)
	}
	return res, nil
}

// bucket aggregates minute points into buckets of step: the mean of the
// means and the maximum of the maxima. Empty buckets have no point.
func bucket(pts []point, step time.Duration) []point {
	var out []point
	type acc struct {
		sum float64
		n   int
		max float64
	}
	var cur map[string]*acc
	var curT time.Time
	flush := func() {
		if cur == nil {
			return
		}
		p := point{t: curT, mean: map[string]float64{}, max: map[string]float64{}}
		for k, a := range cur {
			p.mean[k] = round2(a.sum / float64(a.n))
			p.max[k] = a.max
		}
		out = append(out, p)
		cur = nil
	}
	for _, p := range pts {
		t := p.t.Truncate(step)
		if cur != nil && !t.Equal(curT) {
			flush()
		}
		if cur == nil {
			cur, curT = map[string]*acc{}, t
		}
		for k, v := range p.mean {
			a := cur[k]
			if a == nil {
				a = &acc{max: p.max[k]}
				cur[k] = a
			}
			a.sum += v
			a.n++
			a.max = max(a.max, p.max[k])
		}
	}
	flush()
	return out
}

func durationName(d time.Duration) string {
	switch {
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return d.String()
}

// --- top ------------------------------------------------------------------------

// TopBy selects what GET /host/top ranks by.
type TopBy string

// Rankings.
const (
	TopCPU    TopBy = "cpu"
	TopMem    TopBy = "mem"
	TopGPUMem TopBy = "gpu_mem"
)

// ParseTopBy validates by.
func ParseTopBy(v string) (TopBy, bool) {
	switch TopBy(v) {
	case TopCPU, TopMem, TopGPUMem:
		return TopBy(v), true
	}
	return "", false
}

// TopItem is one managed unit's usage.
type TopItem struct {
	Unit  string  `json:"unit"`
	Value float64 `json:"value"`
}

// Top is GET /host/top: managed units by usage, largest first, and
// "other": the host total minus the units' sum, at least 0.
type Top struct {
	By TopBy `json:"by"`
	// Unit is percent (of one core: 100 = one core busy) or bytes.
	Unit string `json:"unit"`
	// Total is the host's usage in the same unit (nil while unknown).
	Total *float64  `json:"total,omitempty"`
	Items []TopItem `json:"items"`
	Other float64   `json:"other"`
}

// TopUsage ranks the managed units; limit caps Items (0: all). Other is
// computed from all units, not only the listed ones.
func (s *Service) TopUsage(by TopBy, limit int) Top {
	snap := s.Snapshot()
	out := Top{By: by, Items: []TopItem{}}
	sums := map[string]float64{}
	var total *float64
	switch by {
	case TopCPU, TopMem:
		out.Unit = UnitBytes
		if by == TopCPU {
			out.Unit = UnitPercent
			if snap.CPU != nil && snap.CPU.TotalPercent != nil {
				t := *snap.CPU.TotalPercent * float64(snap.CPU.Cores)
				total = &t
			}
		} else if snap.Memory != nil && snap.Memory.TotalBytes > 0 {
			t := float64(snap.Memory.UsedBytes)
			total = &t
		}
		if s.o.Units != nil {
			for _, u := range s.o.Units() {
				if by == TopCPU {
					sums[u.Unit] += u.CPUPercent
				} else {
					sums[u.Unit] += float64(u.RSSBytes)
				}
			}
		}
	case TopGPUMem:
		out.Unit = UnitBytes
		var t float64
		known := false
		for _, g := range snap.GPUs {
			if g.State != GPUOK || g.MemoryUsedBytes == nil {
				continue
			}
			t += *g.MemoryUsedBytes
			known = true
			for _, p := range g.Processes {
				if p.Unit != "" {
					sums[p.Unit] += p.MemoryBytes
				}
			}
		}
		if known {
			total = &t
		}
	}
	var sum float64
	for u, v := range sums {
		sum += v
		if v > 0 {
			out.Items = append(out.Items, TopItem{Unit: u, Value: round2(v)})
		}
	}
	slices.SortFunc(out.Items, func(a, b TopItem) int {
		switch {
		case a.Value > b.Value:
			return -1
		case a.Value < b.Value:
			return 1
		}
		if a.Unit < b.Unit {
			return -1
		}
		return 1
	})
	if limit > 0 && len(out.Items) > limit {
		out.Items = out.Items[:limit]
	}
	if total != nil {
		t := round2(*total)
		out.Total = &t
		out.Other = round2(math.Max(*total-sum, 0))
	}
	return out
}
