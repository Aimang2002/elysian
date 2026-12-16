package host

import "time"

// Reading is one sample of the machine (GPUs apart). Rate fields are nil
// on the first sample and whenever a counter cannot be compared.
type Reading struct {
	Time         time.Time     `json:"time"`
	CPU          CPU           `json:"cpu"`
	Memory       Memory        `json:"memory"`
	Disks        []Disk        `json:"disks"`
	DiskIO       []DiskIO      `json:"disk_io"`
	Network      []NetIf       `json:"network"`
	Temperatures []Temperature `json:"temperatures"`
	Power        Power         `json:"power"`
}

// CPU is the processor usage since the previous sample and the load.
type CPU struct {
	Cores         int       `json:"cores"`
	TotalPercent  *float64  `json:"total_percent,omitempty"`
	UserPercent   *float64  `json:"user_percent,omitempty"`
	SystemPercent *float64  `json:"system_percent,omitempty"`
	IOWaitPercent *float64  `json:"iowait_percent,omitempty"`
	StealPercent  *float64  `json:"steal_percent,omitempty"`
	PerCore       []float64 `json:"per_core_percent,omitempty"`
	Load          *Load     `json:"load,omitempty"`
}

// Load is /proc/loadavg.
type Load struct {
	One     float64 `json:"one"`
	Five    float64 `json:"five"`
	Fifteen float64 `json:"fifteen"`
}

