package api

import (
	"net/http"
	"strings"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/host"
)

// Host resources (SPEC-0008 3.3): GET /host, /host/series, /host/top, all
// host:read. Unit ids the caller may not see (a token limited to some
// units) are left out: their usage counts as "other".

func (s *Server) hostService() (*host.Service, error) {
	if s.d.Host == nil {
		return nil, core.NewError(core.CodeUnavailable, "the host sampler is not running")
	}
	return s.d.Host, nil
}

// getHost is GET /host.
func (s *Server) getHost(w http.ResponseWriter, r *http.Request) error {
	h, err := s.hostService()
	if err != nil {
		return err
	}
	snap := h.Snapshot()
	see := s.visible(r)
	for i := range snap.GPUs {
		procs := make([]host.GPUProcess, len(snap.GPUs[i].Processes))
		copy(procs, snap.GPUs[i].Processes)
		for j := range procs {
			if procs[j].Unit == "" {
				continue
			}
			if id, err := core.ParseUnitID(procs[j].Unit); err != nil || !see(id) {
				procs[j].Unit = ""
			}
		}
		if len(procs) > 0 {
			snap.GPUs[i].Processes = procs
		}
	}
	writeJSON(w, http.StatusOK, snap)
	return nil
}

// getHostSeries is GET /host/series?range=&metrics=.
func (s *Server) getHostSeries(w http.ResponseWriter, r *http.Request) error {
	h, err := s.hostService()
	if err != nil {
		return err
	}
	q := r.URL.Query()
	rng, ok := host.ParseRange(q.Get("range"))
	if !ok {
		return core.NewError(core.CodeInvalidArgument, "range must be 1h, 6h, 24h, 7d or 30d")
	}
	cats := splitList(q.Get("metrics"))
	for _, c := range cats {
		if !host.ValidCategory(c) {
			return core.Errorf(core.CodeInvalidArgument, "unknown metrics %q (known: cpu, cpu_cores, load, mem, swap, disk, diskio, net, temp, power, gpu)", c).
				WithDetail("metrics", c)
		}
	}
	if rng.Long() {
		body, etag, err := h.SeriesJSON(r.Context(), rng, cats)
		if err != nil {
			return err
		}
		writeRevalidated(w, r, body, etag)
		return nil
	}
	res, err := h.SeriesFor(r.Context(), rng, cats)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// writeRevalidated writes a JSON body the browser may keep and must check
// again before each use (SPEC-0019 3.7): with its ETag, and 304 without a
// body when the browser already has it. Only for numeric series without
// secrets.
func writeRevalidated(w http.ResponseWriter, r *http.Request, body []byte, etag string) {
	h := w.Header()
	h.Set("ETag", etag)
	h.Set("Cache-Control", "private, no-cache")
	if inm := r.Header.Get("If-None-Match"); inm != "" && etagMatch(inm, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// etagMatch reports whether an If-None-Match header names etag (weak
// comparison: W/ prefixes are ignored).
func etagMatch(header, etag string) bool {
	want := strings.TrimPrefix(etag, "W/")
	for _, t := range strings.Split(header, ",") {
		t = strings.TrimSpace(t)
		if t == "*" || strings.TrimPrefix(t, "W/") == want {
			return true
		}
	}
	return false
}

// hostTopItem is one row of GET /host/top.
type hostTopItem struct {
	Unit  string  `json:"unit"`
	Title string  `json:"title"`
	Value float64 `json:"value"`
}

// getHostTop is GET /host/top?by=&limit=.
func (s *Server) getHostTop(w http.ResponseWriter, r *http.Request) error {
	h, err := s.hostService()
	if err != nil {
		return err
	}
	q := r.URL.Query()
	by, ok := host.ParseTopBy(q.Get("by"))
	if !ok {
		return core.NewError(core.CodeInvalidArgument, "by must be cpu, mem or gpu_mem")
	}
	limit, err := limitParam(r, 5, 100)
	if err != nil {
		return err
	}
	top := h.TopUsage(by, 0)
	see := s.visible(r)
	items := []hostTopItem{}
	for _, it := range top.Items {
		id, err := core.ParseUnitID(it.Unit)
		if err != nil || !see(id) {
			top.Other += it.Value // not visible to the caller: counted as other
			continue
		}
		title := id.Name
		if v, ok := s.d.Units.Get(id); ok && v.Unit.Metadata.Title != "" {
			title = v.Unit.Metadata.Title
		}
		if len(items) < limit {
			items = append(items, hostTopItem{Unit: it.Unit, Title: title, Value: it.Value})
		}
	}
	out := map[string]any{"by": top.By, "unit": top.Unit, "items": items, "other": top.Other}
	if top.Total != nil {
		out["total"] = *top.Total
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}
