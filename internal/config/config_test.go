package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultConfigValid(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("DefaultConfig failed validation: %v", err)
	}
	names := cfg.ProfileNames()
	expected := []string{"silent", "quiet", "balanced", "performance", "battery"}
	if len(names) != len(expected) {
		t.Fatalf("expected %d profiles, got %d: %v", len(expected), len(names), names)
	}
	for i, name := range expected {
		if names[i] != name {
			t.Fatalf("expected profile[%d]=%q, got %q", i, name, names[i])
		}
		p := cfg.Profiles[name]
		if len(p.FanCurve) == 0 {
			t.Fatalf("expected default fan curve on profile %q", name)
		}
		if p.PlatformProfile == "" {
			t.Fatalf("expected default platform_profile on profile %q", name)
		}
	}
	if !cfg.Fan.Enabled || cfg.Fan.CriticalTempC != 88 || cfg.Fan.EmergencyTempC != 92 {
		t.Fatalf("unexpected default fan config: %+v", cfg.Fan)
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	cfg := DefaultConfig()
	cfg.DefaultProfile = "silent"
	cfg.Profiles["custom_gaming"] = Profile{
		Description:        "Custom gaming profile",
		TargetTempC:        78,
		HysteresisC:        4,
		MinFreqPct:         40,
		PCoreCruisePct:     70,
		PCoreBoostPct:      95,
		ECoreCruisePct:     75,
		ECoreBoostPct:      95,
		BoostLoadPct:       20,
		SingleCoreBoostPct: 50,
		BoostDelayMS:       300,
		CooldownDelayMS:    4000,
		RampUpPctPerSec:    60,
		RampDownPctPerSec:  15,
		TurboMode:          TurboOn,
		EPP:                "balance_performance",
		BoostEPP:           "performance",
		PL1Watts:           30,
		PL2Watts:           42,
		PlatformProfile:    "performance",
		FanMode:            FanModeCurve,
		FanMinPct:          10,
		FanMaxPct:          90,
		FanFixedPct:        70,
		FanCurve: []FanCurvePoint{
			{TempC: 45, SpeedPct: 20},
			{TempC: 75, SpeedPct: 90},
		},
	}

	if err := cfg.Save(path); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.DefaultProfile != "silent" {
		t.Fatalf("expected default_profile=silent, got %q", loaded.DefaultProfile)
	}
	cg, ok := loaded.Profiles["custom_gaming"]
	if !ok {
		t.Fatalf("expected custom_gaming profile to be preserved")
	}
	if cg.FanMaxPct != 90 || len(cg.FanCurve) != 2 || cg.PlatformProfile != "performance" {
		t.Fatalf("unexpected custom_gaming fan fields: %+v", cg)
	}
	if _, ok := loaded.Profiles["quiet"]; !ok {
		t.Fatalf("expected built-in quiet profile to still exist")
	}
}

func TestV1ConfigUpgradePreservesFanDefaultsAndExplicitZero(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "v1.toml")
	// Simulates a v1.0.0 config with no [fan] section and no fan_* fields on profiles,
	// plus one explicit fan_max_pct = 0 on silent to verify explicit zero is honored.
	content := `
default_profile = "quiet"

[profiles.silent]
target_temp_c = 52.0
p_core_cruise_pct = 35.0
p_core_boost_pct = 50.0
fan_max_pct = 0.0

[profiles.quiet]
target_temp_c = 63.0
p_core_cruise_pct = 48.0
p_core_boost_pct = 90.0
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load v1 config failed: %v", err)
	}
	if !cfg.Fan.Enabled || cfg.Fan.Backend != "auto" || cfg.Fan.CriticalTempC != 88 {
		t.Fatalf("expected default [fan] settings to be backfilled, got %+v", cfg.Fan)
	}
	if cfg.Profiles["silent"].FanMaxPct != 0 {
		t.Fatalf("expected explicit fan_max_pct = 0 to be honored, got %.1f", cfg.Profiles["silent"].FanMaxPct)
	}
	if len(cfg.Profiles["silent"].FanCurve) == 0 || cfg.Profiles["silent"].PlatformProfile != "low-power" {
		t.Fatalf("expected silent fan curve and platform_profile backfilled, got %+v", cfg.Profiles["silent"])
	}
	if cfg.Profiles["quiet"].FanMaxPct != 45 || len(cfg.Profiles["quiet"].FanCurve) == 0 {
		t.Fatalf("expected quiet fan defaults backfilled, got max=%.1f curve=%d",
			cfg.Profiles["quiet"].FanMaxPct, len(cfg.Profiles["quiet"].FanCurve))
	}
}

func TestLoadMissingFileReturnsDefaults(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "nonexistent.toml"))
	if err != nil {
		t.Fatalf("expected no error for missing file, got %v", err)
	}
	if cfg.DefaultProfile != "quiet" {
		t.Fatalf("expected default profile quiet, got %q", cfg.DefaultProfile)
	}
}

func TestInvalidTargetTempRejected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.toml")
	content := `