// Memory is /proc/meminfo (bytes) and the memory pressure.
type Memory struct {
	TotalBytes     uint64 `json:"total_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
	// UsedBytes is total minus available.
	UsedBytes uint64 `json:"used_bytes"`
	// CachedBytes is the page cache and buffers (much of it is available).
	CachedBytes    uint64 `json:"cached_bytes"`
	SwapTotalBytes uint64 `json:"swap_total_bytes"`
	SwapUsedBytes  uint64 `json:"swap_used_bytes"`
	// PressureSomeAvg60 is "some avg60" of /proc/pressure/memory; nil
	// without pressure stall information.
	PressureSomeAvg60 *float64 `json:"pressure_some_avg60,omitempty"`
}

// Disk is one real file system.
type Disk struct {
	Mount      string  `json:"mount"`
	Device     string  `json:"device"`
	FSType     string  `json:"fstype"`
	TotalBytes uint64  `json:"total_bytes"`
	UsedBytes  uint64  `json:"used_bytes"`
	Percent    float64 `json:"percent"`
}

// DiskIO is one physical disk's throughput.
type DiskIO struct {
	Device              string   `json:"device"`
	ReadBytesPerSecond  *float64 `json:"read_bytes_per_second,omitempty"`
	WriteBytesPerSecond *float64 `json:"write_bytes_per_second,omitempty"`
	BusyPercent         *float64 `json:"busy_percent,omitempty"`
}

// NetIf is one network interface's throughput.
type NetIf struct {
	Interface        string   `json:"interface"`
	RxBytesPerSecond *float64 `json:"rx_bytes_per_second,omitempty"`
	TxBytesPerSecond *float64 `json:"tx_bytes_per_second,omitempty"`
}

// Temperature is one hwmon device's highest reading (SPEC-0024). ID is
// unique and labels its curve (temp{<id>}); Sensor is the hwmon name.
// Warning and critical are the hardware's own max and crit, when given.
type Temperature struct {
	ID              string   `json:"id"`
	Sensor          string   `json:"sensor"`
	Device          string   `json:"device,omitempty"`
	Model           string   `json:"model,omitempty"`
	Celsius         float64  `json:"celsius"`
	WarningCelsius  *float64 `json:"warning_celsius,omitempty"`
	CriticalCelsius *float64 `json:"critical_celsius,omitempty"`
}

// Power is the power supplies: AC is nil when the machine reports no
// mains supply (desktops and servers often do not).
type Power struct {
	ACOnline  *bool     `json:"ac_online,omitempty"`
	Batteries []Battery `json:"batteries"`
}

// OnBattery reports whether the machine runs on battery: it has a battery
// and its mains supply is off (or, without a mains supply entry, a battery
// is discharging).
func (p Power) OnBattery() bool {
	if len(p.Batteries) == 0 {
		return false
	}
	if p.ACOnline != nil {
		return !*p.ACOnline
	}
	for _, b := range p.Batteries {
		if b.Status == "discharging" {
			return true
		}
	}
	return false
}

// Battery is one system battery.
type Battery struct {
	Name            string `json:"name"`
	CapacityPercent *int   `json:"capacity_percent,omitempty"`
	// Status is charging, discharging, full, not_charging or unknown.
	Status string `json:"status"`
	// SecondsRemaining: until empty while discharging, until full while
	// charging; nil when it cannot be computed.
	SecondsRemaining *int64 `json:"seconds_remaining,omitempty"`
}

// GPU states (SPEC-0008 3.2).
const (
	GPUOK          = "ok"
	GPUNoMetrics   = "no_metrics"
	GPUDriverError = "driver_error"
	GPUStale       = "stale"
)

// GPU is one graphics card. Metrics are nil when unknown or unsupported
// ("[N/A]" from nvidia-smi) and always nil unless State is ok.
type GPU struct {
	// ID is stable for the card: nvidia<index>, or the DRM card name.
	ID     string `json:"id"`
	Vendor string `json:"vendor"`
	Name   string `json:"name"`
	State  string `json:"state"`
	// Message is the first line of the error (driver_error, stale).
	Message            string   `json:"message,omitempty"`
	UtilizationPercent *float64 `json:"utilization_percent,omitempty"`
	MemoryUsedBytes    *float64 `json:"memory_used_bytes,omitempty"`
	MemoryTotalBytes   *float64 `json:"memory_total_bytes,omitempty"`
	TemperatureCelsius *float64 `json:"temperature_celsius,omitempty"`
	PowerWatts         *float64 `json:"power_watts,omitempty"`
	PowerLimitWatts    *float64 `json:"power_limit_watts,omitempty"`
	FanPercent         *float64 `json:"fan_percent,omitempty"`
	// Processes are the processes holding memory on the card (NVIDIA,
	// refreshed every 30 s), attributed to managed units.
	Processes []GPUProcess `json:"processes,omitempty"`
	uuid      string
}

// GPUProcess is one process using GPU memory; Unit is the managed unit it
// belongs to, empty for "other".
type GPUProcess struct {
	PID         int     `json:"pid"`
	MemoryBytes float64 `json:"memory_bytes"`
	Unit        string  `json:"unit,omitempty"`
}

// Capabilities says what this machine can report.
type Capabilities struct {
	GPU            bool `json:"gpu"`
	Battery        bool `json:"battery"`
	AC             bool `json:"ac"`
	Temperatures   bool `json:"temperatures"`
	MemoryPressure bool `json:"memory_pressure"`
	Swap           bool `json:"swap"`
}

// SamplerHealth is how the sampler itself is doing.
type SamplerHealth struct {
	// State is starting (no sample yet), ok, or degraded (some sources
	// failed on the last sample; see Errors).
	State        string    `json:"state"`
	LastSampleAt time.Time `json:"last_sample_at,omitzero"`
	// LastDurationMS is how long the last sample took.
	LastDurationMS float64 `json:"last_duration_ms"`
	Samples        uint64  `json:"samples"`
	// Errors name the sources that failed on the last sample.
	Errors []SourceError `json:"errors"`
	// NvidiaSMI is the long-running nvidia-smi reader (nil when no NVIDIA
	// card is handled).
	NvidiaSMI *ReaderHealth `json:"nvidia_smi,omitempty"`
}

// SourceError is one failed source ("cpu", "disk_io", ...).
type SourceError struct {
	Source  string `json:"source"`
	Message string `json:"message"`
}

// ReaderHealth is the state of the nvidia-smi reader.
type ReaderHealth struct {
	Path         string    `json:"path"`
	Running      bool      `json:"running"`
	Restarts     int       `json:"restarts"`
	LastOutputAt time.Time `json:"last_output_at,omitzero"`
	NextStartAt  time.Time `json:"next_start_at,omitzero"`
}

// Snapshot is GET /host.
type Snapshot struct {
	// Supported is false on systems other than Linux: nothing else is set.
	Supported bool `json:"supported"`
	// Interval is the sampling interval ("5s").
	Interval     string        `json:"interval"`
	Time         time.Time     `json:"time,omitzero"`
	Capabilities Capabilities  `json:"capabilities"`
	CPU          *CPU          `json:"cpu,omitempty"`
	Memory       *Memory       `json:"memory,omitempty"`
	Disks        []Disk        `json:"disks"`
	DiskIO       []DiskIO      `json:"disk_io"`
	Network      []NetIf       `json:"network"`
	Temperatures []Temperature `json:"temperatures"`
	Power        Power         `json:"power"`
	// GPUDetected is false when no card was found; GPUs is then empty.
	GPUDetected bool          `json:"gpu_detected"`
	GPUs        []GPU         `json:"gpus"`
	Sampler     SamplerHealth `json:"sampler"`
	// Live is the live sampler (SPEC-0009).
	Live LiveStatus `json:"live"`
}
