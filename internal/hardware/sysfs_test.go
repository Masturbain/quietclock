package hardware

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Masturbain/quietclock/internal/config"
)

func writeFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLinuxBackendHybridSysfs(t *testing.T) {
	root := t.TempDir()
	sys := filepath.Join(root, "sys")
	proc := filepath.Join(root, "proc")

	writeFixture(t, filepath.Join(proc, "cpuinfo"), "processor\t: 0\nmodel name\t: 12th Gen Intel(R) Core(TM) i5-1235U\n")
	writeFixture(t, filepath.Join(proc, "stat"), "cpu  100 0 50 850 0 0 0 0\ncpu0 50 0 25 425 0 0 0 0\ncpu1 50 0 25 425 0 0 0 0\n")

	// Hybrid topology: cpu0 = P-core, cpu1 = E-core
	writeFixture(t, filepath.Join(sys, "devices/cpu_core/cpus"), "0\n")
	writeFixture(t, filepath.Join(sys, "devices/cpu_atom/cpus"), "1\n")

	for id, maxFreq := range map[int]int{0: 4400000, 1: 3300000} {
		base := filepath.Join(sys, fmt.Sprintf("devices/system/cpu/cpu%d/cpufreq", id))
		writeFixture(t, filepath.Join(base, "cpuinfo_min_freq"), "400000\n")
		writeFixture(t, filepath.Join(base, "cpuinfo_max_freq"), fmt.Sprintf("%d\n", maxFreq))
		writeFixture(t, filepath.Join(base, "scaling_cur_freq"), "1800000\n")
		writeFixture(t, filepath.Join(base, "scaling_max_freq"), fmt.Sprintf("%d\n", maxFreq))
		writeFixture(t, filepath.Join(base, "scaling_governor"), "powersave\n")
		writeFixture(t, filepath.Join(base, "energy_performance_preference"), "balance_performance\n")
		writeFixture(t, filepath.Join(base, "energy_performance_available_preferences"), "default performance balance_performance balance_power power\n")
	}

	writeFixture(t, filepath.Join(sys, "devices/system/cpu/intel_pstate/no_turbo"), "0\n")

	// coretemp + fan hwmon
	writeFixture(t, filepath.Join(sys, "class/hwmon/hwmon0/name"), "coretemp\n")
	writeFixture(t, filepath.Join(sys, "class/hwmon/hwmon0/temp1_label"), "Package id 0\n")
	writeFixture(t, filepath.Join(sys, "class/hwmon/hwmon0/temp1_input"), "58500\n")
	writeFixture(t, filepath.Join(sys, "class/hwmon/hwmon1/name"), "dell_smm\n")
	writeFixture(t, filepath.Join(sys, "class/hwmon/hwmon1/fan1_label"), "Processor Fan\n")
	writeFixture(t, filepath.Join(sys, "class/hwmon/hwmon1/fan1_input"), "2400\n")

	// RAPL
	rapl := filepath.Join(sys, "class/powercap/intel-rapl:0")
	writeFixture(t, filepath.Join(rapl, "name"), "package-0\n")
	writeFixture(t, filepath.Join(rapl, "energy_uj"), "10000000\n")
	writeFixture(t, filepath.Join(rapl, "max_energy_range_uj"), "262143328850\n")
	writeFixture(t, filepath.Join(rapl, "constraint_0_name"), "long_term\n")
	writeFixture(t, filepath.Join(rapl, "constraint_0_power_limit_uw"), "28000000\n")
	writeFixture(t, filepath.Join(rapl, "constraint_0_max_power_uw"), "45000000\n")
	writeFixture(t, filepath.Join(rapl, "constraint_1_name"), "short_term\n")
	writeFixture(t, filepath.Join(rapl, "constraint_1_power_limit_uw"), "64000000\n")
	writeFixture(t, filepath.Join(rapl, "constraint_1_max_power_uw"), "64000000\n")

	// Power supply
	writeFixture(t, filepath.Join(sys, "class/power_supply/AC/type"), "Mains\n")
	writeFixture(t, filepath.Join(sys, "class/power_supply/AC/online"), "1\n")
	writeFixture(t, filepath.Join(sys, "class/power_supply/BAT0/type"), "Battery\n")
	writeFixture(t, filepath.Join(sys, "class/power_supply/BAT0/capacity"), "91\n")
	writeFixture(t, filepath.Join(sys, "class/power_supply/BAT0/status"), "Charging\n")

	b, err := NewLinuxBackendWithRoots(sys, proc, config.DefaultConfig().Fan)
	if err != nil {
		t.Fatalf("NewLinuxBackendWithRoots failed: %v", err)
	}

	snap, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if !snap.TurboEnabled || snap.CoreMaxFreqKHz[0] != 4400000 || snap.PL2UW != 64000000 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	// Update /proc/stat to simulate 50% load
	writeFixture(t, filepath.Join(proc, "stat"), "cpu  150 0 100 950 0 0 0 0\ncpu0 90 0 60 450 0 0 0 0\ncpu1 60 0 40 500 0 0 0 0\n")

	tel, err := b.ReadTelemetry()
	if err != nil {
		t.Fatalf("ReadTelemetry failed: %v", err)
	}
	if !tel.IsHybrid || len(tel.Cores) != 2 {
		t.Fatalf("expected hybrid 2-core telemetry, got hybrid=%v cores=%d", tel.IsHybrid, len(tel.Cores))
	}
	if tel.Cores[0].Type != CoreP || tel.Cores[1].Type != CoreE {
		t.Fatalf("expected cpu0=P cpu1=E, got %s %s", tel.Cores[0].Type, tel.Cores[1].Type)
	}
	if tel.PackageTempC != 58.5 {
		t.Fatalf("expected 58.5C, got %.1f", tel.PackageTempC)
	}
	if len(tel.Fans) != 1 || tel.Fans[0].RPM != 2400 {
		t.Fatalf("unexpected fans: %+v", tel.Fans)
	}
	if !tel.Power.OnAC || tel.Power.BatteryPct != 91 {
		t.Fatalf("unexpected power: %+v", tel.Power)
	}
	if tel.TotalLoadPct < 49 || tel.TotalLoadPct > 51 {
		t.Fatalf("expected ~50%% load, got %.1f%%", tel.TotalLoadPct)
	}

	// Test writes & restore
	if err := b.SetCoreMaxFreq(0, 2200000); err != nil {
		t.Fatal(err)
	}
	if err := b.SetCoreEPP(0, "power"); err != nil {
		t.Fatal(err)
	}
	if err := b.SetTurbo(false); err != nil {
		t.Fatal(err)
	}
	if err := b.SetRAPLLimits(15, 22); err != nil {
		t.Fatal(err)
	}

	tel2, _ := b.ReadTelemetry()
	if tel2.TurboEnabled {
		t.Fatal("expected turbo disabled")
	}
	if tel2.Cores[0].CapFreqKHz != 2200000 || tel2.Cores[0].EPP != "power" {
		t.Fatalf("expected updated cap/epp, got %+v", tel2.Cores[0])
	}
	if tel2.RAPL.PL1Watts != 15 || tel2.RAPL.PL2Watts != 22 {
		t.Fatalf("expected updated RAPL 15/22W, got %.1f/%.1f", tel2.RAPL.PL1Watts, tel2.RAPL.PL2Watts)
	}

	if err := b.Restore(snap); err != nil {
		t.Fatal(err)
	}
	tel3, _ := b.ReadTelemetry()
	if !tel3.TurboEnabled || tel3.Cores[0].CapFreqKHz != 4400000 || tel3.RAPL.PL2Watts != 64 {
		t.Fatalf("restore failed: turbo=%v cap=%d pl2=%.1f", tel3.TurboEnabled, tel3.Cores[0].CapFreqKHz, tel3.RAPL.PL2Watts)
	}
}
