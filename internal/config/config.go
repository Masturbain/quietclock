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
)

// TurboMode controls Intel/AMD turbo boost behavior within a profile.
type TurboMode string

const (
	TurboOff     TurboMode = "off"
	TurboDynamic TurboMode = "dynamic"
	TurboOn      TurboMode = "on"
)

// Profile defines dynamic frequency, thermal, EPP, and RAPL limits.
type Profile struct {
	Description        string    `toml:"description" json:"description"`
	TargetTempC        float64   `toml:"target_temp_c" json:"target_temp_c"`
	HysteresisC        float64   `toml:"hysteresis_c" json:"hysteresis_c"`
	MinFreqPct         float64   `toml:"min_freq_pct" json:"min_freq_pct"`
	PCoreCruisePct     float64   `toml:"p_core_cruise_pct" json:"p_core_cruise_pct"`
	PCoreBoostPct      float64   `toml:"p_core_boost_pct" json:"p_core_boost_pct"`
	ECoreCruisePct     float64   `toml:"e_core_cruise_pct" json:"e_core_cruise_pct"`
	ECoreBoostPct      float64   `toml:"e_core_boost_pct" json:"e_core_boost_pct"`
	BoostLoadPct       float64   `toml:"boost_load_pct" json:"boost_load_pct"`
	SingleCoreBoostPct float64   `toml:"single_core_boost_pct" json:"single_core_boost_pct"`
	BoostDelayMS       int       `toml:"boost_delay_ms" json:"boost_delay_ms"`
	CooldownDelayMS    int       `toml:"cooldown_delay_ms" json:"cooldown_delay_ms"`
	RampUpPctPerSec    float64   `toml:"ramp_up_pct_per_sec" json:"ramp_up_pct_per_sec"`
	RampDownPctPerSec  float64   `toml:"ramp_down_pct_per_sec" json:"ramp_down_pct_per_sec"`
	TurboMode          TurboMode `toml:"turbo_mode" json:"turbo_mode"`
	EPP                string    `toml:"epp" json:"epp"`
	BoostEPP           string    `toml:"boost_epp" json:"boost_epp"`
	PL1Watts           float64   `toml:"pl1_watts" json:"pl1_watts"`
	PL2Watts           float64   `toml:"pl2_watts" json:"pl2_watts"`
}

// Config is the top-level daemon and profile configuration.
type Config struct {
	DefaultProfile    string             `toml:"default_profile" json:"default_profile"`
	PollIntervalMS    int                `toml:"poll_interval_ms" json:"poll_interval_ms"`
	SocketPath        string             `toml:"socket_path" json:"socket_path"`
	SocketMode        string             `toml:"socket_mode" json:"socket_mode"`
	SocketGroup       string             `toml:"socket_group" json:"socket_group"`
	StatePath         string             `toml:"state_path" json:"state_path"`
	RestoreOnExit     bool               `toml:"restore_on_exit" json:"restore_on_exit"`
	AutoBatterySwitch bool               `toml:"auto_battery_switch" json:"auto_battery_switch"`
	BatteryProfile    string             `toml:"battery_profile" json:"battery_profile"`
	ACProfile         string             `toml:"ac_profile" json:"ac_profile"`
	Profiles          map[string]Profile `toml:"profiles" json:"profiles"`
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
			},
			"balanced": {
				Description:        "Responsive daily driver: faster boost with moderate thermal & PL2 ceiling.",
				TargetTempC:        74,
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
			},
		},
	}
}

// Load reads a TOML config file, merging onto DefaultConfig so omitted fields
// inherit safe defaults. If the file does not exist, DefaultConfig is returned.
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

	// Preserve built-in profiles while allowing partial overrides or custom profiles.
	raw := DefaultConfig()
	raw.Profiles = make(map[string]Profile)
	if err := toml.Unmarshal(data, raw); err != nil {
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

	for name, p := range raw.Profiles {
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

	for name, p := range c.Profiles {
		if err := validateProfile(name, &p); err != nil {
			return err
		}
		c.Profiles[name] = p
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
