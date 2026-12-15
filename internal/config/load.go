package config

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/BurntSushi/toml"
	"os"
	"path/filepath"
)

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
