package host

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// NvidiaQuery is the --query-gpu list of the long-running reader.
const NvidiaQuery = "index,uuid,name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw,power.limit,fan.speed"

// NvidiaAppsQuery is the --query-compute-apps list (gpu_uuid tells which
// card a process uses when there are several).
const NvidiaAppsQuery = "gpu_uuid,pid,used_memory"

// forbidDefaultNvidiaEnv, when set to 1, makes using the nvidia-smi found
// on the PATH panic: end-to-end tests run the real binary with it, so a
// test that forgot host.nvidia_smi fails instead of touching the real GPU.
// Test binaries (testing.Testing) always forbid it.
const forbidDefaultNvidiaEnv = "ELYSIAN_TEST_FORBID_DEFAULT_NVIDIA_SMI"

// NvidiaOptions configures the NVIDIA collector.
type NvidiaOptions struct {
	// Path is nvidia-smi; empty looks it up on the PATH.
	Path   string
	Clock  core.Clock
	Logger *slog.Logger
	// Interval is the -lms period [5s]; StaleAfter marks the reader stale
	// without output [15s]; restarts back off from BackoffMin [5s] to
	// BackoffMax [5m]; AppsInterval is the compute-apps period [30s].
	Interval     time.Duration
	StaleAfter   time.Duration
	BackoffMin   time.Duration
	BackoffMax   time.Duration
	AppsInterval time.Duration
	// Attribute maps process ids to the unit ids they belong to (nil: no
	// attribution).
	Attribute func(ctx context.Context, pids []int) map[int]string
	// NoApps leaves out the compute-apps poll: the live reader (SPEC-0009)
	// takes the processes from the main one.
	NoApps bool
}

// NvidiaCollector reads NVIDIA cards through one long-running
// `nvidia-smi --query-gpu=… -lms` process and a periodic
// `--query-compute-apps`. The process is restarted with backoff when it
// exits or stays silent for StaleAfter; the main sampler never waits for
// it.
type NvidiaCollector struct {
	o     NvidiaOptions
	path  string // resolved; "" when not found
	cards []Card
	// lookErr explains a missing nvidia-smi.
	lookErr string

	mu        sync.Mutex
	gpus      map[int]*GPU // by index, from the last output
	state     string       // "" (never ran), ok, driver_error, stale, none (no device)
	message   string
	running   bool
	restarts  int
	lastOut   time.Time
	nextStart time.Time
	procs     map[string][]GPUProcess // by GPU uuid
}

// NewNvidiaCollector creates the collector.
func NewNvidiaCollector(o NvidiaOptions) *NvidiaCollector {
	if o.Clock == nil {
		o.Clock = core.SystemClock{}
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&o.Interval, 5*time.Second)
	def(&o.StaleAfter, 15*time.Second)
	def(&o.BackoffMin, 5*time.Second)
	def(&o.BackoffMax, 5*time.Minute)
	def(&o.AppsInterval, 30*time.Second)
	return &NvidiaCollector{o: o, gpus: map[int]*GPU{}, procs: map[string][]GPUProcess{}}
}

// Name implements GPUCollector.
func (*NvidiaCollector) Name() string { return "nvidia" }

// Probe implements GPUCollector: NVIDIA cards, or nvidia-smi on the PATH.
func (n *NvidiaCollector) Probe(cards []Card) ([]Card, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	var rest []Card
	for _, c := range cards {
		if c.Vendor == VendorNVIDIA {
			n.cards = append(n.cards, c)
		} else {
			rest = append(rest, c)
		}
	}
	if n.o.Path != "" {
		if fi, err := os.Stat(n.o.Path); err == nil && !fi.IsDir() {
			n.path = n.o.Path
		} else {
			n.lookErr = "nvidia-smi not found at " + n.o.Path
		}
	} else if p, err := exec.LookPath("nvidia-smi"); err == nil {
		if testing.Testing() || os.Getenv(forbidDefaultNvidiaEnv) == "1" {
			panic("host: a test would run the real nvidia-smi (" + p + "); configure host.nvidia_smi")
		}
		n.path = p
	} else {
		n.lookErr = "nvidia-smi not found on the PATH"
	}
	return rest, len(n.cards) > 0 || n.path != ""
}

