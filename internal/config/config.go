package config

import (
	"os"
	"sort"
	"strconv"
)

const (
	DefaultConfigPath = "/etc/quietclock/config.toml"
	DefaultSocketPath = "/run/quietclock/quietclock.sock"
	DefaultStatePath  = "/var/lib/quietclock/state.json"
	DefaultECIOPath   = "/sys/kernel/debug/ec/ec0/io"
)

// TurboMode controls Intel/AMD turbo boost behavior within a profile.
type TurboMode string

const (
	TurboOff     TurboMode = "off"
	TurboDynamic TurboMode = "dynamic"
	TurboOn      TurboMode = "on"
)

// FanMode controls how quietclock drives the laptop cooling fan in a profile.
type FanMode string

const (
	FanModeCurve FanMode = "curve"
	FanModeAuto  FanMode = "auto"
	FanModeFixed FanMode = "fixed"
)

// FanCurvePoint maps CPU package temperature (C) to target fan duty (%).
type FanCurvePoint struct {
	TempC    float64 `toml:"temp_c" json:"temp_c"`
	SpeedPct float64 `toml:"speed_pct" json:"speed_pct"`
}

// ECRegisterWrite describes an EC initialization or write-time register operation.
type ECRegisterWrite struct {
	Mode          string `toml:"mode" json:"mode"`         // "set", "and", "or"
	Occasion      string `toml:"occasion" json:"occasion"` // "init", "write"
	Register      int    `toml:"register" json:"register"`
	Value         int    `toml:"value" json:"value"`
	ResetRequired bool   `toml:"reset_required" json:"reset_required"`
	ResetValue    int    `toml:"reset_value" json:"reset_value"`
	ResetMode     string `toml:"reset_mode" json:"reset_mode"`
}

// ECFanOverride maps an exact percentage to a raw EC register value.
type ECFanOverride struct {
	SpeedPct  float64 `toml:"speed_pct" json:"speed_pct"`
	Value     int     `toml:"value" json:"value"`
	Operation string  `toml:"operation" json:"operation"` // "read", "write", "read_write"
}

// ECFanEntry configures direct EC register control for a single fan (NBFC-compatible).
type ECFanEntry struct {
	Name                  string          `toml:"name" json:"name"`
	ReadRegister          int             `toml:"read_register" json:"read_register"`
	WriteRegister         int             `toml:"write_register" json:"write_register"`
	ReadWords             bool            `toml:"read_words" json:"read_words"`
	WriteWords            bool            `toml:"write_words" json:"write_words"`
	MinSpeedValue         int             `toml:"min_speed_value" json:"min_speed_value"`
	MaxSpeedValue         int             `toml:"max_speed_value" json:"max_speed_value"`
	IndependentReadMinMax bool            `toml:"independent_read_min_max" json:"independent_read_min_max"`
	MinSpeedValueRead     int             `toml:"min_speed_value_read" json:"min_speed_value_read"`
	MaxSpeedValueRead     int             `toml:"max_speed_value_read" json:"max_speed_value_read"`
	ResetRequired         bool            `toml:"reset_required" json:"reset_required"`
	FanSpeedResetValue    int             `toml:"fan_speed_reset_value" json:"fan_speed_reset_value"`
	Overrides             []ECFanOverride `toml:"overrides" json:"overrides"`
}

// ECConfig holds opt-in embedded controller (ec_sys / acpi_ec) fan settings.
type ECConfig struct {
	Enabled        bool              `toml:"enabled" json:"enabled"`
	IOPath         string            `toml:"io_path" json:"io_path"`
	ReadWriteWords bool              `toml:"read_write_words" json:"read_write_words"`
	Fans           []ECFanEntry      `toml:"fans" json:"fans"`
	InitWrites     []ECRegisterWrite `toml:"init_writes" json:"init_writes"`
}

// FanConfig configures multi-backend fan sensing, fan curve dynamics, and safety limits.
type FanConfig struct {
	Enabled             bool     `toml:"enabled" json:"enabled"`
	Backend             string   `toml:"backend" json:"backend"` // auto, hwmon, thinkpad, acpi, ec, platform, none
	SyncPlatformProfile bool     `toml:"sync_platform_profile" json:"sync_platform_profile"`
	MinSpinPct          float64  `toml:"min_spin_pct" json:"min_spin_pct"` // lowest duty that keeps the fan turning
	CriticalTempC       float64  `toml:"critical_temp_c" json:"critical_temp_c"`
	EmergencyTempC      float64  `toml:"emergency_temp_c" json:"emergency_temp_c"`
	NBFCConfig          string   `toml:"nbfc_config" json:"nbfc_config"`
	EC                  ECConfig `toml:"ec" json:"ec"`
}

