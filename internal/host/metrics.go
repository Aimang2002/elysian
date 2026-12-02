// Package host samples the machine the panel runs on (SPEC-0008): CPU,
// memory and pressure, disk capacity and throughput, network, temperatures,
// power supplies and GPUs. It reads /proc and /sys under configurable roots
// (fixtures in tests and on development instances) plus, for NVIDIA cards,
// one long-running nvidia-smi. Samples are kept in memory for an hour and as
// one-minute aggregates in SQLite for seven days.
//
// Every value is a series identified by a key: a metric name, optionally
// followed by a label in braces ("cpu.total", "net.rx{enp2s0f1}",
// "disk.used{/mnt/data}"). The same keys appear in GET /host/series and in
// the host.sample event.
package host

import (
	"slices"
	"strings"
)

// Kind tells how a metric is measured.
type Kind string

// Metric kinds: a gauge is read as it is; a rate is computed from two
// samples (absent on the first one, and dropped when a counter goes back).
const (
	Gauge Kind = "gauge"
	Rate  Kind = "rate"
)

// Units of the series.
const (
	UnitPercent        = "percent"
	UnitBytes          = "bytes"
	UnitBytesPerSecond = "bytes_per_second"
	UnitCelsius        = "celsius"
	UnitWatts          = "watts"
	UnitLoad           = "load"
	UnitBool           = "bool"
)

// Metric describes one metric name.
type Metric struct {
	Name     string
	Category string
	Unit     string
	Kind     Kind
}

// Categories select metrics in GET /host/series?metrics=.
var Categories = []string{"cpu", "cpu_cores", "load", "mem", "swap", "disk", "diskio", "net", "temp", "power", "gpu"}

// Metrics is every metric in display order.
var Metrics = []Metric{
	{"cpu.total", "cpu", UnitPercent, Rate},
	{"cpu.user", "cpu", UnitPercent, Rate},
	{"cpu.system", "cpu", UnitPercent, Rate},
	{"cpu.iowait", "cpu", UnitPercent, Rate},
	{"cpu.steal", "cpu", UnitPercent, Rate},
	{"cpu.core", "cpu_cores", UnitPercent, Rate},
	{"load.1", "load", UnitLoad, Gauge},
	{"load.5", "load", UnitLoad, Gauge},
	{"load.15", "load", UnitLoad, Gauge},
	{"mem.total", "mem", UnitBytes, Gauge},
	{"mem.used", "mem", UnitBytes, Gauge},
	{"mem.cached", "mem", UnitBytes, Gauge},
	{"mem.available", "mem", UnitBytes, Gauge},
	{"mem.pressure", "mem", UnitPercent, Gauge},
	{"swap.total", "swap", UnitBytes, Gauge},
	{"swap.used", "swap", UnitBytes, Gauge},
	{"disk.used", "disk", UnitBytes, Gauge},
	{"disk.total", "disk", UnitBytes, Gauge},
	{"diskio.read", "diskio", UnitBytesPerSecond, Rate},
	{"diskio.write", "diskio", UnitBytesPerSecond, Rate},
	{"diskio.busy", "diskio", UnitPercent, Rate},
	{"net.rx", "net", UnitBytesPerSecond, Rate},
	{"net.tx", "net", UnitBytesPerSecond, Rate},
	{"temp", "temp", UnitCelsius, Gauge},
	{"power.ac", "power", UnitBool, Gauge},
	{"battery.capacity", "power", UnitPercent, Gauge},
	{"gpu.util", "gpu", UnitPercent, Gauge},
	{"gpu.mem_used", "gpu", UnitBytes, Gauge},
	{"gpu.mem_total", "gpu", UnitBytes, Gauge},
	{"gpu.temp", "gpu", UnitCelsius, Gauge},
	{"gpu.power", "gpu", UnitWatts, Gauge},
}

var metricByName = func() map[string]Metric {
	m := make(map[string]Metric, len(Metrics))
	for _, x := range Metrics {
		m[x.Name] = x
	}
	return m
}()

// Key builds a series key from a metric name and an optional label.
func Key(name, label string) string {
	if label == "" {
		return name
	}
	return name + "{" + label + "}"
}

// SplitKey returns a key's metric name and label.
func SplitKey(key string) (name, label string) {
	i := strings.IndexByte(key, '{')
	if i < 0 || !strings.HasSuffix(key, "}") {
		return key, ""
	}
	return key[:i], key[i+1 : len(key)-1]
}

// MetricOf returns the metric of a series key.
func MetricOf(key string) (Metric, bool) {
	name, _ := SplitKey(key)
	m, ok := metricByName[name]
	return m, ok
}

// ValidCategory reports whether c is a category name.
func ValidCategory(c string) bool { return slices.Contains(Categories, c) }
