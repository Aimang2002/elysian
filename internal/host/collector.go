package host

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// DefaultNetExclude are the interfaces left out by default: loopback,
// container veth pairs and Docker's user-defined bridges.
var DefaultNetExclude = []string{"lo", "veth*", "br-*"}

// diskFSTypes are the file systems counted as real disks.
var diskFSTypes = map[string]bool{
	"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true, "vfat": true, "exfat": true,
	"ntfs": true, "ntfs3": true, "fuseblk": true, "zfs": true, "f2fs": true, "jfs": true, "reiserfs": true,
	"hfsplus": true, "bcachefs": true,
}

// virtualBlock are block device name prefixes that are not physical
// disks.
var virtualBlock = []string{"loop", "ram", "zram", "dm-", "md", "sr", "fd", "nbd"}

// CollectorOptions configures a Collector.
type CollectorOptions struct {
	// ProcRoot and SysRoot replace /proc and /sys (fixtures).
	ProcRoot string
	SysRoot  string
	// NetExclude are glob patterns of interfaces to leave out (default
	// DefaultNetExclude).
	NetExclude []string
	// Statfs measures a mounted file system (default stats.SampleDisk).
	Statfs func(mount string) (core.DiskUsage, bool)
}

type cpuTimes struct {
	user, nice, system, idle, iowait, irq, softirq, steal uint64
}

func (t cpuTimes) total() uint64 {
	return t.user + t.nice + t.system + t.idle + t.iowait + t.irq + t.softirq + t.steal
}

type diskCounters struct{ readSectors, writeSectors, ioTicks uint64 }

// Collector reads the machine. It keeps the previous counters to compute
// rates; it is not safe for concurrent use.
type Collector struct {
	o        CollectorOptions
	prevAt   time.Time
	prevCPU  map[string]cpuTimes
	prevDisk map[string]diskCounters
	prevNet  map[string][2]uint64
}

// NewCollector creates a collector.
func NewCollector(o CollectorOptions) *Collector {
	if o.ProcRoot == "" {
		o.ProcRoot = "/proc"
	}
	if o.SysRoot == "" {
		o.SysRoot = "/sys"
	}
	if o.NetExclude == nil {
		o.NetExclude = DefaultNetExclude
	}
	return &Collector{o: o}
}

func (c *Collector) proc(p ...string) string {
	return filepath.Join(append([]string{c.o.ProcRoot}, p...)...)
}

func (c *Collector) sys(p ...string) string {
	return filepath.Join(append([]string{c.o.SysRoot}, p...)...)
}

// Collect takes one sample at now. Sources that cannot be read are
// reported and left empty; optional ones (pressure, sensors, power
// supplies) are silently absent.
func (c *Collector) Collect(now time.Time) (Reading, []SourceError) {
	return c.collect(now, true)
}

// CollectFast reads only the cheap sources, a few small files under /proc:
// CPU and load, memory, disk throughput and network (the live sampler,
// SPEC-0009). Disks, temperatures and power are left empty. A collector
// keeps one set of previous counters, so it is used either with Collect
// or with CollectFast.
func (c *Collector) CollectFast(now time.Time) (Reading, []SourceError) {
	return c.collect(now, false)
}

func (c *Collector) collect(now time.Time, full bool) (Reading, []SourceError) {
	r := Reading{Time: now, Disks: []Disk{}, DiskIO: []DiskIO{}, Network: []NetIf{}, Temperatures: []Temperature{}, Power: Power{Batteries: []Battery{}}}
	var errs []SourceError
	fail := func(src string, err error) { errs = append(errs, SourceError{Source: src, Message: err.Error()}) }
	elapsed := 0.0
	if !c.prevAt.IsZero() {
		elapsed = now.Sub(c.prevAt).Seconds()
	}
	if err := c.cpu(&r, elapsed); err != nil {
		fail("cpu", err)
	}
	if err := c.memory(&r); err != nil {
		fail("memory", err)
	}
	if full {
		if err := c.disks(&r); err != nil {
			fail("disks", err)
		}
	}
	if err := c.diskIO(&r, elapsed); err != nil {
		fail("disk_io", err)
	}
	if err := c.network(&r, elapsed); err != nil {
		fail("network", err)
	}
	if full {
		r.Temperatures = c.temperatures()
		r.Power = c.power()
	}
	c.prevAt = now
	return r, errs
}

func pct(part, whole uint64) *float64 {
	v := float64(part) / float64(whole) * 100
	return &v
}

// --- CPU ----------------------------------------------------------------------

