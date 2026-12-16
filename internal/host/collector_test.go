package host

import (
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fixture returns the absolute path of testdata/host/<name>.
func fixture(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "..", "testdata", "host", name))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// copyFixture copies a fixture set into a temporary directory the test may
// change.
func copyFixture(t *testing.T, name string) string {
	t.Helper()
	src := fixture(t, name)
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func newFixtureCollector(dir string) *Collector {
	return NewCollector(CollectorOptions{ProcRoot: filepath.Join(dir, "proc"), SysRoot: filepath.Join(dir, "sys"),
		Statfs: StatfsFile(filepath.Join(dir, "statfs"))})
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.01 }

func TestFixtureSets(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		set        string
		cores      int
		memTotal   uint64
		mounts     []string
		disks      []string
		ifaces     []string
		temps      map[string]float64
		ac         *bool
		batteries  int
		pressure   bool
		swap       bool
		loadOne    float64
		availBytes uint64
	}{
		{set: "owner", cores: 4, memTotal: 16132604 * 1024, availBytes: 4134492 * 1024,
			mounts: []string{"/", "/boot/efi", "/mnt/data", "/mnt/data/share"},
			disks:  []string{"nvme0n1", "nvme1n1", "sda"},
			ifaces: []string{"docker0", "enp2s0f1", "wlp3s0", "ztabcdef12"},
			temps:  map[string]float64{"acpitz": 64, "coretemp": 71, "iwlwifi_1": 42, "nvme/nvme0": 42.85, "nvme/nvme1": 44.85},
			ac:     ptr(true), batteries: 1, pressure: true, swap: true, loadOne: 0.99},
		{set: "cloud", cores: 2, memTotal: 2014000 * 1024, availBytes: 1200000 * 1024,
			mounts: []string{"/"}, disks: []string{"vda"}, ifaces: []string{"docker0", "eth0"},
			temps: map[string]float64{}, ac: nil, batteries: 0, loadOne: 0.12},
		{set: "nvidia2", cores: 8, memTotal: 65000000 * 1024, availBytes: 40000000 * 1024,
			mounts: []string{"/", "/boot/efi"}, disks: []string{"nvme0n1"}, ifaces: []string{"eno1"},
			temps: map[string]float64{"k10temp": 55}, pressure: true, swap: true, loadOne: 1.5},
		{set: "amd", cores: 8, memTotal: 65000000 * 1024, availBytes: 40000000 * 1024,
			mounts: []string{"/", "/boot/efi"}, disks: []string{"nvme0n1"}, ifaces: []string{"eno1"},
			temps: map[string]float64{"k10temp": 55}, pressure: true, swap: true, loadOne: 1.5},
		{set: "intel", cores: 8, memTotal: 65000000 * 1024, availBytes: 40000000 * 1024,
			mounts: []string{"/", "/boot/efi"}, disks: []string{"nvme0n1"}, ifaces: []string{"eno1"},
			temps: map[string]float64{"k10temp": 55}, pressure: true, swap: true, loadOne: 1.5},
	}
	for _, c := range cases {
		t.Run(c.set, func(t *testing.T) {
			col := newFixtureCollector(fixture(t, c.set))
			r, errs := col.Collect(t0)
			if len(errs) != 0 {
				t.Fatalf("errors %+v", errs)
			}
			if r.CPU.Cores != c.cores || r.CPU.TotalPercent != nil || r.CPU.PerCore != nil {
				t.Fatalf("cpu on the first sample (rates must be absent): %+v", r.CPU)
			}
			if r.CPU.Load == nil || r.CPU.Load.One != c.loadOne {
				t.Fatalf("load %+v", r.CPU.Load)
			}
			m := r.Memory
			if m.TotalBytes != c.memTotal || m.AvailableBytes != c.availBytes || m.UsedBytes != c.memTotal-c.availBytes {
				t.Fatalf("memory %+v", m)
			}
			if (m.PressureSomeAvg60 != nil) != c.pressure || (m.SwapTotalBytes > 0) != c.swap {
				t.Fatalf("pressure/swap %+v", m)
			}
			var mounts []string
			for _, d := range r.Disks {
				mounts = append(mounts, d.Mount)
				if d.TotalBytes == 0 || d.Percent <= 0 || d.Percent > 100 {
					t.Fatalf("disk %+v", d)
				}
			}
			if !slices.Equal(mounts, c.mounts) {
				t.Fatalf("mounts %v, want %v (tmpfs, overlay, squashfs left out)", mounts, c.mounts)
			}
			var disks []string
			for _, d := range r.DiskIO {
				disks = append(disks, d.Device)
				if d.ReadBytesPerSecond != nil {
					t.Fatal("disk rate on the first sample")
				}
			}
			if !slices.Equal(disks, c.disks) {
				t.Fatalf("disks %v, want %v (loop devices and partitions left out)", disks, c.disks)
			}
			var ifs []string
			for _, n := range r.Network {
				ifs = append(ifs, n.Interface)
			}
			if !slices.Equal(ifs, c.ifaces) {
				t.Fatalf("interfaces %v, want %v (lo, veth*, br-* left out)", ifs, c.ifaces)
			}
			if len(r.Temperatures) != len(c.temps) {
				t.Fatalf("temperatures %+v", r.Temperatures)
			}
			for _, tt := range r.Temperatures {
				if want, ok := c.temps[tt.ID]; !ok || !near(tt.Celsius, want) {
					t.Fatalf("temperature %s = %v, want %v (highest of the device)", tt.ID, tt.Celsius, c.temps[tt.ID])
				}
			}
			if (r.Power.ACOnline == nil) != (c.ac == nil) || (c.ac != nil && *r.Power.ACOnline != *c.ac) || len(r.Power.Batteries) != c.batteries {
				t.Fatalf("power %+v", r.Power)
			}
			if r.Power.OnBattery() {
				t.Fatal("on battery with AC online")
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

// bump rewrites a fixture's counters for a second sample.
func bumpOwner(t *testing.T, dir string) {
	t.Helper()
	// CPU: +1000 jiffies on the aggregate line: user 200, nice 50,
	// system 100, idle 500, iowait 100, irq 0, softirq 25, steal 25;
	// each core +250 with 100 idle.
	stat, _ := os.ReadFile(filepath.Join(dir, "proc", "stat"))
	var out []string
	for _, line := range strings.Split(strings.TrimRight(string(stat), "\n"), "\n") {
		f := strings.Fields(line)
		switch {
		case f[0] == "cpu":
			add := []uint64{200, 50, 100, 500, 100, 0, 25, 25}
			for i, a := range add {
				f[i+1] = addU(f[i+1], a)
			}
		case strings.HasPrefix(f[0], "cpu"):
			add := []uint64{150, 0, 0, 100, 0, 0, 0, 0}
			for i, a := range add {
				f[i+1] = addU(f[i+1], a)
			}
		}
		out = append(out, strings.Join(f, " "))
	}
	write(t, filepath.Join(dir, "proc", "stat"), strings.Join(out, "\n")+"\n")
	// Disk nvme0n1: +10240 sectors read (5 MiB), +2048 written, +2500 ms busy.
	ds, _ := os.ReadFile(filepath.Join(dir, "proc", "diskstats"))
	out = nil
	for _, line := range strings.Split(strings.TrimRight(string(ds), "\n"), "\n") {
		f := strings.Fields(line)
		if f[2] == "nvme0n1" {
			f[5] = addU(f[5], 10240)
			f[9] = addU(f[9], 2048)
			f[12] = addU(f[12], 2500)
		}
		out = append(out, strings.Join(f, " "))
	}
	write(t, filepath.Join(dir, "proc", "diskstats"), strings.Join(out, "\n")+"\n")
	// Network enp2s0f1: +5,000,000 received, +1,000,000 sent.
	nd, _ := os.ReadFile(filepath.Join(dir, "proc", "net", "dev"))
	out = nil
	for _, line := range strings.Split(strings.TrimRight(string(nd), "\n"), "\n") {
		if name, rest, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(name) == "enp2s0f1" {
			f := strings.Fields(rest)
			f[0] = addU(f[0], 5000000)
			f[8] = addU(f[8], 1000000)
			line = name + ": " + strings.Join(f, " ")
		}
		out = append(out, line)
	}
	write(t, filepath.Join(dir, "proc", "net", "dev"), strings.Join(out, "\n")+"\n")
}

func addU(s string, d uint64) string {
	var n uint64
	for _, c := range s {
		n = n*10 + uint64(c-'0')
	}
	n += d
	return itoa64(n)
}

func itoa64(n uint64) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa64(n/10) + string(rune('0'+n%10))
}

func TestRates(t *testing.T) {
	dir := copyFixture(t, "owner")
	col := newFixtureCollector(dir)
	t0 := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	col.Collect(t0)
	bumpOwner(t, dir)
	r, errs := col.Collect(t0.Add(5 * time.Second))
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	c := r.CPU
	if c.TotalPercent == nil || !near(*c.TotalPercent, 40) || !near(*c.UserPercent, 25) || !near(*c.SystemPercent, 12.5) ||
		!near(*c.IOWaitPercent, 10) || !near(*c.StealPercent, 2.5) {
		t.Fatalf("cpu split: total %v user %v system %v iowait %v steal %v", *c.TotalPercent, *c.UserPercent, *c.SystemPercent, *c.IOWaitPercent, *c.StealPercent)
	}
	if len(c.PerCore) != 4 || !near(c.PerCore[0], 60) {
		t.Fatalf("per core %v", c.PerCore)
	}
	for _, d := range r.DiskIO {
		if d.Device != "nvme0n1" {
			if d.ReadBytesPerSecond == nil || *d.ReadBytesPerSecond != 0 {
				t.Fatalf("idle disk %+v", d)
			}
			continue
		}
		if !near(*d.ReadBytesPerSecond, 10240*512/5.0) || !near(*d.WriteBytesPerSecond, 2048*512/5.0) || !near(*d.BusyPercent, 50) {
			t.Fatalf("nvme0n1 read %v write %v busy %v", *d.ReadBytesPerSecond, *d.WriteBytesPerSecond, *d.BusyPercent)
		}
	}
	for _, n := range r.Network {
		if n.Interface == "enp2s0f1" && (!near(*n.RxBytesPerSecond, 1e6) || !near(*n.TxBytesPerSecond, 2e5)) {
			t.Fatalf("enp2s0f1 %v %v", *n.RxBytesPerSecond, *n.TxBytesPerSecond)
		}
	}
	v := flatten(r, nil)
	for _, k := range []string{"cpu.total", "cpu.core{3}", "diskio.read{nvme0n1}", "net.rx{enp2s0f1}", "mem.available", "temp{coretemp}",
		"disk.used{/mnt/data}", "power.ac", "battery.capacity{BAT0}", "load.15", "mem.pressure", "swap.used"} {
		if _, ok := v[k]; !ok {
			t.Errorf("flattened values lack %s: %v", k, v)
		}
	}
}

// TestCountersNeverGoNegative: a counter that goes back (wrap, reset) or an
// interface that disappears and comes back gives no value for that sample,
// never a negative rate or a spike.
func TestCountersNeverGoNegative(t *testing.T) {
	dir := copyFixture(t, "cloud")
	col := newFixtureCollector(dir)
	t0 := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	devPath := filepath.Join(dir, "proc", "net", "dev")
	dev := func(eth0 bool, rx, tx uint64) {
		ifs := netdevText([][3]any{{"lo", uint64(1), uint64(1)}})
		if eth0 {
			ifs = netdevText([][3]any{{"lo", uint64(1), uint64(1)}, {"eth0", rx, tx}})
		}
		write(t, devPath, ifs)
	}
	rate := func(r Reading) *float64 {
		for _, n := range r.Network {
			if n.Interface == "eth0" {
				return n.RxBytesPerSecond
			}
		}
		return nil
	}
	dev(true, 1000, 1000)
	col.Collect(t0)
	dev(true, 6000, 2000)
	if r, _ := col.Collect(t0.Add(5 * time.Second)); rate(r) == nil || *rate(r) != 1000 {
		t.Fatalf("normal rate %v", rate(r))
	}
	dev(true, 100, 50) // wrapped / reset
	if r, _ := col.Collect(t0.Add(10 * time.Second)); rate(r) != nil {
		t.Fatalf("a counter that went back must give no value, got %v", *rate(r))
	}
	dev(true, 600, 100)
	if r, _ := col.Collect(t0.Add(15 * time.Second)); rate(r) == nil || *rate(r) != 100 {
		t.Fatalf("rate after the reset %v", rate(r))
	}
	dev(false, 0, 0) // gone
	if r, _ := col.Collect(t0.Add(20 * time.Second)); len(r.Network) != 0 {
		t.Fatalf("vanished interface still listed: %+v", r.Network)
	}
	dev(true, 99999999, 99999999) // back, with other counters
	if r, _ := col.Collect(t0.Add(25 * time.Second)); rate(r) != nil {
		t.Fatalf("a returning interface is a new baseline, got %v", *rate(r))
	}
	dev(true, 99999999+500, 99999999)
	if r, _ := col.Collect(t0.Add(30 * time.Second)); rate(r) == nil || *rate(r) != 100 {
		t.Fatalf("rate after return %v", rate(r))
	}
	// CPU counters going back (another fixture swapped in) give no split.
	stat := filepath.Join(dir, "proc", "stat")
	write(t, stat, "cpu  1 1 1 1 1 0 0 0 0 0\ncpu0 1 1 1 1 1 0 0 0 0 0\ncpu1 0 0 0 0 0 0 0 0 0 0\n")
	if r, _ := col.Collect(t0.Add(35 * time.Second)); r.CPU.TotalPercent != nil {
		t.Fatalf("cpu went back, got %v", *r.CPU.TotalPercent)
	}
}

func netdevText(rows [][3]any) string {
	var b strings.Builder
	b.WriteString("Inter-|   Receive |  Transmit\n face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop fifo colls carrier compressed\n")
	for _, r := range rows {
		b.WriteString(r[0].(string) + ": " + itoa64(r[1].(uint64)) + " 1 0 0 0 0 0 0 " + itoa64(r[2].(uint64)) + " 1 0 0 0 0 0 0\n")
	}
	return b.String()
}

func TestPowerOnBattery(t *testing.T) {
	dir := copyFixture(t, "owner")
	write(t, filepath.Join(dir, "sys/class/power_supply/AC/online"), "0\n")
	bat := filepath.Join(dir, "sys/class/power_supply/BAT0")
	write(t, filepath.Join(bat, "status"), "Discharging\n")
	write(t, filepath.Join(bat, "capacity"), "18\n")
	write(t, filepath.Join(bat, "charge_now"), "720000\n")
	write(t, filepath.Join(bat, "current_now"), "1440000\n")
	r, _ := newFixtureCollector(dir).Collect(time.Now())
	p := r.Power
	if !p.OnBattery() || len(p.Batteries) != 1 {
		t.Fatalf("power %+v", p)
	}
	b := p.Batteries[0]
	if b.Status != "discharging" || *b.CapacityPercent != 18 || b.SecondsRemaining == nil || *b.SecondsRemaining != 1800 {
		t.Fatalf("battery %+v remaining %v", b, b.SecondsRemaining)
	}
	// A peripheral's battery does not count.
	write(t, filepath.Join(bat, "scope"), "Device\n")
	if r, _ := newFixtureCollector(dir).Collect(time.Now()); len(r.Power.Batteries) != 0 || r.Power.OnBattery() {
		t.Fatalf("device battery counted: %+v", r.Power)
	}
}

func TestMissingSourcesAreReported(t *testing.T) {
	dir := t.TempDir()
	r, errs := newFixtureCollector(dir).Collect(time.Now())
	if len(errs) != 5 {
		t.Fatalf("errors %+v", errs)
	}
	if len(r.Disks) != 0 || len(r.Temperatures) != 0 || r.Power.ACOnline != nil || len(r.Power.Batteries) != 0 {
		t.Fatalf("reading %+v", r)
	}
}

func TestMountUnescape(t *testing.T) {
	if got := unescapeMount(`/mnt/my\040disk`); got != "/mnt/my disk" {
		t.Fatal(got)
	}
	if got := unescapeMount(`/a\\b`); got != `/a\\b` {
		t.Fatal(got)
	}
}

func TestKeys(t *testing.T) {
	if n, l := SplitKey("disk.used{/mnt/data}"); n != "disk.used" || l != "/mnt/data" {
		t.Fatal(n, l)
	}
	if n, l := SplitKey("cpu.total"); n != "cpu.total" || l != "" {
		t.Fatal(n, l)
	}
	for _, m := range Metrics {
		if !ValidCategory(m.Category) {
			t.Errorf("metric %s: unknown category %s", m.Name, m.Category)
		}
	}
	keys := sortedKeys(map[string]bool{"cpu.core{10}": true, "cpu.core{2}": true, "cpu.total": true, "mem.used": true})
	if !slices.Equal(keys, []string{"cpu.total", "cpu.core{2}", "cpu.core{10}", "mem.used"}) {
		t.Fatal(keys)
	}
}

// SPEC-0024: one entry per hwmon device; a name seen twice is split by
// device (or by hwmon order), limits come from max/crit, GPU hwmon is left
// to the GPU readings.
func TestTemperaturesByDevice(t *testing.T) {
	col := newFixtureCollector(fixture(t, "owner"))
	r, _ := col.Collect(time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC))
	by := map[string]Temperature{}
	for _, x := range r.Temperatures {
		by[x.ID] = x
	}
	cpu, n0, n1 := by["coretemp"], by["nvme/nvme0"], by["nvme/nvme1"]
	if cpu.Sensor != "coretemp" || cpu.WarningCelsius == nil || *cpu.WarningCelsius != 84 || cpu.CriticalCelsius == nil || *cpu.CriticalCelsius != 100 {
		t.Fatalf("coretemp %+v", cpu)
	}
	if n0.Sensor != "nvme" || n0.Device != "nvme0" || n0.Model != "INTEL SSDPEKKW256G8" || !near(*n0.WarningCelsius, 74.85) || !near(*n0.CriticalCelsius, 79.85) {
		t.Fatalf("nvme0 %+v", n0)
	}
	if n1.Device != "nvme1" || !near(*n1.WarningCelsius, 79.85) {
		t.Fatalf("nvme1 %+v", n1)
	}
	if a := by["acpitz"]; a.WarningCelsius != nil || a.CriticalCelsius != nil {
		t.Fatalf("acpitz has no limits: %+v", a)
	}

	dir := t.TempDir()
	hw := func(n, name string, files map[string]string) {
		d := filepath.Join(dir, "sys", "class", "hwmon", n)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(d, "name"), name+"\n")
		for f, v := range files {
			write(t, filepath.Join(d, f), v+"\n")
		}
	}
	hw("hwmon10", "drivetemp", map[string]string{"temp1_input": "41000", "temp1_max": "0", "temp1_crit": "65261850"})
	hw("hwmon2", "drivetemp", map[string]string{"temp1_input": "39000", "temp1_max": "90000", "temp1_crit": "80000"})
	hw("hwmon3", "amdgpu", map[string]string{"temp1_input": "60000"})
	hw("hwmon4", "BAT0", map[string]string{})
	r2 := NewCollector(CollectorOptions{ProcRoot: filepath.Join(dir, "proc"), SysRoot: filepath.Join(dir, "sys")}).temperatures()
	if len(r2) != 2 {
		t.Fatalf("want two drivetemp entries, amdgpu and sensorless hwmon left out: %+v", r2)
	}
	first, second := r2[0], r2[1]
	if first.ID != "drivetemp#1" || first.Celsius != 39 || second.ID != "drivetemp#2" || second.Celsius != 41 {
		t.Fatalf("split by hwmon order (hwmon2 before hwmon10): %+v", r2)
	}
	if first.WarningCelsius != nil || first.CriticalCelsius == nil || *first.CriticalCelsius != 80 {
		t.Fatalf("a warning not below critical is dropped: %+v", first)
	}
	if second.WarningCelsius != nil || second.CriticalCelsius != nil {
		t.Fatalf("limits outside 1-150 are ignored: %+v", second)
	}
}
