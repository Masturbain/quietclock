package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/BurntSushi/toml"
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

// DefaultPowerProfiles maps the three desktop profiles onto the built-ins.
func DefaultPowerProfiles() PowerProfilesConfig {
	return PowerProfilesConfig{Enabled: true, PowerSaver: "quiet", Balanced: "balanced", Performance: "performance"}
}

var builtinOrder = []string{"silent", "quiet", "balanced", "performance", "battery"}

// DefaultConfig returns a sensible default configuration tuned for 12th gen+
// Intel hybrid laptops (and compatible with any Linux cpufreq system).
func DefaultConfig() *Config {
	return &Config{
		DefaultProfile:    "quiet",
		PollIntervalMS:    300,
		SocketPath:        DefaultSocketPath,
		SocketMode:        "0666",
		SocketGroup:       "",
		StatePath:         DefaultStatePath,
		RestoreOnExit:     true,
		AutoBatterySwitch: true,
		BatteryProfile:    "battery",
		ACProfile:         "quiet",
		Fan: FanConfig{
			Enabled:             true,
			Backend:             "auto",
			SyncPlatformProfile: true,
			MinSpinPct:          25.0,
			CriticalTempC:       88.0,
			EmergencyTempC:      92.0,
			NBFCConfig:          "",
			EC: ECConfig{
				Enabled: false,
				IOPath:  DefaultECIOPath,
			},
		},
		PowerProfiles: DefaultPowerProfiles(),
		Profiles: map[string]Profile{
			"silent": {
				Description:        "Whisper-quiet mode: disables turbo, caps P-cores & RAPL tightly to keep fans off.",
				TargetTempC:        54,
				HysteresisC:        3,
				MinFreqPct:         25,
				PCoreCruisePct:     38,
				PCoreBoostPct:      56,
				ECoreCruisePct:     55,
				ECoreBoostPct:      72,
				BoostLoadPct:       50,
				SingleCoreBoostPct: 85,
				BoostDelayMS:       2200,
				CooldownDelayMS:    2500,
				RampUpPctPerSec:    20,
				RampDownPctPerSec:  18,
				TurboMode:          TurboOff,
				EPP:                "power",
				BoostEPP:           "balance_power",
				PL1Watts:           10,
				PL2Watts:           14,
				PlatformProfile:    "low-power",
				FanMode:            FanModeCurve,
				FanMinPct:          0,
				FanMaxPct:          25,
				FanFixedPct:        20,
				FanCurve: []FanCurvePoint{
					{TempC: 45, SpeedPct: 0},
					{TempC: 60, SpeedPct: 0},
					{TempC: 68, SpeedPct: 25},
					{TempC: 76, SpeedPct: 30},
					{TempC: 84, SpeedPct: 60},
				},
				FanSmoothingSec:      8,
				FanHoldSec:           10,
				FanRampUpPctPerSec:   4,
				FanRampDownPctPerSec: 1.5,
			},
			"quiet": {
				Description:        "Smart dynamic quiet: absorbs micro-spikes silently, ramps smoothly on real sustained load.",
				TargetTempC:        64,
				HysteresisC:        3,
				MinFreqPct:         30,
				PCoreCruisePct:     50,
				PCoreBoostPct:      92,
				ECoreCruisePct:     65,
				ECoreBoostPct:      95,
				BoostLoadPct:       35,
				SingleCoreBoostPct: 75,
				BoostDelayMS:       1200,
				CooldownDelayMS:    3000,
				RampUpPctPerSec:    35,
				RampDownPctPerSec:  15,
				TurboMode:          TurboDynamic,
				EPP:                "balance_power",
				BoostEPP:           "balance_performance",
				PL1Watts:           18,
				PL2Watts:           26,
				PlatformProfile:    "quiet",
				FanMode:            FanModeCurve,
				FanMinPct:          0,
				FanMaxPct:          45,
				FanFixedPct:        30,
				FanCurve: []FanCurvePoint{
					{TempC: 55, SpeedPct: 0},
					{TempC: 62, SpeedPct: 25},
					{TempC: 70, SpeedPct: 30},
					{TempC: 76, SpeedPct: 45},
					{TempC: 85, SpeedPct: 75},
				},
				FanSmoothingSec:      8,
				FanHoldSec:           12,
				FanRampUpPctPerSec:   5,
				FanRampDownPctPerSec: 2,
			},
			"balanced": {
				Description:        "Responsive daily driver: faster boost with moderate thermal & PL2 ceiling.",
				TargetTempC:        80,
				HysteresisC:        3,
				MinFreqPct:         35,
				PCoreCruisePct:     65,
				PCoreBoostPct:      100,
				ECoreCruisePct:     80,
				ECoreBoostPct:      100,
				BoostLoadPct:       25,
				SingleCoreBoostPct: 65,
				BoostDelayMS:       500,
				CooldownDelayMS:    4000,
				RampUpPctPerSec:    55,
				RampDownPctPerSec:  15,
				TurboMode:          TurboOn,
				EPP:                "balance_power",
				BoostEPP:           "balance_performance",
				PL1Watts:           26,
				PL2Watts:           38,
				PlatformProfile:    "balanced",
				FanMode:            FanModeCurve,
				FanMinPct:          0,
				FanMaxPct:          85,
				FanFixedPct:        50,
				FanCurve: []FanCurvePoint{
					{TempC: 50, SpeedPct: 0},
					{TempC: 60, SpeedPct: 28},
					{TempC: 68, SpeedPct: 40},
					{TempC: 74, SpeedPct: 64},
					{TempC: 80, SpeedPct: 80},
					{TempC: 86, SpeedPct: 85},
				},
				FanSmoothingSec:      8,
				FanHoldSec:           15,
				FanRampUpPctPerSec:   6,
				FanRampDownPctPerSec: 2,
			},
			"performance": {
				Description:        "Unleashed performance: full clocks, turbo always enabled, high thermal headroom.",
				TargetTempC:        88,
				HysteresisC:        3,
				MinFreqPct:         45,
				PCoreCruisePct:     100,
				PCoreBoostPct:      100,
				ECoreCruisePct:     100,
				ECoreBoostPct:      100,
				BoostLoadPct:       10,
				SingleCoreBoostPct: 30,
				BoostDelayMS:       0,
				CooldownDelayMS:    5000,
				RampUpPctPerSec:    100,
				RampDownPctPerSec:  20,
				TurboMode:          TurboOn,
				EPP:                "balance_performance",
				BoostEPP:           "performance",
				PL1Watts:           45,
				PL2Watts:           64,
				PlatformProfile:    "performance",
				FanMode:            FanModeCurve,
				FanMinPct:          0,
				FanMaxPct:          100,
				FanFixedPct:        80,
				FanCurve: []FanCurvePoint{
					{TempC: 50, SpeedPct: 30},
					{TempC: 60, SpeedPct: 42},
					{TempC: 68, SpeedPct: 58},
					{TempC: 74, SpeedPct: 88},
					{TempC: 80, SpeedPct: 100},
				},
				FanSmoothingSec:      8,
				FanHoldSec:           20,
				FanRampUpPctPerSec:   10,
				FanRampDownPctPerSec: 3,
			},
			"battery": {
				Description:        "Max battery life: ultra-low wattage, cool & silent on the go.",
				TargetTempC:        52,
				HysteresisC:        3,
				MinFreqPct:         22,
				PCoreCruisePct:     32,
				PCoreBoostPct:      48,
				ECoreCruisePct:     50,
				ECoreBoostPct:      65,
				BoostLoadPct:       55,
				SingleCoreBoostPct: 88,
				BoostDelayMS:       2800,
				CooldownDelayMS:    2000,
				RampUpPctPerSec:    18,
				RampDownPctPerSec:  22,
				TurboMode:          TurboOff,
				EPP:                "power",
				BoostEPP:           "power",
				PL1Watts:           8,
				PL2Watts:           12,
				PlatformProfile:    "low-power",
				FanMode:            FanModeCurve,
				FanMinPct:          0,
				FanMaxPct:          25,
				FanFixedPct:        15,
				FanCurve: []FanCurvePoint{
					{TempC: 45, SpeedPct: 0},
					{TempC: 60, SpeedPct: 0},
					{TempC: 68, SpeedPct: 25},
					{TempC: 78, SpeedPct: 40},
				},
				FanSmoothingSec:      8,
				FanHoldSec:           10,
				FanRampUpPctPerSec:   4,
				FanRampDownPctPerSec: 2,
			},
		},
	}
}