func parseCPULine(fields []string) (cpuTimes, bool) {
	if len(fields) < 5 {
		return cpuTimes{}, false
	}
	v := make([]uint64, 8)
	for i := 0; i < 8 && i+1 < len(fields); i++ {
		n, err := strconv.ParseUint(fields[i+1], 10, 64)
		if err != nil {
			return cpuTimes{}, false
		}
		v[i] = n
	}
	return cpuTimes{v[0], v[1], v[2], v[3], v[4], v[5], v[6], v[7]}, true
}

// cpuDelta returns cur - prev, false when a counter went back or nothing
// elapsed.
func cpuDelta(cur, prev cpuTimes) (cpuTimes, bool) {
	a := []uint64{cur.user, cur.nice, cur.system, cur.idle, cur.iowait, cur.irq, cur.softirq, cur.steal}
	b := []uint64{prev.user, prev.nice, prev.system, prev.idle, prev.iowait, prev.irq, prev.softirq, prev.steal}
	d := make([]uint64, 8)
	for i := range a {
		if a[i] < b[i] {
			return cpuTimes{}, false
		}
		d[i] = a[i] - b[i]
	}
	t := cpuTimes{d[0], d[1], d[2], d[3], d[4], d[5], d[6], d[7]}
	return t, t.total() > 0
}

func (c *Collector) cpu(r *Reading, elapsed float64) error {
	data, err := os.ReadFile(c.proc("stat"))
	if err != nil {
		return err
	}
	cur := map[string]cpuTimes{}
	var cores []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 || !strings.HasPrefix(f[0], "cpu") {
			continue
		}
		t, ok := parseCPULine(f)
		if !ok {
			continue
		}
		cur[f[0]] = t
		if f[0] != "cpu" {
			cores = append(cores, f[0])
		}
	}
	if _, ok := cur["cpu"]; !ok {
		return errors.New("no cpu line in stat")
	}
	r.CPU.Cores = len(cores)
	if c.prevCPU != nil && elapsed > 0 {
		if d, ok := cpuDelta(cur["cpu"], c.prevCPU["cpu"]); ok {
			tot := d.total()
			r.CPU.UserPercent = pct(d.user+d.nice, tot)
			r.CPU.SystemPercent = pct(d.system+d.irq+d.softirq, tot)
			r.CPU.IOWaitPercent = pct(d.iowait, tot)
			r.CPU.StealPercent = pct(d.steal, tot)
			r.CPU.TotalPercent = pct(tot-d.idle-d.iowait, tot)
		}
		per := make([]float64, 0, len(cores))
		complete := true
		for _, name := range cores {
			prev, had := c.prevCPU[name]
			d, ok := cpuDelta(cur[name], prev)
			if !had || !ok {
				complete = false
				break
			}
			per = append(per, *pct(d.total()-d.idle-d.iowait, d.total()))
		}
		if complete && r.CPU.TotalPercent != nil {
			r.CPU.PerCore = per
		}
	}
	c.prevCPU = cur
	if la, err := os.ReadFile(c.proc("loadavg")); err == nil {
		f := strings.Fields(string(la))
		if len(f) >= 3 {
			one, e1 := strconv.ParseFloat(f[0], 64)
			five, e2 := strconv.ParseFloat(f[1], 64)
			fifteen, e3 := strconv.ParseFloat(f[2], 64)
			if e1 == nil && e2 == nil && e3 == nil {
				r.CPU.Load = &Load{One: one, Five: five, Fifteen: fifteen}
			}
		}
	}
	return nil
}

// --- memory --------------------------------------------------------------------

func (c *Collector) memory(r *Reading) error {
	data, err := os.ReadFile(c.proc("meminfo"))
	if err != nil {
		return err
	}
	kv := map[string]uint64{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		f := strings.Fields(v)
		if len(f) == 0 {
			continue
		}
		n, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		if len(f) > 1 && f[1] == "kB" {
			n *= 1024
		}
		kv[strings.TrimSpace(k)] = n
	}
	total, ok := kv["MemTotal"]
	if !ok {
		return errors.New("no MemTotal in meminfo")
	}
	avail, ok := kv["MemAvailable"]
	if !ok { // kernels before 3.14
		avail = kv["MemFree"] + kv["Buffers"] + kv["Cached"]
	}
	avail = min(avail, total)
	m := &r.Memory
	m.TotalBytes, m.AvailableBytes, m.UsedBytes = total, avail, total-avail
	m.CachedBytes = kv["Cached"] + kv["Buffers"]
	m.SwapTotalBytes = kv["SwapTotal"]
	if free := kv["SwapFree"]; free <= m.SwapTotalBytes {
		m.SwapUsedBytes = m.SwapTotalBytes - free
	}
	if psi, err := os.ReadFile(c.proc("pressure", "memory")); err == nil {
		for _, line := range strings.Split(string(psi), "\n") {
			f := strings.Fields(line)
			if len(f) == 0 || f[0] != "some" {
				continue
			}
			for _, x := range f[1:] {
				if v, ok := strings.CutPrefix(x, "avg60="); ok {
					if n, err := strconv.ParseFloat(v, 64); err == nil {
						m.PressureSomeAvg60 = &n
					}
				}
			}
		}
	}
	return nil
}