// Health returns the reader's state (nil when no nvidia-smi was found).
func (n *NvidiaCollector) Health() *ReaderHealth {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.path == "" {
		return nil
	}
	return &ReaderHealth{Path: n.path, Running: n.running, Restarts: n.restarts, LastOutputAt: n.lastOut, NextStartAt: n.nextStart}
}

// interval is the -lms period.
func (n *NvidiaCollector) interval() time.Duration { return n.o.Interval }

// liveReader returns a second reader of the same nvidia-smi and cards with
// its own -lms period and without the compute-apps poll (SPEC-0009): it
// runs only while a live view needs GPU values faster than the main
// reader gives them.
func (n *NvidiaCollector) liveReader(interval time.Duration) *NvidiaCollector {
	o := n.o
	o.Interval, o.NoApps = interval, true
	r := NewNvidiaCollector(o)
	n.mu.Lock()
	r.path, r.lookErr = n.path, n.lookErr
	r.cards = append([]Card(nil), n.cards...)
	n.mu.Unlock()
	return r
}

// lastOutput is when nvidia-smi last printed a valid line (zero: never).
func (n *NvidiaCollector) lastOutput() time.Time {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.lastOut
}

// overlayNvidia copies the metrics of live's working cards onto the same
// cards in gpus (which keep their processes) and reports when live read
// them; ok is false when live has no working card yet.
func overlayNvidia(gpus []GPU, live *NvidiaCollector) (at time.Time, ok bool) {
	at = live.lastOutput()
	for _, l := range live.GPUs() {
		if l.State != GPUOK {
			continue
		}
		for i := range gpus {
			g := &gpus[i]
			if g.ID != l.ID || g.Vendor != "nvidia" {
				continue
			}
			g.State, g.Message = GPUOK, ""
			g.UtilizationPercent, g.MemoryUsedBytes, g.MemoryTotalBytes = l.UtilizationPercent, l.MemoryUsedBytes, l.MemoryTotalBytes
			g.TemperatureCelsius, g.PowerWatts, g.PowerLimitWatts, g.FanPercent = l.TemperatureCelsius, l.PowerWatts, l.PowerLimitWatts, l.FanPercent
			ok = true
		}
	}
	return at, ok
}

// noDevices is what nvidia-smi says when the driver is installed but no
// card is present (exit code 6): no GPU, not a driver error.
const noDevices = "No devices were found"

// stateNone: nvidia-smi reported no device.
const stateNone = "none"

// GPUs implements GPUCollector.
func (n *NvidiaCollector) GPUs() []GPU {
	n.mu.Lock()
	defer n.mu.Unlock()
	state, msg := n.state, n.message
	if len(n.cards) == 0 && n.path != "" && (state == stateNone || (state == "" && len(n.gpus) == 0)) {
		// nvidia-smi without an NVIDIA card in sysfs: there is a GPU only
		// once it reports one.
		return nil
	}
	if state == stateNone {
		// sysfs lists an NVIDIA card but nvidia-smi does not see it.
		state, msg = GPUDriverError, noDevices
		if len(n.gpus) > 0 {
			n.gpus = map[int]*GPU{}
		}
	}
	if n.path == "" {
		state, msg = GPUDriverError, n.lookErr
	}
	if state == "" {
		state, msg = GPUStale, "waiting for the first output of nvidia-smi"
	}
	var out []GPU
	if len(n.gpus) > 0 {
		idx := make([]int, 0, len(n.gpus))
		for i := range n.gpus {
			idx = append(idx, i)
		}
		sort.Ints(idx)
		for _, i := range idx {
			g := *n.gpus[i]
			if state != GPUOK {
				g = GPU{ID: g.ID, Vendor: g.Vendor, Name: g.Name, uuid: g.uuid}
			} else if p := n.procs[g.uuid]; len(p) > 0 {
				g.Processes = append([]GPUProcess(nil), p...)
			}
			g.State, g.Message = state, msg
			if state == GPUOK {
				g.Message = ""
			}
			out = append(out, g)
		}
		return out
	}
	// Never seen any output: one entry per NVIDIA card, or one for the
	// nvidia-smi on the PATH.
	if len(n.cards) == 0 {
		return []GPU{{ID: "nvidia0", Vendor: "nvidia", Name: "NVIDIA GPU", State: state, Message: msg}}
	}
	for i, c := range n.cards {
		out = append(out, GPU{ID: "nvidia" + strconv.Itoa(i), Vendor: "nvidia", Name: cardTitle(c), State: state, Message: msg})
	}
	return out
}

