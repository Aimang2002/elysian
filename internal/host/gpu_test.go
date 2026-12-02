package host

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/events"
)

// fakeSMI copies the fake nvidia-smi into a temporary directory with its
// mode file, so tests can switch modes without touching each other.
func fakeSMI(t *testing.T, mode string) (path string, setMode func(string)) {
	t.Helper()
	data, err := os.ReadFile(fixture(t, "fake-nvidia-smi"))
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(t.TempDir(), "nvidia-smi")
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatal(err)
	}
	setMode = func(m string) { write(t, path+".mode", m+"\n") }
	setMode(mode)
	return path, setMode
}

// fastNvidia shortens the reader's timing for tests.
var fastNvidia = NvidiaOptions{Interval: 50 * time.Millisecond, StaleAfter: 400 * time.Millisecond,
	BackoffMin: 50 * time.Millisecond, BackoffMax: 200 * time.Millisecond, AppsInterval: 100 * time.Millisecond}

// runService starts a service on a fixture set and stops it with the test.
func runService(t *testing.T, set, smi string, mod func(*Options)) *Service {
	t.Helper()
	dir := fixture(t, set)
	o := Options{ProcRoot: filepath.Join(dir, "proc"), SysRoot: filepath.Join(dir, "sys"), NvidiaSMI: smi,
		StatfsFile: filepath.Join(dir, "statfs"), Interval: 50 * time.Millisecond, Nvidia: fastNvidia}
	if mod != nil {
		mod(&o)
	}
	s := New(o)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return s
}