// Load reads a TOML config file, merging onto DefaultConfig so omitted fields
// (and older v1.0.0 configs without [fan] settings) inherit safe defaults.
// If the file does not exist, DefaultConfig is returned.
func Load(path string) (*Config, error) {
	cfg := DefaultConfig()
	if path == "" {
		return cfg, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return nil, fmt.Errorf("reading config %s: %w", path, err)
	}

	// Preserve built-in profiles and [fan] defaults while allowing partial overrides or custom profiles.
	raw := DefaultConfig()
	raw.Profiles = make(map[string]Profile)
	md, err := toml.Decode(string(data), raw)
	if err != nil {
		return nil, fmt.Errorf("parsing config %s: %w", path, err)
	}

	// Merge top-level values onto defaults.
	cfg.DefaultProfile = raw.DefaultProfile
	cfg.PollIntervalMS = raw.PollIntervalMS
	cfg.SocketPath = raw.SocketPath
	cfg.SocketMode = raw.SocketMode
	cfg.SocketGroup = raw.SocketGroup
	cfg.StatePath = raw.StatePath
	cfg.RestoreOnExit = raw.RestoreOnExit
	cfg.AutoBatterySwitch = raw.AutoBatterySwitch
	cfg.BatteryProfile = raw.BatteryProfile
	cfg.ACProfile = raw.ACProfile
	cfg.Fan = raw.Fan
	cfg.PowerProfiles = raw.PowerProfiles

	def := DefaultConfig()
	for name, p := range raw.Profiles {
		fallback, ok := def.Profiles[name]
		if !ok {
			fallback = def.Profiles["quiet"]
		}
		if !md.IsDefined("profiles", name, "platform_profile") {
			p.PlatformProfile = fallback.PlatformProfile
		}
		if !md.IsDefined("profiles", name, "fan_mode") {
			p.FanMode = fallback.FanMode
		}
		if !md.IsDefined("profiles", name, "fan_min_pct") {
			p.FanMinPct = fallback.FanMinPct
		}
		if !md.IsDefined("profiles", name, "fan_max_pct") {
			p.FanMaxPct = fallback.FanMaxPct
		}
		if !md.IsDefined("profiles", name, "fan_fixed_pct") {
			p.FanFixedPct = fallback.FanFixedPct
		}
		if !md.IsDefined("profiles", name, "fan_smoothing_sec") {
			p.FanSmoothingSec = fallback.FanSmoothingSec
		}
		if !md.IsDefined("profiles", name, "fan_hold_sec") {
			p.FanHoldSec = fallback.FanHoldSec
		}
		if !md.IsDefined("profiles", name, "fan_ramp_up_pct_per_sec") {
			p.FanRampUpPctPerSec = fallback.FanRampUpPctPerSec
		}
		if !md.IsDefined("profiles", name, "fan_ramp_down_pct_per_sec") {
			p.FanRampDownPctPerSec = fallback.FanRampDownPctPerSec
		}
		upgradeLegacyCurve(name, &p, fallback)
		if !md.IsDefined("profiles", name, "fan_curve") {
			p.FanCurve = append([]FanCurvePoint(nil), fallback.FanCurve...)
		}
		cfg.Profiles[name] = p
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Save writes the configuration to disk atomically.
func (c *Config) Save(path string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.WriteString("# quietclock configuration file\n")
	buf.WriteString("# Managed by quietclock daemon/TUI. Custom profiles are preserved.\n\n")
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(c); err != nil {
		return fmt.Errorf("encoding config: %w", err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating config dir %s: %w", dir, err)
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return fmt.Errorf("writing temp config: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("renaming temp config: %w", err)
	}
	return nil
}

// Validate normalizes and checks configuration invariants.
func (c *Config) Validate() error {
	if c.PollIntervalMS < 100 {
		c.PollIntervalMS = 100
	}
	if c.PollIntervalMS > 5000 {
		c.PollIntervalMS = 5000
	}
	if c.SocketPath == "" {
		c.SocketPath = DefaultSocketPath
	}
	if c.SocketMode == "" {
		c.SocketMode = "0666"
	}
	if _, err := c.ParsedSocketMode(); err != nil {
		return fmt.Errorf("invalid socket_mode %q: %w", c.SocketMode, err)
	}
	if err := validateFanConfig(&c.Fan); err != nil {
		return err
	}
	if len(c.Profiles) == 0 {
		return errors.New("at least one profile must be configured")
	}
	if _, ok := c.Profiles[c.DefaultProfile]; !ok {
		return fmt.Errorf("default_profile %q not found in profiles", c.DefaultProfile)
	}
	if c.BatteryProfile != "" {
		if _, ok := c.Profiles[c.BatteryProfile]; !ok {
			return fmt.Errorf("battery_profile %q not found in profiles", c.BatteryProfile)
		}
	}
	if c.ACProfile != "" {
		if _, ok := c.Profiles[c.ACProfile]; !ok {
			return fmt.Errorf("ac_profile %q not found in profiles", c.ACProfile)
		}
	}

	pp := &c.PowerProfiles
	for _, m := range []struct {
		key string
		val *string
		def string
	}{{"power_saver", &pp.PowerSaver, "quiet"}, {"balanced", &pp.Balanced, "balanced"}, {"performance", &pp.Performance, "performance"}} {
		if *m.val == "" {
			*m.val = m.def
		}
		if _, ok := c.Profiles[*m.val]; !ok {
			return fmt.Errorf("power_profiles.%s %q not found in profiles", m.key, *m.val)
		}
	}

	for name, p := range c.Profiles {
		if err := validateProfile(name, &p); err != nil {
			return err
		}
		c.Profiles[name] = p
	}
	return nil
}

func validateFanConfig(f *FanConfig) error {
	if f.Backend == "" {
		f.Backend = "auto"
	}
	switch f.Backend {
	case "auto", "tuxedo_io", "clevo_acpi", "clevo_ec", "hwmon", "thinkpad", "acpi", "ec", "platform", "none":
	default:
		return fmt.Errorf("invalid fan.backend %q (expected auto, tuxedo_io, clevo_acpi, clevo_ec, hwmon, thinkpad, acpi, ec, platform, or none)", f.Backend)
	}
	if f.MinSpinPct <= 0 {
		f.MinSpinPct = 25
	}
	f.MinSpinPct = clampPct(f.MinSpinPct, 1, 60)
	if f.CriticalTempC <= 0 {
		f.CriticalTempC = 88.0
	}
	f.CriticalTempC = clampPct(f.CriticalTempC, 75, 96)
	if f.EmergencyTempC <= 0 {
		f.EmergencyTempC = 92.0
	}
	f.EmergencyTempC = clampPct(f.EmergencyTempC, f.CriticalTempC+2, 98)
	if f.EC.IOPath == "" {
		f.EC.IOPath = DefaultECIOPath
	}
	for i, fan := range f.EC.Fans {
		if fan.WriteRegister < 0 || fan.WriteRegister > 255 {
			return fmt.Errorf("fan.ec.fans[%d]: write_register %d out of range [0, 255]", i, fan.WriteRegister)
		}
		if fan.ReadRegister < 0 || fan.ReadRegister > 255 {
			return fmt.Errorf("fan.ec.fans[%d]: read_register %d out of range [0, 255]", i, fan.ReadRegister)
		}
		if (fan.WriteWords || f.EC.ReadWriteWords) && fan.WriteRegister > 254 {
			return fmt.Errorf("fan.ec.fans[%d]: 16-bit write_register %d must be <= 254", i, fan.WriteRegister)
		}
		if (fan.ReadWords || f.EC.ReadWriteWords) && fan.ReadRegister > 254 {
			return fmt.Errorf("fan.ec.fans[%d]: 16-bit read_register %d must be <= 254", i, fan.ReadRegister)
		}
	}
	for i, rw := range f.EC.InitWrites {
		if rw.Register < 0 || rw.Register > 255 {
			return fmt.Errorf("fan.ec.init_writes[%d]: register %d out of range [0, 255]", i, rw.Register)
		}
	}
	return nil
}

func validateProfile(name string, p *Profile) error {
	if p.TargetTempC < 40 || p.TargetTempC > 100 {
		return fmt.Errorf("profile %q: target_temp_c %.1f out of safe range [40, 100]", name, p.TargetTempC)
	}
	if p.HysteresisC <= 0 {
		p.HysteresisC = 3
	}
	if p.MinFreqPct < 15 {
		p.MinFreqPct = 15
	}
	if p.MinFreqPct > 100 {
		p.MinFreqPct = 100
	}
	p.PCoreCruisePct = clampPct(p.PCoreCruisePct, p.MinFreqPct, 100)
	p.PCoreBoostPct = clampPct(p.PCoreBoostPct, p.PCoreCruisePct, 100)
	p.ECoreCruisePct = clampPct(p.ECoreCruisePct, p.MinFreqPct, 100)
	p.ECoreBoostPct = clampPct(p.ECoreBoostPct, p.ECoreCruisePct, 100)

	if p.BoostLoadPct <= 0 {
		p.BoostLoadPct = 35
	}
	if p.SingleCoreBoostPct <= 0 {
		p.SingleCoreBoostPct = 75
	}
	if p.RampUpPctPerSec <= 0 {
		p.RampUpPctPerSec = 30
	}
	if p.RampDownPctPerSec <= 0 {
		p.RampDownPctPerSec = 15
	}
	switch p.TurboMode {
	case "", TurboOff, TurboDynamic, TurboOn:
		if p.TurboMode == "" {
			p.TurboMode = TurboDynamic
		}
	default:
		return fmt.Errorf("profile %q: invalid turbo_mode %q (expected off, dynamic, or on)", name, p.TurboMode)
	}
	if p.PL1Watts < 0 || p.PL2Watts < 0 {
		return fmt.Errorf("profile %q: RAPL power limits cannot be negative", name)
	}

	switch p.FanMode {
	case "", FanModeCurve, FanModeAuto, FanModeFixed:
		if p.FanMode == "" {
			p.FanMode = FanModeCurve
		}
	default:
		return fmt.Errorf("profile %q: invalid fan_mode %q (expected curve, auto, or fixed)", name, p.FanMode)
	}
	p.FanMinPct = clampPct(p.FanMinPct, 0, 100)
	p.FanMaxPct = clampPct(p.FanMaxPct, p.FanMinPct, 100)
	p.FanFixedPct = clampPct(p.FanFixedPct, 0, 100)
	p.FanSmoothingSec = clampPct(p.FanSmoothingSec, 0.5, 60)
	p.FanHoldSec = clampPct(p.FanHoldSec, 0, 180)
	if p.FanRampUpPctPerSec <= 0 {
		p.FanRampUpPctPerSec = 6
	}
	if p.FanRampDownPctPerSec <= 0 {
		p.FanRampDownPctPerSec = 2
	}
	if len(p.FanCurve) > 0 {
		for i := range p.FanCurve {
			p.FanCurve[i].TempC = clampPct(p.FanCurve[i].TempC, 20, 105)
			p.FanCurve[i].SpeedPct = clampPct(p.FanCurve[i].SpeedPct, 0, 100)
		}
		sort.SliceStable(p.FanCurve, func(i, j int) bool {
			return p.FanCurve[i].TempC < p.FanCurve[j].TempC
		})
	}
	return nil
}

func clampPct(val, lo, hi float64) float64 {
	if val < lo {
		return lo
	}
	if val > hi {
		return hi
	}
	return val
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
