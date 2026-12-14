package config

import (
	"errors"
	"fmt"
	"slices"
)

// FanSettings is everything about a profile's fan that can be tuned live.
type FanSettings struct {
	Curve             []FanCurvePoint `json:"curve"`
	MaxPct            float64         `json:"max_pct"`
	SmoothingSec      float64         `json:"smoothing_sec"`
	HoldSec           float64         `json:"hold_sec"`
	RampUpPctPerSec   float64         `json:"ramp_up_pct_per_sec"`
	RampDownPctPerSec float64         `json:"ramp_down_pct_per_sec"`
}

// Limits for a tunable fan curve.
const (
	MinCurvePoints = 2
	MaxCurvePoints = 10
	MinCurveTempC  = 20
	MaxCurveTempC  = 100
)

// FanSettings returns a copy of the profile's fan tuning.
func (p Profile) FanSettings() FanSettings {
	return FanSettings{
		Curve:             slices.Clone(p.FanCurve),
		MaxPct:            p.FanMaxPct,
		SmoothingSec:      p.FanSmoothingSec,
		HoldSec:           p.FanHoldSec,
		RampUpPctPerSec:   p.FanRampUpPctPerSec,
		RampDownPctPerSec: p.FanRampDownPctPerSec,
	}
}

// ApplyFanSettings writes validated tuning back into the profile.
func (p *Profile) ApplyFanSettings(s FanSettings) {
	p.FanCurve = slices.Clone(s.Curve)
	p.FanMaxPct = s.MaxPct
	p.FanMinPct = min(p.FanMinPct, s.MaxPct)
	p.FanSmoothingSec = s.SmoothingSec
	p.FanHoldSec = s.HoldSec
	p.FanRampUpPctPerSec = s.RampUpPctPerSec
	p.FanRampDownPctPerSec = s.RampDownPctPerSec
}

// Validate rejects curves that would make the fan behave erratically.
func (s FanSettings) Validate() error {
	if len(s.Curve) < MinCurvePoints || len(s.Curve) > MaxCurvePoints {
		return fmt.Errorf("fan curve needs %d to %d points", MinCurvePoints, MaxCurvePoints)
	}
	for i, pt := range s.Curve {
		if pt.TempC < MinCurveTempC || pt.TempC > MaxCurveTempC || pt.SpeedPct < 0 || pt.SpeedPct > 100 {
			return fmt.Errorf("fan curve point %d is out of range", i+1)
		}
		if i > 0 && (pt.TempC <= s.Curve[i-1].TempC || pt.SpeedPct < s.Curve[i-1].SpeedPct) {
			return errors.New("fan curve must rise: each point hotter and not slower than the one before")
		}
	}
	if s.MaxPct < 0 || s.MaxPct > 100 {
		return errors.New("fan max must be between 0 and 100%")
	}
	if s.SmoothingSec < 0.5 || s.SmoothingSec > 60 || s.HoldSec < 0 || s.HoldSec > 180 {
		return errors.New("smoothing must be 0.5-60s and hold 0-180s")
	}
	if s.RampUpPctPerSec < 0.5 || s.RampUpPctPerSec > 100 || s.RampDownPctPerSec < 0.5 || s.RampDownPctPerSec > 100 {
		return errors.New("ramp rates must be 0.5-100%/s")
	}
	return nil
}

// DefaultFanSettings returns the built-in tuning for a profile (custom profiles
// use the quiet defaults).
func DefaultFanSettings(name string) FanSettings {
	def := DefaultConfig().Profiles
	p, ok := def[name]
	if !ok {
		p = def["quiet"]
	}
	return p.FanSettings()
}

// legacyCurves are the v1.2.0 defaults, which were steep enough to make fans
// surge. Configs still carrying one verbatim were never customised, so they are
// moved to the current default.
var legacyCurves = map[string][]FanCurvePoint{
	"silent":      {{TempC: 45, SpeedPct: 0}, {TempC: 56, SpeedPct: 0}, {TempC: 64, SpeedPct: 18}, {TempC: 74, SpeedPct: 30}, {TempC: 82, SpeedPct: 60}},
	"quiet":       {{TempC: 45, SpeedPct: 0}, {TempC: 58, SpeedPct: 0}, {TempC: 66, SpeedPct: 22}, {TempC: 75, SpeedPct: 45}, {TempC: 84, SpeedPct: 75}},
	"balanced":    {{TempC: 45, SpeedPct: 0}, {TempC: 54, SpeedPct: 20}, {TempC: 65, SpeedPct: 45}, {TempC: 76, SpeedPct: 70}, {TempC: 85, SpeedPct: 95}},
	"performance": {{TempC: 40, SpeedPct: 25}, {TempC: 55, SpeedPct: 45}, {TempC: 70, SpeedPct: 75}, {TempC: 82, SpeedPct: 100}},
	"battery":     {{TempC: 45, SpeedPct: 0}, {TempC: 58, SpeedPct: 0}, {TempC: 66, SpeedPct: 18}, {TempC: 76, SpeedPct: 40}},
}

func upgradeLegacyCurve(name string, p *Profile, fallback Profile) {
	if old, ok := legacyCurves[name]; ok && slices.Equal(p.FanCurve, old) {
		p.FanCurve = slices.Clone(fallback.FanCurve)
		// The old balanced cap and target go with the old curve. A 74°C
		// target sits just under where firmware already throttles, and the
		// two limiters fought each other.
		if name == "balanced" && p.FanMaxPct == 75 {
			p.FanMaxPct = fallback.FanMaxPct
		}
		if name == "balanced" && p.TargetTempC == 74 {
			p.TargetTempC = fallback.TargetTempC
		}
	}
}