default_profile = "quiet"
[profiles.quiet]
target_temp_c = 150
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected error for target_temp_c=150, got nil")
	}
}

func TestImportNBFCJSON(t *testing.T) {
	dir := t.TempDir()
	nbfcPath := filepath.Join(dir, "TestBook.json")
	jsonData := `{
		"NotebookModel": "Acer Swift 3 SF314-512",
		"ReadWriteWords": false,
		"FanConfigurations": [
			{
				"FanDisplayName": "CPU Fan",
				"ReadRegister": 20,
				"WriteRegister": 22,
				"ReadWords": true,
				"MinSpeedValue": 100,
				"MaxSpeedValue": 0,
				"IndependentReadMinMaxValues": true,
				"MinSpeedValueRead": 0,
				"MaxSpeedValueRead": 5000,
				"ResetRequired": true,
				"FanSpeedResetValue": 255,
				"FanSpeedPercentageOverrides": [
					{"FanSpeedPercentage": 0, "FanSpeedValue": 255, "TargetOperation": "Write"}
				]
			}
		],
		"RegisterWriteConfigurations": [
			{
				"WriteMode": "Or",
				"WriteOccasion": "OnInitialization",
				"Register": 34,
				"Value": 4,
				"ResetRequired": true,
				"ResetValue": 251,
				"ResetWriteMode": "And"
			}
		]
	}`
	if err := os.WriteFile(nbfcPath, []byte(jsonData), 0o644); err != nil {
		t.Fatal(err)
	}

	ec, model, err := ImportNBFCJSON(nbfcPath)
	if err != nil {
		t.Fatalf("ImportNBFCJSON failed: %v", err)
	}
	if model != "Acer Swift 3 SF314-512" {
		t.Fatalf("unexpected model: %q", model)
	}
	if !ec.Enabled || len(ec.Fans) != 1 || len(ec.InitWrites) != 1 {
		t.Fatalf("unexpected imported EC config: %+v", ec)
	}
	f := ec.Fans[0]
	if !f.ReadWords || f.WriteWords || f.MinSpeedValue != 100 || f.MaxSpeedValue != 0 || !f.IndependentReadMinMax || f.MaxSpeedValueRead != 5000 {
		t.Fatalf("unexpected imported fan entry: %+v", f)
	}
	rw := ec.InitWrites[0]
	if rw.Mode != "or" || rw.Occasion != "init" || rw.Register != 34 || !rw.ResetRequired || rw.ResetMode != "and" {
		t.Fatalf("unexpected imported RegisterWriteConfiguration: %+v", rw)
	}

	// Reject Lua/ACPI-only NBFC config without WriteRegister
	luaPath := filepath.Join(dir, "LuaOnly.json")
	if err := os.WriteFile(luaPath, []byte(`{"NotebookModel":"LuaBook","FanConfigurations":[{"FanDisplayName":"CPU","WriteAcpiMethod":"SFNV"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ImportNBFCJSON(luaPath); err == nil || !strings.Contains(err.Error(), "WriteRegister") {
		t.Fatalf("expected descriptive error for ACPI/Lua-only NBFC config, got %v", err)
	}
}

func TestFindMatchingNBFCConfigs(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "Acer Swift SF314-512.json"), []byte(`{"NotebookModel":"Acer Swift SF314-512"}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "Lenovo ThinkPad T14.json"), []byte(`{"NotebookModel":"Lenovo ThinkPad T14"}`), 0o644)

	matches := FindMatchingNBFCConfigs("Acer", "Swift SF314-512", []string{dir})
	if len(matches) == 0 || !strings.Contains(matches[0].NotebookModel, "SF314-512") {
		t.Fatalf("expected Acer Swift SF314-512 top match, got %+v", matches)
	}
}

func TestPowerProfilesMapping(t *testing.T) {
	cfg := DefaultConfig()
	if !cfg.PowerProfiles.Enabled || cfg.PowerProfiles.PowerSaver != "quiet" {
		t.Fatalf("unexpected defaults: %+v", cfg.PowerProfiles)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	cfg.PowerProfiles.Performance = "nope"
	if err := cfg.Validate(); err == nil {
		t.Fatal("a mapping to a missing profile must be rejected")
	}
	cfg.PowerProfiles.Performance = ""
	if err := cfg.Validate(); err != nil || cfg.PowerProfiles.Performance != "performance" {
		t.Fatalf("empty mapping should fall back to the default, got %q (%v)", cfg.PowerProfiles.Performance, err)
	}
}