// --- disks -----------------------------------------------------------------------

// unescapeMount decodes the octal escapes of /proc/mounts (\040 is a
// space).
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func (c *Collector) disks(r *Reading) error {
	data, err := os.ReadFile(c.proc("mounts"))
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || !diskFSTypes[f[2]] {
			continue
		}
		dev, mount := f[0], unescapeMount(f[1])
		if seen[dev] {
			continue // the same file system mounted again (bind mounts, subvolumes)
		}
		seen[dev] = true
		if c.o.Statfs == nil {
			continue
		}
		u, ok := c.o.Statfs(mount)
		if !ok || u.TotalBytes == 0 {
			continue
		}
		r.Disks = append(r.Disks, Disk{Mount: mount, Device: dev, FSType: f[2], TotalBytes: u.TotalBytes, UsedBytes: u.UsedBytes, Percent: u.Percent})
	}
	sort.Slice(r.Disks, func(i, j int) bool { return r.Disks[i].Mount < r.Disks[j].Mount })
	return nil
}

// physicalDisks lists the whole disks of /sys/block that are not virtual;
// nil when /sys/block cannot be read.
func (c *Collector) physicalDisks() map[string]bool {
	entries, err := os.ReadDir(c.sys("block"))
	if err != nil {
		return nil
	}
	out := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if slices.ContainsFunc(virtualBlock, func(p string) bool { return strings.HasPrefix(name, p) }) {
			continue
		}
		out[name] = true
	}
	return out
}

// looksLikePartition guesses partitions when /sys/block is not readable:
// sda1, nvme0n1p2, mmcblk0p1.
func looksLikePartition(name string) bool {
	if name == "" || name[len(name)-1] < '0' || name[len(name)-1] > '9' {
		return false
	}
	if strings.HasPrefix(name, "nvme") || strings.HasPrefix(name, "mmcblk") {
		return strings.Contains(name[1:], "p")
	}
	return true
}

func (c *Collector) diskIO(r *Reading, elapsed float64) error {
	data, err := os.ReadFile(c.proc("diskstats"))
	if err != nil {
		return err
	}
	phys := c.physicalDisks()
	cur := map[string]diskCounters{}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 14 {
			continue
		}
		name := f[2]
		if phys != nil {
			if !phys[name] {
				continue
			}
		} else if looksLikePartition(name) || slices.ContainsFunc(virtualBlock, func(p string) bool { return strings.HasPrefix(name, p) }) {
			continue
		}
		num := func(i int) uint64 { n, _ := strconv.ParseUint(f[3+i], 10, 64); return n }
		cur[name] = diskCounters{readSectors: num(2), writeSectors: num(6), ioTicks: num(9)}
	}
	names := make([]string, 0, len(cur))
	for n := range cur {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		d := DiskIO{Device: n}
		now := cur[n]
		if prev, ok := c.prevDisk[n]; ok && elapsed > 0 &&
			now.readSectors >= prev.readSectors && now.writeSectors >= prev.writeSectors && now.ioTicks >= prev.ioTicks {
			rd := float64(now.readSectors-prev.readSectors) * 512 / elapsed
			wr := float64(now.writeSectors-prev.writeSectors) * 512 / elapsed
			busy := min(float64(now.ioTicks-prev.ioTicks)/(elapsed*1000)*100, 100)
			d.ReadBytesPerSecond, d.WriteBytesPerSecond, d.BusyPercent = &rd, &wr, &busy
		}
		r.DiskIO = append(r.DiskIO, d)
	}
	c.prevDisk = cur
	return nil
}

// --- network ----------------------------------------------------------------------

func (c *Collector) excludedIf(name string) bool {
	for _, p := range c.o.NetExclude {
		if ok, _ := path.Match(p, name); ok {
			return true
		}
	}
	return false
}

