package host

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// PCI vendor ids of /sys/class/drm/card*/device/vendor.
const (
	VendorNVIDIA = "0x10de"
	VendorAMD    = "0x1002"
	VendorIntel  = "0x8086"
)

// Card is a DRM card of /sys/class/drm.
type Card struct {
	Name   string // card0
	Vendor string // 0x10de
	Device string // 0x1c8d
	Driver string // i915, amdgpu, nvidia
	// Dir is the card's device directory (…/card0/device).
	Dir string
}

// GPUCollector handles one kind of GPU (SPEC-0008 3.2). Collectors are
// probed in order and every card belongs to exactly one of them.
//
// Implementations must not block in GPUs: values are produced in Run (or
// read cheaply from sysfs) and GPUs returns the latest ones.
type GPUCollector interface {
	// Name is the collector's name ("nvidia", "amd", "other").
	Name() string
	// Probe takes the cards it handles out of cards and returns the rest,
	// and whether it handles any GPU (a collector may handle GPUs without
	// a DRM card: nvidia-smi on the PATH).
	Probe(cards []Card) (rest []Card, active bool)
	// Run does the collector's background work until ctx is done; it may
	// return at once.
	Run(ctx context.Context)
	// GPUs returns the current state of its GPUs.
	GPUs() []GPU
}

var cardName = regexp.MustCompile(`^card[0-9]+$`)

// ListCards reads the DRM cards under sysRoot (connectors such as
// card1-HDMI-A-1 are skipped), sorted by name.
func ListCards(sysRoot string) []Card {
	base := filepath.Join(sysRoot, "class", "drm")
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	var out []Card
	for _, e := range entries {
		if !cardName.MatchString(e.Name()) {
			continue
		}
		dir := filepath.Join(base, e.Name(), "device")
		vendor, err := readTrim(filepath.Join(dir, "vendor"))
		if err != nil || vendor == "" {
			continue
		}
		c := Card{Name: e.Name(), Vendor: strings.ToLower(vendor), Dir: dir}
		c.Device, _ = readTrim(filepath.Join(dir, "device"))
		if ue, err := os.ReadFile(filepath.Join(dir, "uevent")); err == nil {
			for _, l := range strings.Split(string(ue), "\n") {
				if v, ok := strings.CutPrefix(l, "DRIVER="); ok {
					c.Driver = strings.TrimSpace(v)
				}
			}
		}
		if c.Driver == "" {
			if l, err := os.Readlink(filepath.Join(dir, "driver")); err == nil {
				c.Driver = filepath.Base(l)
			}
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return cardNum(out[i].Name) < cardNum(out[j].Name) })
	return out
}

func cardNum(name string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(name, "card"))
	return n
}

// vendorName is the vendor in GPU.Vendor.
func vendorName(id string) string {
	switch id {
	case VendorNVIDIA:
		return "nvidia"
	case VendorAMD:
		return "amd"
	case VendorIntel:
		return "intel"
	}
	return id
}

func cardTitle(c Card) string {
	title := map[string]string{VendorNVIDIA: "NVIDIA", VendorAMD: "AMD", VendorIntel: "Intel"}[c.Vendor]
	if title == "" {
		title = "GPU " + c.Vendor
	}
	if c.Device != "" {
		title += " " + c.Device
	}
	if c.Driver != "" {
		title += " (" + c.Driver + ")"
	}
	return title
}

// --- AMD ----------------------------------------------------------------------

// AMDCollector reads AMD cards from sysfs: gpu_busy_percent, VRAM and the
// card's hwmon (temperature, power).
type AMDCollector struct{ cards []Card }

// Name implements GPUCollector.
func (*AMDCollector) Name() string { return "amd" }

// Probe implements GPUCollector: AMD cards that report gpu_busy_percent.
func (a *AMDCollector) Probe(cards []Card) ([]Card, bool) {
	var rest []Card
	for _, c := range cards {
		if _, err := os.Stat(filepath.Join(c.Dir, "gpu_busy_percent")); c.Vendor == VendorAMD && err == nil {
			a.cards = append(a.cards, c)
			continue
		}
		rest = append(rest, c)
	}
	return rest, len(a.cards) > 0
}

// Run implements GPUCollector (nothing in the background).
func (*AMDCollector) Run(context.Context) {}

// GPUs implements GPUCollector.
func (a *AMDCollector) GPUs() []GPU {
	out := make([]GPU, 0, len(a.cards))
	for _, c := range a.cards {
		g := GPU{ID: c.Name, Vendor: "amd", Name: cardTitle(c), State: GPUOK}
		if n, err := readTrim(filepath.Join(c.Dir, "product_name")); err == nil && n != "" {
			g.Name = n
		}
		f := func(name string, scale float64) *float64 {
			v, ok := readInt(filepath.Join(c.Dir, name))
			if !ok {
				return nil
			}
			x := float64(v) * scale
			return &x
		}
		g.UtilizationPercent = f("gpu_busy_percent", 1)
		g.MemoryUsedBytes = f("mem_info_vram_used", 1)
		g.MemoryTotalBytes = f("mem_info_vram_total", 1)
		if g.UtilizationPercent == nil {
			g.State, g.Message = GPUDriverError, "gpu_busy_percent cannot be read"
		}
		if hw, err := os.ReadDir(filepath.Join(c.Dir, "hwmon")); err == nil {
			for _, h := range hw {
				dir := filepath.Join("hwmon", h.Name())
				if g.TemperatureCelsius == nil {
					g.TemperatureCelsius = f(filepath.Join(dir, "temp1_input"), 0.001)
				}
				if g.PowerWatts == nil {
					g.PowerWatts = f(filepath.Join(dir, "power1_average"), 1e-6)
				}
				if g.PowerWatts == nil {
					g.PowerWatts = f(filepath.Join(dir, "power1_input"), 1e-6)
				}
				if g.PowerLimitWatts == nil {
					g.PowerLimitWatts = f(filepath.Join(dir, "power1_cap"), 1e-6)
				}
			}
		}
		out = append(out, g)
	}
	return out
}

// --- other ---------------------------------------------------------------------

// OtherCollector lists the remaining cards (Intel integrated graphics and
// the like) by name only, with state no_metrics.
type OtherCollector struct{ cards []Card }

// Name implements GPUCollector.
func (*OtherCollector) Name() string { return "other" }

// Probe implements GPUCollector: every card left.
func (o *OtherCollector) Probe(cards []Card) ([]Card, bool) {
	o.cards = cards
	return nil, len(cards) > 0
}

// Run implements GPUCollector (nothing in the background).
func (*OtherCollector) Run(context.Context) {}

// GPUs implements GPUCollector.
func (o *OtherCollector) GPUs() []GPU {
	out := make([]GPU, 0, len(o.cards))
	for _, c := range o.cards {
		out = append(out, GPU{ID: c.Name, Vendor: vendorName(c.Vendor), Name: cardTitle(c), State: GPUNoMetrics})
	}
	return out
}