func (n *NvidiaCollector) set(f func()) {
	n.mu.Lock()
	f()
	n.mu.Unlock()
}

// Run implements GPUCollector: the reader with restarts, and the
// compute-apps poll.
func (n *NvidiaCollector) Run(ctx context.Context) {
	n.mu.Lock()
	path := n.path
	n.mu.Unlock()
	if path == "" {
		return
	}
	ctx, stopApps := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { stopApps(); wg.Wait() }()
	if !n.o.NoApps {
		core.GoLoop(ctx, &wg, "host.gpu.apps", n.appsLoop)
	}
	backoff := n.o.BackoffMin
	for ctx.Err() == nil {
		healthy := n.readOnce(ctx)
		if ctx.Err() != nil {
			break
		}
		if healthy {
			backoff = n.o.BackoffMin
		}
		wait := backoff
		backoff = min(backoff*2, n.o.BackoffMax)
		n.set(func() { n.nextStart = n.o.Clock.Now().Add(wait); n.restarts++ })
		if !n.sleep(ctx, wait) {
			break
		}
		n.set(func() { n.nextStart = time.Time{} })
	}
}

// sleep waits d on the clock; false when ctx ended first.
func (n *NvidiaCollector) sleep(ctx context.Context, d time.Duration) bool {
	done := make(chan struct{})
	t := n.o.Clock.AfterFunc(d, func() { close(done) })
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-done:
		return true
	}
}

// readOnce runs one nvidia-smi -lms process until it exits or goes
// stale. It reports whether the process produced valid output.
func (n *NvidiaCollector) readOnce(ctx context.Context) bool {
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(pctx, n.path, "--query-gpu="+NvidiaQuery, "--format=csv,noheader,nounits",
		"-lms", strconv.FormatInt(n.o.Interval.Milliseconds(), 10))
	setChildAttrs(cmd)
	cmd.WaitDelay = 2 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		n.set(func() { n.state, n.message = GPUDriverError, err.Error() })
		return false
	}
	var stderr bytes.Buffer
	cmd.Stderr = &limitWriter{w: &stderr, n: 4096}
	if err := cmd.Start(); err != nil {
		n.set(func() { n.state, n.message = GPUDriverError, "cannot run nvidia-smi: "+err.Error() })
		return false
	}
	start := n.o.Clock.Now()
	n.set(func() { n.running = true })
	var (
		valid    bool
		errLine  string
		stale    bool
		lineMu   sync.Mutex
		lastLine = start
	)
	// Watchdog: no output for StaleAfter → stale, kill the process (the
	// reader then sees EOF).
	wdDone := make(chan struct{})
	go func() {
		defer close(wdDone)
		t := n.o.Clock.NewTicker(max(n.o.StaleAfter/5, 10*time.Millisecond))
		defer t.Stop()
		for {
			select {
			case <-pctx.Done():
				return
			case <-t.C():
				lineMu.Lock()
				silent := n.o.Clock.Now().Sub(lastLine)
				lineMu.Unlock()
				if silent >= n.o.StaleAfter {
					lineMu.Lock()
					stale = true
					lineMu.Unlock()
					n.set(func() {
						n.state = GPUStale
						n.message = fmt.Sprintf("nvidia-smi produced no output for %s", silent.Round(time.Second))
					})
					cancel()
					return
				}
			}
		}
	}()
	// A killed shell wrapper may leave a child holding the pipe: closing
	// our end ends the read loop at once.
	closed := make(chan struct{})
	go func() { <-pctx.Done(); _ = stdout.Close(); close(closed) }()
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		now := n.o.Clock.Now()
		lineMu.Lock()
		lastLine = now
		lineMu.Unlock()
		g, ok := parseNvidiaLine(line)
		if !ok {
			if errLine == "" {
				errLine = line
			}
			continue
		}
		valid = true
		n.set(func() {
			if old, had := n.gpus[g.index]; !had || old.uuid != g.gpu.uuid {
				n.gpus[g.index] = &GPU{}
			}
			*n.gpus[g.index] = g.gpu
			n.state, n.message, n.lastOut = GPUOK, "", now
		})
	}
	cancel()
	<-closed
	werr := cmd.Wait()
	<-wdDone
	lineMu.Lock()
	wasStale := stale
	lineMu.Unlock()
	n.set(func() { n.running = false })
	if wasStale || ctx.Err() != nil {
		return valid
	}
	// The process ended by itself: no device, a driver error, or an
	// unexpected exit.
	if strings.HasPrefix(errLine, noDevices) && !valid {
		n.set(func() { n.state, n.message, n.gpus = stateNone, "", map[int]*GPU{} })
		return false
	}
	msg := errLine
	if msg == "" {
		msg = firstLine(stderr.String())
	}
	if msg == "" {
		msg = "nvidia-smi exited"
		if werr != nil {
			msg += ": " + werr.Error()
		}
	}
	n.set(func() { n.state, n.message = GPUDriverError, msg })
	return valid
}