func (c *Collector) network(r *Reading, elapsed float64) error {
	data, err := os.ReadFile(c.proc("net", "dev"))
	if err != nil {
		return err
	}
	cur := map[string][2]uint64{}
	var names []string
	for _, line := range strings.Split(string(data), "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		f := strings.Fields(rest)
		if len(f) < 9 || c.excludedIf(name) {
			continue
		}
		rx, e1 := strconv.ParseUint(f[0], 10, 64)
		tx, e2 := strconv.ParseUint(f[8], 10, 64)
		if e1 != nil || e2 != nil {
			continue
		}
		cur[name] = [2]uint64{rx, tx}
		names = append(names, name)
	}
	sort.Strings(names)
	for _, n := range names {
		nf := NetIf{Interface: n}
		now := cur[n]
		// An interface that disappeared and came back has no previous
		// counters (a new baseline); a counter that went back is dropped.
		if prev, ok := c.prevNet[n]; ok && elapsed > 0 && now[0] >= prev[0] && now[1] >= prev[1] {
			rx := float64(now[0]-prev[0]) / elapsed
			tx := float64(now[1]-prev[1]) / elapsed
			nf.RxBytesPerSecond, nf.TxBytesPerSecond = &rx, &tx
		}
		r.Network = append(r.Network, nf)
	}
	c.prevNet = cur
	return nil
}

// --- sensors and power ---------------------------------------------------------------

func readTrim(p string) (string, error) {
	b, err := os.ReadFile(p)
	return strings.TrimSpace(string(b)), err
}

func readInt(p string) (int64, bool) {
	s, err := readTrim(p)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

// gpuHwmon are the hwmon names of graphics cards: their temperature is
// already in the GPU readings, so the sensor list leaves them out.
var gpuHwmon = map[string]bool{"amdgpu": true, "nouveau": true, "radeon": true}

// tempLimit keeps a hwmon max/crit value that is a plausible temperature:
// some hardware reports 0 or tens of thousands of degrees.
func tempLimit(v float64) bool { return v >= 1 && v <= 150 }

// hwmonDevice names the device behind a hwmon directory: DEVNAME from its
// uevent (nvme0), else the directory the device link points at.
func hwmonDevice(dir string) string {
	if b, err := os.ReadFile(filepath.Join(dir, "device", "uevent")); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "DEVNAME="); ok && v != "" {
				return filepath.Base(v)
			}
		}
	}
	if t, err := os.Readlink(filepath.Join(dir, "device")); err == nil {
		return filepath.Base(t)
	}
	return ""
}

// hwmonIndex orders hwmon directories by their number (hwmon2 before hwmon10).
func hwmonIndex(name string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(name, "hwmon"))
	if err != nil {
		return 1 << 30
	}
	return n
}

