package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestOldDefaultCurveIsUpgradedButCustomCurveIsKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	toml := `default_profile = "balanced"
[profiles.balanced]
target_temp_c = 74.0
fan_max_pct = 75.0
fan_curve = [{temp_c=45,speed_pct=0},{temp_c=54,speed_pct=20},{temp_c=65,speed_pct=45},{temp_c=76,speed_pct=70},{temp_c=85,speed_pct=95}]
[profiles.quiet]
target_temp_c = 64.0
fan_curve = [{temp_c=40,speed_pct=10},{temp_c=80,speed_pct=60}]
`
	if err := os.WriteFile(path, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got, want := cfg.Profiles["balanced"].FanSettings(), DefaultFanSettings("balanced")
	if !slices.Equal(got.Curve, want.Curve) || got.MaxPct != want.MaxPct || got.HoldSec != want.HoldSec {
		t.Fatalf("v1.2.0 default curve should be upgraded, got %+v", got)
	}
	if got := cfg.Profiles["balanced"].TargetTempC; got != 80 {
		t.Fatalf("old balanced target should be upgraded, got %.0f", got)
	}
	custom := []FanCurvePoint{{TempC: 40, SpeedPct: 10}, {TempC: 80, SpeedPct: 60}}
	if !slices.Equal(cfg.Profiles["quiet"].FanCurve, custom) {
		t.Fatalf("custom curve must be kept, got %v", cfg.Profiles["quiet"].FanCurve)
	}
}

func TestPackagedConfigMatchesBuiltInFanDefaults(t *testing.T) {
	cfg, err := Load("../../packaging/config/config.toml")
	if err != nil {
		t.Fatal(err)
	}
	for name := range DefaultConfig().Profiles {
		got, want := cfg.Profiles[name].FanSettings(), DefaultFanSettings(name)
		if !slices.Equal(got.Curve, want.Curve) || got.MaxPct != want.MaxPct ||
			got.SmoothingSec != want.SmoothingSec || got.HoldSec != want.HoldSec ||
			got.RampUpPctPerSec != want.RampUpPctPerSec || got.RampDownPctPerSec != want.RampDownPctPerSec {
			t.Errorf("%s: packaged %+v differs from built-in %+v", name, got, want)
		}
	}
}

func TestFanSettingsValidation(t *testing.T) {
	ok := DefaultFanSettings("quiet")
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	falling := DefaultFanSettings("quiet")
	falling.Curve = []FanCurvePoint{{TempC: 50, SpeedPct: 60}, {TempC: 70, SpeedPct: 30}}
	onePoint := DefaultFanSettings("quiet")
	onePoint.Curve = onePoint.Curve[:1]
	duplicateTemp := DefaultFanSettings("quiet")
	duplicateTemp.Curve = []FanCurvePoint{{TempC: 60, SpeedPct: 0}, {TempC: 60, SpeedPct: 30}}
	for name, s := range map[string]FanSettings{"falling": falling, "one point": onePoint, "duplicate temp": duplicateTemp} {
		if s.Validate() == nil {
			t.Errorf("%s curve should be rejected", name)
		}
	}
}
