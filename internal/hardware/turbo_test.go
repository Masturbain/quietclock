package hardware

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/Masturbain/quietclock/internal/config"
)

// intel_pstate lowers cpuinfo_max_freq to the base clock while turbo is off.
// A daemon started in that state must not stay capped there forever.
func TestMaxFrequencyFollowsTurboState(t *testing.T) {
	root := t.TempDir()
	sys, proc := filepath.Join(root, "sys"), filepath.Join(root, "proc")
	writeFixture(t, filepath.Join(proc, "cpuinfo"), "model name\t: test\n")
	writeFixture(t, filepath.Join(proc, "stat"), "cpu  1 0 1 8 0 0 0 0\ncpu0 1 0 1 8 0 0 0 0\n")
	cpu := filepath.Join(sys, "devices/system/cpu/cpu0/cpufreq")
	setMax := func(khz int) {
		writeFixture(t, filepath.Join(cpu, "cpuinfo_max_freq"), fmt.Sprintf("%d\n", khz))
	}
	setMax(2000000)
	writeFixture(t, filepath.Join(cpu, "cpuinfo_min_freq"), "400000\n")
	writeFixture(t, filepath.Join(cpu, "scaling_max_freq"), "2000000\n")
	writeFixture(t, filepath.Join(sys, "devices/system/cpu/intel_pstate/no_turbo"), "1\n")

	b, err := NewLinuxBackendWithRoots(sys, proc, config.DefaultConfig().Fan)
	if err != nil {
		t.Fatal(err)
	}
	if got := readStringFile(filepath.Join(sys, "devices/system/cpu/intel_pstate/no_turbo")); got[0] != '1' {
		t.Fatalf("probing must leave turbo as it was, got %q", got)
	}
	snap, err := b.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	// Turbo comes on and the kernel raises the hardware maximum.
	if err := b.SetTurbo(true); err != nil {
		t.Fatal(err)
	}
	setMax(4400000)
	tel, err := b.ReadTelemetry()
	if err != nil {
		t.Fatal(err)
	}
	if tel.Cores[0].MaxFreqKHz != 4400000 {
		t.Fatalf("expected the turbo maximum, got %d", tel.Cores[0].MaxFreqKHz)
	}
	if err := b.SetCoreMaxFreq(0, 4400000); err != nil {
		t.Fatal(err)
	}
	if tel, _ = b.ReadTelemetry(); tel.Cores[0].CapFreqKHz != 4400000 {
		t.Fatalf("cap stuck at %d", tel.Cores[0].CapFreqKHz)
	}

	// The core was uncapped when we arrived, so it must be uncapped when we leave.
	if err := b.Restore(snap); err != nil {
		t.Fatal(err)
	}
	if tel, _ = b.ReadTelemetry(); tel.Cores[0].CapFreqKHz != 4400000 {
		t.Fatalf("restore left the CPU capped at %d", tel.Cores[0].CapFreqKHz)
	}
}