// waitGPUs polls the snapshot until cond holds.
func waitGPUs(t *testing.T, s *Service, what string, cond func([]GPU) bool) []GPU {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last []GPU
	for time.Now().Before(deadline) {
		snap := s.Snapshot()
		last = snap.GPUs
		if !snap.Time.IsZero() && cond(last) {
			return last
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s: GPUs %+v", what, last)
	return nil
}

func byID(gpus []GPU, id string) (GPU, bool) {
	for _, g := range gpus {
		if g.ID == id {
			return g, true
		}
	}
	return GPU{}, false
}

func TestGPUOwnerMachine(t *testing.T) {
	smi, _ := fakeSMI(t, "ok")
	s := runService(t, "owner", smi, nil)
	gpus := waitGPUs(t, s, "ok", func(g []GPU) bool {
		n, ok := byID(g, "nvidia0")
		return ok && n.State == GPUOK
	})
	n, _ := byID(gpus, "nvidia0")
	if n.Name != "NVIDIA GeForce GTX 1050" || *n.MemoryTotalBytes != 4096*(1<<20) || *n.TemperatureCelsius != 52 ||
		n.PowerWatts != nil || n.FanPercent != nil || n.Vendor != "nvidia" {
		t.Fatalf("GTX 1050 %+v ([N/A] must be unknown)", n)
	}
	intel, ok := byID(gpus, "card1")
	if !ok || intel.State != GPUNoMetrics || intel.Vendor != "intel" || intel.UtilizationPercent != nil {
		t.Fatalf("Intel iGPU %+v", intel)
	}
	if len(gpus) != 2 {
		t.Fatalf("the NVIDIA card must not be listed twice: %+v", gpus)
	}
	snap := s.Snapshot()
	if !snap.GPUDetected || !snap.Capabilities.GPU || !snap.Capabilities.Battery || !snap.Capabilities.AC || snap.Sampler.NvidiaSMI == nil {
		t.Fatalf("snapshot %+v", snap)
	}
}

func TestGPUDriverError(t *testing.T) {
	smi, setMode := fakeSMI(t, "driver_error")
	s := runService(t, "owner", smi, nil)
	gpus := waitGPUs(t, s, "driver_error", func(g []GPU) bool {
		n, ok := byID(g, "nvidia0")
		return ok && n.State == GPUDriverError
	})
	n, _ := byID(gpus, "nvidia0")
	if !strings.HasPrefix(n.Message, "NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver") || n.TemperatureCelsius != nil {
		t.Fatalf("driver error %+v", n)
	}
	// The driver comes back: the reader is restarted and recovers.
	setMode("ok")
	waitGPUs(t, s, "recovered", func(g []GPU) bool {
		n, ok := byID(g, "nvidia0")
		return ok && n.State == GPUOK && n.Name == "NVIDIA GeForce GTX 1050"
	})
}

func TestGPUStaleRecovers(t *testing.T) {
	smi, setMode := fakeSMI(t, "ok")
	s := runService(t, "owner", smi, nil)
	waitGPUs(t, s, "ok", func(g []GPU) bool { n, ok := byID(g, "nvidia0"); return ok && n.State == GPUOK })
	setMode("stuck")
	gpus := waitGPUs(t, s, "stale", func(g []GPU) bool { n, ok := byID(g, "nvidia0"); return ok && n.State == GPUStale })
	if n, _ := byID(gpus, "nvidia0"); n.UtilizationPercent != nil || !strings.Contains(n.Message, "no output") || n.Name != "NVIDIA GeForce GTX 1050" {
		t.Fatalf("stale %+v", n)
	}
	setMode("ok")
	waitGPUs(t, s, "recovered", func(g []GPU) bool { n, ok := byID(g, "nvidia0"); return ok && n.State == GPUOK })
	if h := s.Snapshot().Sampler.NvidiaSMI; h.Restarts < 1 || !h.Running {
		t.Fatalf("reader %+v: it must have been restarted", h)
	}
}

func TestGPUTwoCards(t *testing.T) {
	smi, _ := fakeSMI(t, "two")
	s := runService(t, "nvidia2", smi, nil)
	gpus := waitGPUs(t, s, "two", func(g []GPU) bool { return len(g) == 2 && g[0].State == GPUOK && g[1].State == GPUOK })
	if gpus[0].ID != "nvidia0" || gpus[1].ID != "nvidia1" || gpus[1].Name != "NVIDIA GeForce RTX 3090" || *gpus[1].PowerWatts != 245.31 ||
		*gpus[1].FanPercent != 55 || *gpus[1].MemoryUsedBytes != 20480*(1<<20) {
		t.Fatalf("two cards %+v", gpus)
	}
}

func TestNoGPU(t *testing.T) {
	s := runService(t, "cloud", filepath.Join(t.TempDir(), "no-nvidia-smi"), nil)
	waitGPUs(t, s, "none", func(g []GPU) bool { return true })
	snap := s.Snapshot()
	if snap.GPUDetected || len(snap.GPUs) != 0 || snap.Capabilities.GPU || snap.Capabilities.Battery || snap.Capabilities.AC ||
		snap.Capabilities.Temperatures || snap.Capabilities.MemoryPressure || snap.Sampler.NvidiaSMI != nil {
		t.Fatalf("cloud host %+v", snap)
	}
}

func TestNvidiaCardWithoutTool(t *testing.T) {
	s := runService(t, "nvidia2", filepath.Join(t.TempDir(), "missing"), nil)
	gpus := waitGPUs(t, s, "driver_error", func(g []GPU) bool { return len(g) == 2 })
	for _, g := range gpus {
		if g.State != GPUDriverError || !strings.Contains(g.Message, "nvidia-smi not found") {
			t.Fatalf("card without nvidia-smi %+v", g)
		}
	}
}

func TestAMDAndIntel(t *testing.T) {
	s := runService(t, "amd", filepath.Join(t.TempDir(), "missing"), nil)
	gpus := waitGPUs(t, s, "amd", func(g []GPU) bool { return len(g) == 1 })
	g := gpus[0]
	if g.State != GPUOK || g.Vendor != "amd" || *g.UtilizationPercent != 37 || *g.MemoryUsedBytes != 2147483648 ||
		*g.TemperatureCelsius != 61 || *g.PowerWatts != 152 || *g.PowerLimitWatts != 300 {
		t.Fatalf("amd %+v", g)
	}
	s = runService(t, "intel", filepath.Join(t.TempDir(), "missing"), nil)
	gpus = waitGPUs(t, s, "intel", func(g []GPU) bool { return len(g) == 1 })
	if gpus[0].State != GPUNoMetrics || gpus[0].Vendor != "intel" || !s.Snapshot().GPUDetected {
		t.Fatalf("intel %+v", gpus)
	}
}

func TestParseNvidiaLine(t *testing.T) {
	cases := []struct {
		line string
		ok   bool
	}{
		{"0, GPU-x, NVIDIA GeForce GTX 1050, 23, 1024, 4096, 52, [N/A], [N/A], [N/A]", true},
		{"1, GPU-y, Tesla T4, [Not Supported], 0, 15360, 40, 27.5, 70.00, [N/A]", true},
		{"NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver.", false},
		{"No devices were found", false},
		{"x, GPU-z, n, 1, 2, 3, 4, 5, 6, 7", false},
	}
	for _, c := range cases {
		p, ok := parseNvidiaLine(c.line)
		if ok != c.ok {
			t.Errorf("%q: ok %v", c.line, ok)
		}
		if ok && p.gpu.UtilizationPercent != nil && strings.Contains(c.line, "Not Supported") {
			t.Errorf("%q: unsupported value parsed", c.line)
		}
	}
}

// GPU memory by service: the processes nvidia-smi reports are attributed.
func TestGPUProcessesAttributed(t *testing.T) {
	smi, _ := fakeSMI(t, "ok")
	write(t, smi+".apps", "GPU-00000000-0000-0000-0000-000000000001, 4242, 812\nGPU-00000000-0000-0000-0000-000000000001, 5151, 100\n")
	s := runService(t, "owner", smi, func(o *Options) {
		o.Attribute = func(_ context.Context, pids []int) map[int]string {
			return map[int]string{4242: "local/process/gpt-sovits"}
		}
		o.Units = func() []UnitUsage { return nil }
	})
	gpus := waitGPUs(t, s, "processes", func(g []GPU) bool { n, ok := byID(g, "nvidia0"); return ok && len(n.Processes) == 2 })
	n, _ := byID(gpus, "nvidia0")
	if n.Processes[0].Unit != "local/process/gpt-sovits" || n.Processes[0].MemoryBytes != 812*(1<<20) || n.Processes[1].Unit != "" {
		t.Fatalf("processes %+v", n.Processes)
	}
	top := s.TopUsage(TopGPUMem, 5)
	if len(top.Items) != 1 || top.Items[0].Unit != "local/process/gpt-sovits" || top.Total == nil || *top.Total != 1024*(1<<20) ||
		top.Other != (1024-812)*(1<<20) {
		t.Fatalf("gpu top %+v", top)
	}
}

// The host.sample event reaches only subscriptions that ask for it.
func TestHostSampleIsTransient(t *testing.T) {
	bus := events.NewBus(core.SystemClock{}, 0, nil)
	all := bus.Subscribe("all", 16, nil)
	asked := bus.Subscribe("asked", 16, events.TypeFilter(core.EventHostSample))
	runService(t, "cloud", filepath.Join(t.TempDir(), "missing"), func(o *Options) { o.Bus = bus })
	select {
	case ev := <-asked.C():
		vals, _ := ev.Data["values"].(map[string]any)
		if ev.ID != 0 || ev.Type != core.EventHostSample || vals["mem.total"] == nil {
			t.Fatalf("event %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no host.sample")
	}
	select {
	case ev := <-all.C():
		t.Fatalf("a subscription without a filter got %+v", ev)
	case <-time.After(150 * time.Millisecond):
	}
	if bus.LastID() != 0 {
		t.Fatal("a transient event used an event id")
	}
}

// A driver install without a card ("No devices were found", exit 6) is no
// GPU, not a driver error; a card listed in sysfs that nvidia-smi does not
// see is one.
func TestNvidiaNoDevices(t *testing.T) {
	smi, _ := fakeSMI(t, "none")
	s := runService(t, "cloud", smi, nil)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := s.Snapshot()
		if snap.Sampler.NvidiaSMI != nil && snap.Sampler.NvidiaSMI.Restarts > 0 && !snap.Time.IsZero() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	snap := s.Snapshot()
	if snap.GPUDetected || len(snap.GPUs) != 0 || snap.Capabilities.GPU {
		t.Fatalf("no device: %+v", snap.GPUs)
	}
	smi2, _ := fakeSMI(t, "none")
	s2 := runService(t, "nvidia2", smi2, nil)
	gpus := waitGPUs(t, s2, "card without a device", func(g []GPU) bool { return len(g) == 2 && g[0].State == GPUDriverError })
	if gpus[0].Message != noDevices {
		t.Fatalf("%+v", gpus)
	}
}
