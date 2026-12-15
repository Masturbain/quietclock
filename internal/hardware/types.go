package hardware

import (
	"time"
)

// CoreType distinguishes Intel 12th gen+ hybrid P-cores and E-cores from uniform cores.
type CoreType string

// CoreInfo holds static capabilities and live readings for a single logical CPU.
type CoreInfo struct {
	ID         int      `json:"id"`
	Type       CoreType `json:"type"`
	MinFreqKHz int64    `json:"min_freq_khz"`
	MaxFreqKHz int64    `json:"max_freq_khz"`
	CurFreqKHz int64    `json:"cur_freq_khz"`
	CapFreqKHz int64    `json:"cap_freq_khz"`
	LoadPct    float64  `json:"load_pct"`
	EPP        string   `json:"epp"`
	Governor   string   `json:"governor"`
}

// FanReading represents a detected cooling fan sensor and its control state.
type FanReading struct {
	Name         string  `json:"name"`
	Source       string  `json:"source"`
	RPM          int     `json:"rpm"`
	SpeedPct     float64 `json:"speed_pct"`
	Controllable bool    `json:"controllable"`
	ManualMode   bool    `json:"manual_mode"`
}

// FanControlInfo describes discovered fan control capabilities on the host.
type FanControlInfo struct {
	Backend                string   `json:"backend"`
	DirectControl          bool     `json:"direct_control"`
	FanCount               int      `json:"fan_count"`
	PlatformProfileAvail   bool     `json:"platform_profile_avail"`
	PlatformProfile        string   `json:"platform_profile,omitempty"`
	PlatformProfileChoices []string `json:"platform_profile_choices,omitempty"`
	Hint                   string   `json:"hint,omitempty"`
}

// PowerInfo represents AC adapter and battery state.
type PowerInfo struct {
	OnAC          bool   `json:"on_ac"`
	HasBattery    bool   `json:"has_battery"`
	BatteryPct    int    `json:"battery_pct"`
	BatteryStatus string `json:"battery_status"`
}

// RAPLInfo represents Intel RAPL package power telemetry and limits.
type RAPLInfo struct {
	Available  bool    `json:"available"`
	Writable   bool    `json:"writable"`
	PowerWatts float64 `json:"power_watts"`
	PL1Watts   float64 `json:"pl1_watts"`
	PL2Watts   float64 `json:"pl2_watts"`
	MaxPL1W    float64 `json:"max_pl1_watts"`
	MaxPL2W    float64 `json:"max_pl2_watts"`
}

// Telemetry is a single point-in-time hardware reading.
type Telemetry struct {
	Timestamp    time.Time      `json:"timestamp"`
	CPUModel     string         `json:"cpu_model"`
	IsHybrid     bool           `json:"is_hybrid"`
	PackageTempC float64        `json:"package_temp_c"`
	GPUTempC     float64        `json:"gpu_temp_c,omitempty"`
	TempSource   string         `json:"temp_source"`
	TotalLoadPct float64        `json:"total_load_pct"`
	MaxCoreLoad  float64        `json:"max_core_load"`
	TurboEnabled bool           `json:"turbo_enabled"`
	TurboControl bool           `json:"turbo_control"`
	Cores        []CoreInfo     `json:"cores"`
	Fans         []FanReading   `json:"fans"`
	FanControl   FanControlInfo `json:"fan_control"`
	Power        PowerInfo      `json:"power"`
	RAPL         RAPLInfo       `json:"rapl"`
}

// Snapshot stores original hardware settings so they can be restored on exit or pause.
type Snapshot struct {
	CoreMaxFreqKHz map[int]int64
	Uncapped       []int // cores that had no frequency limit of their own
	CoreEPP        map[int]string
	HasTurbo       bool
	TurboEnabled   bool
	HasPL1         bool
	PL1UW          int64
	HasPL2         bool
	PL2UW          int64
	Fan            FanSnapshot
}

// Backend abstracts Linux sysfs/procfs hardware interactions so the controller
// can run against real hardware, temp test fixtures, or a live simulator.
type Backend interface {
	ReadTelemetry() (Telemetry, error)
	Snapshot() (Snapshot, error)
	Restore(Snapshot) error
	SetCoreMaxFreq(coreID int, freqKHz int64) error
	SetCoreEPP(coreID int, epp string) error
	SetTurbo(enabled bool) error
	SetRAPLLimits(pl1Watts, pl2Watts float64) error
	SetFanSpeed(pct float64) error
	SetFanAuto() error
	SetPlatformProfile(preferred string) (string, error)
}