func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

type parsedGPU struct {
	index int
	gpu   GPU
}

// nvidiaNumber parses a field; "[N/A]", "[Not Supported]" and the like
// are unknown.
func nvidiaNumber(s string, scale float64) *float64 {
	s = strings.TrimSpace(s)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil
	}
	v *= scale
	return &v
}

// parseNvidiaLine parses one line of NvidiaQuery output.
func parseNvidiaLine(line string) (parsedGPU, bool) {
	f := strings.Split(line, ",")
	if len(f) != 10 {
		return parsedGPU{}, false
	}
	for i := range f {
		f[i] = strings.TrimSpace(f[i])
	}
	idx, err := strconv.Atoi(f[0])
	if err != nil || idx < 0 {
		return parsedGPU{}, false
	}
	const mib = 1 << 20
	g := GPU{ID: "nvidia" + f[0], Vendor: "nvidia", Name: f[2], State: GPUOK, uuid: f[1],
		UtilizationPercent: nvidiaNumber(f[3], 1), MemoryUsedBytes: nvidiaNumber(f[4], mib), MemoryTotalBytes: nvidiaNumber(f[5], mib),
		TemperatureCelsius: nvidiaNumber(f[6], 1), PowerWatts: nvidiaNumber(f[7], 1), PowerLimitWatts: nvidiaNumber(f[8], 1),
		FanPercent: nvidiaNumber(f[9], 1)}
	return parsedGPU{index: idx, gpu: g}, true
}

// appsLoop polls the processes using GPU memory.
func (n *NvidiaCollector) appsLoop(ctx context.Context) {
	for {
		n.pollApps(ctx)
		if !n.sleep(ctx, n.o.AppsInterval) {
			return
		}
	}
}

func (n *NvidiaCollector) pollApps(ctx context.Context) {
	n.mu.Lock()
	ok := n.state == GPUOK
	n.mu.Unlock()
	if !ok {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, n.path, "--query-compute-apps="+NvidiaAppsQuery, "--format=csv,noheader,nounits")
	setChildAttrs(cmd)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if err != nil {
		n.o.Logger.Debug("nvidia-smi compute apps", "err", err)
		return
	}
	byGPU := map[string][]GPUProcess{}
	var pids []int
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Split(line, ",")
		if len(f) != 3 {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(f[1]))
		mem := nvidiaNumber(f[2], 1<<20)
		if err != nil || pid <= 0 || mem == nil {
			continue
		}
		uuid := strings.TrimSpace(f[0])
		byGPU[uuid] = append(byGPU[uuid], GPUProcess{PID: pid, MemoryBytes: *mem})
		pids = append(pids, pid)
	}
	if n.o.Attribute != nil && len(pids) > 0 {
		owners := n.o.Attribute(ctx, pids)
		for uuid, list := range byGPU {
			for i := range list {
				list[i].Unit = owners[list[i].PID]
			}
			byGPU[uuid] = list
		}
	}
	n.set(func() { n.procs = byGPU })
}

// limitWriter keeps at most n bytes.
type limitWriter struct {
	w *bytes.Buffer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if room := l.n - l.w.Len(); room > 0 {
		l.w.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}