// Profile defines dynamic frequency, thermal, EPP, RAPL, and fan limits.
type Profile struct {
	Description        string          `toml:"description" json:"description"`
	TargetTempC        float64         `toml:"target_temp_c" json:"target_temp_c"`
	HysteresisC        float64         `toml:"hysteresis_c" json:"hysteresis_c"`
	MinFreqPct         float64         `toml:"min_freq_pct" json:"min_freq_pct"`
	PCoreCruisePct     float64         `toml:"p_core_cruise_pct" json:"p_core_cruise_pct"`
	PCoreBoostPct      float64         `toml:"p_core_boost_pct" json:"p_core_boost_pct"`
	ECoreCruisePct     float64         `toml:"e_core_cruise_pct" json:"e_core_cruise_pct"`
	ECoreBoostPct      float64         `toml:"e_core_boost_pct" json:"e_core_boost_pct"`
	BoostLoadPct       float64         `toml:"boost_load_pct" json:"boost_load_pct"`
	SingleCoreBoostPct float64         `toml:"single_core_boost_pct" json:"single_core_boost_pct"`
	BoostDelayMS       int             `toml:"boost_delay_ms" json:"boost_delay_ms"`
	CooldownDelayMS    int             `toml:"cooldown_delay_ms" json:"cooldown_delay_ms"`
	RampUpPctPerSec    float64         `toml:"ramp_up_pct_per_sec" json:"ramp_up_pct_per_sec"`
	RampDownPctPerSec  float64         `toml:"ramp_down_pct_per_sec" json:"ramp_down_pct_per_sec"`
	TurboMode          TurboMode       `toml:"turbo_mode" json:"turbo_mode"`
	EPP                string          `toml:"epp" json:"epp"`
	BoostEPP           string          `toml:"boost_epp" json:"boost_epp"`
	PL1Watts           float64         `toml:"pl1_watts" json:"pl1_watts"`
	PL2Watts           float64         `toml:"pl2_watts" json:"pl2_watts"`
	PlatformProfile    string          `toml:"platform_profile" json:"platform_profile"`
	FanMode            FanMode         `toml:"fan_mode" json:"fan_mode"`
	FanMinPct          float64         `toml:"fan_min_pct" json:"fan_min_pct"`
	FanMaxPct          float64         `toml:"fan_max_pct" json:"fan_max_pct"`
	FanFixedPct        float64         `toml:"fan_fixed_pct" json:"fan_fixed_pct"`
	FanCurve           []FanCurvePoint `toml:"fan_curve" json:"fan_curve"`

	// Fan response: how calmly the fan follows the curve.
	FanSmoothingSec      float64 `toml:"fan_smoothing_sec" json:"fan_smoothing_sec"`
	FanHoldSec           float64 `toml:"fan_hold_sec" json:"fan_hold_sec"`
	FanRampUpPctPerSec   float64 `toml:"fan_ramp_up_pct_per_sec" json:"fan_ramp_up_pct_per_sec"`
	FanRampDownPctPerSec float64 `toml:"fan_ramp_down_pct_per_sec" json:"fan_ramp_down_pct_per_sec"`
}

// Config is the top-level daemon and profile configuration.
type Config struct {
	DefaultProfile    string              `toml:"default_profile" json:"default_profile"`
	PollIntervalMS    int                 `toml:"poll_interval_ms" json:"poll_interval_ms"`
	SocketPath        string              `toml:"socket_path" json:"socket_path"`
	SocketMode        string              `toml:"socket_mode" json:"socket_mode"`
	SocketGroup       string              `toml:"socket_group" json:"socket_group"`
	StatePath         string              `toml:"state_path" json:"state_path"`
	RestoreOnExit     bool                `toml:"restore_on_exit" json:"restore_on_exit"`
	AutoBatterySwitch bool                `toml:"auto_battery_switch" json:"auto_battery_switch"`
	BatteryProfile    string              `toml:"battery_profile" json:"battery_profile"`
	ACProfile         string              `toml:"ac_profile" json:"ac_profile"`
	Fan               FanConfig           `toml:"fan" json:"fan"`
	PowerProfiles     PowerProfilesConfig `toml:"power_profiles" json:"power_profiles"`
	Profiles          map[string]Profile  `toml:"profiles" json:"profiles"`
}

// PowerProfilesConfig controls the power-profiles-daemon compatible D-Bus
// service that lets desktop environments and apps drive quietclock profiles.
// Desktops only know three profiles, so each one maps to a quietclock profile.
type PowerProfilesConfig struct {
	Enabled     bool   `toml:"enabled" json:"enabled"`
	PowerSaver  string `toml:"power_saver" json:"power_saver"`
	Balanced    string `toml:"balanced" json:"balanced"`
	Performance string `toml:"performance" json:"performance"`
}

// ParsedSocketMode parses SocketMode as an octal file mode.
func (c *Config) ParsedSocketMode() (os.FileMode, error) {
	v, err := strconv.ParseUint(c.SocketMode, 8, 32)
	if err != nil {
		return 0, err
	}
	return os.FileMode(v), nil
}

// ProfileNames returns profiles in canonical display order: built-in profiles
// first, then any user-defined custom profiles sorted alphabetically.
func (c *Config) ProfileNames() []string {
	seen := make(map[string]bool, len(c.Profiles))
	out := make([]string, 0, len(c.Profiles))
	for _, name := range builtinOrder {
		if _, ok := c.Profiles[name]; ok {
			out = append(out, name)
			seen[name] = true
		}
	}
	var custom []string
	for name := range c.Profiles {
		if !seen[name] {
			custom = append(custom, name)
		}
	}
	sort.Strings(custom)
	return append(out, custom...)
}
