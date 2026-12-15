package config

import (
	"errors"
	"fmt"
	"sort"
)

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