// temperatures reads /sys/class/hwmon (SPEC-0024): one entry per hwmon
// directory with temperature inputs, its highest reading, and the lowest
// max and crit of those inputs as the hardware's warning and critical
// levels. A name seen once keeps the name as its id, so its curve goes on;
// a name seen on several devices is split into name/device (nvme/nvme0),
// or name#n by hwmon order when the device has no name.
func (c *Collector) temperatures() []Temperature {
	out := []Temperature{}
	entries, err := os.ReadDir(c.sys("class", "hwmon"))
	if err != nil {
		return out
	}
	sort.SliceStable(entries, func(i, j int) bool { return hwmonIndex(entries[i].Name()) < hwmonIndex(entries[j].Name()) })
	var found []Temperature
	for _, e := range entries {
		dir := c.sys("class", "hwmon", e.Name())
		name, err := readTrim(filepath.Join(dir, "name"))
		if err != nil || name == "" || gpuHwmon[name] {
			continue
		}
		files, _ := os.ReadDir(dir)
		var t Temperature
		seen := false
		for _, f := range files {
			n := f.Name()
			if !strings.HasPrefix(n, "temp") || !strings.HasSuffix(n, "_input") {
				continue
			}
			v, ok := readInt(filepath.Join(dir, n))
			if !ok {
				continue
			}
			if x := float64(v) / 1000; !seen || x > t.Celsius {
				t.Celsius = x
			}
			seen = true
			base := strings.TrimSuffix(n, "_input")
			for suffix, dst := range map[string]**float64{"_max": &t.WarningCelsius, "_crit": &t.CriticalCelsius} {
				if l, ok := readInt(filepath.Join(dir, base+suffix)); ok {
					if x := float64(l) / 1000; tempLimit(x) && (*dst == nil || x < **dst) {
						*dst = &x
					}
				}
			}
		}
		if !seen {
			continue
		}
		if t.WarningCelsius != nil && t.CriticalCelsius != nil && *t.WarningCelsius >= *t.CriticalCelsius {
			t.WarningCelsius = nil
		}
		t.Sensor = name
		t.Device = hwmonDevice(dir)
		if m, err := readTrim(filepath.Join(dir, "device", "model")); err == nil {
			t.Model = m
		}
		found = append(found, t)
	}
	count := map[string]int{}
	for _, t := range found {
		count[t.Sensor]++
	}
	nth := map[string]int{}
	for _, t := range found {
		nth[t.Sensor]++
		switch {
		case count[t.Sensor] == 1:
			t.ID = t.Sensor
		case t.Device != "":
			t.ID = t.Sensor + "/" + t.Device
		default:
			t.ID = fmt.Sprintf("%s#%d", t.Sensor, nth[t.Sensor])
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (c *Collector) power() Power {
	p := Power{Batteries: []Battery{}}
	base := c.sys("class", "power_supply")
	entries, err := os.ReadDir(base)
	if err != nil {
		return p
	}
	var acSeen, acOn bool
	for _, e := range entries {
		dir := filepath.Join(base, e.Name())
		typ, _ := readTrim(filepath.Join(dir, "type"))
		switch typ {
		case "Mains":
			if v, ok := readInt(filepath.Join(dir, "online")); ok {
				acSeen = true
				acOn = acOn || v == 1
			}
		case "Battery":
			if scope, _ := readTrim(filepath.Join(dir, "scope")); scope == "Device" {
				continue // a peripheral's battery (mouse, keyboard)
			}
			if present, ok := readInt(filepath.Join(dir, "present")); ok && present == 0 {
				continue
			}
			p.Batteries = append(p.Batteries, readBattery(e.Name(), dir))
		}
	}
	if acSeen {
		p.ACOnline = &acOn
	}
	return p
}

func readBattery(name, dir string) Battery {
	b := Battery{Name: name, Status: "unknown"}
	if v, ok := readInt(filepath.Join(dir, "capacity")); ok {
		n := int(max(0, min(v, 100)))
		b.CapacityPercent = &n
	}
	if s, err := readTrim(filepath.Join(dir, "status")); err == nil && s != "" {
		b.Status = strings.ReplaceAll(strings.ToLower(s), " ", "_")
	}
	// Charge (µAh, µA) or energy (µWh, µW): the same arithmetic.
	now, okNow := readInt(filepath.Join(dir, "charge_now"))
	full, okFull := readInt(filepath.Join(dir, "charge_full"))
	rate, okRate := readInt(filepath.Join(dir, "current_now"))
	if !okNow {
		now, okNow = readInt(filepath.Join(dir, "energy_now"))
		full, okFull = readInt(filepath.Join(dir, "energy_full"))
		rate, okRate = readInt(filepath.Join(dir, "power_now"))
	}
	if rate < 0 {
		rate = -rate // some drivers report discharge as negative
	}
	if okNow && okRate && rate > 0 {
		var secs int64 = -1
		switch b.Status {
		case "discharging":
			secs = now * 3600 / rate
		case "charging":
			if okFull && full > now {
				secs = (full - now) * 3600 / rate
			}
		}
		if secs >= 0 {
			b.SecondsRemaining = &secs
		}
	}
	return b
}

// --- statfs fixture -----------------------------------------------------------------

// StatfsFile returns a Statfs that reads sizes from a file instead of the
// file systems (fixtures): one line per mount point, "<mount> <total
// bytes> <used bytes> <available bytes>"; lines starting with # are
// comments.
func StatfsFile(file string) func(string) (core.DiskUsage, bool) {
	return func(mount string) (core.DiskUsage, bool) {
		data, err := os.ReadFile(file)
		if err != nil {
			return core.DiskUsage{}, false
		}
		for _, line := range strings.Split(string(data), "\n") {
			f := strings.Fields(line)
			if len(f) != 4 || strings.HasPrefix(f[0], "#") || f[0] != mount {
				continue
			}
			var v [3]uint64
			for i := range v {
				n, err := strconv.ParseUint(f[i+1], 10, 64)
				if err != nil {
					return core.DiskUsage{}, false
				}
				v[i] = n
			}
			d := core.DiskUsage{Path: mount, Mount: mount, TotalBytes: v[0], UsedBytes: v[1], Device: mount}
			if v[1]+v[2] > 0 {
				d.Percent = float64(v[1]) * 100 / float64(v[1]+v[2])
			}
			return d, true
		}
		return core.DiskUsage{}, false
	}
}
