package config

import (
	"os"
	"path/filepath"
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
	if _, ok := loaded.Profiles["custom_gaming"]; !ok {
		t.Fatalf("expected custom_gaming profile to be preserved")
	}
	if _, ok := loaded.Profiles["quiet"]; !ok {
		t.Fatalf("expected built-in quiet profile to still exist")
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
