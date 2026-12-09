package hardware

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Masturbain/quietclock/internal/config"
)

func setupMinimalCPU(t *testing.T, sys, proc string) {
	t.Helper()
	writeFixture(t, filepath.Join(proc, "cpuinfo"), "processor\t: 0\nmodel name\t: 12th Gen Intel(R) Core(TM) i5-1240P\n")
	writeFixture(t, filepath.Join(proc, "stat"), "cpu  100 0 50 850 0 0 0 0\ncpu0 100 0 50 850 0 0 0 0\n")
	base := filepath.Join(sys, "devices/system/cpu/cpu0/cpufreq")
	writeFixture(t, filepath.Join(base, "cpuinfo_min_freq"), "400000\n")
	writeFixture(t, filepath.Join(base, "cpuinfo_max_freq"), "4400000\n")
	writeFixture(t, filepath.Join(base, "scaling_cur_freq"), "1800000\n")
	writeFixture(t, filepath.Join(base, "scaling_max_freq"), "4400000\n")
}

func TestHwmonPWMControlAndGPUExclusion(t *testing.T) {
	root := t.TempDir()
	sys := filepath.Join(root, "sys")
	proc := filepath.Join(root, "proc")
	setupMinimalCPU(t, sys, proc)

	// GPU fan (amdgpu) must be ignored
	writeFixture(t, filepath.Join(sys, "class/hwmon/hwmon0/name"), "amdgpu\n")
	writeFixture(t, filepath.Join(sys, "class/hwmon/hwmon0/fan1_input"), "1800\n")
	writeFixture(t, filepath.Join(sys, "class/hwmon/hwmon0/pwm1"), "120\n")
	writeFixture(t, filepath.Join(sys, "class/hwmon/hwmon0/pwm1_enable"), "2\n")

	// Dell SMM CPU fan with write-only (0200) pwm1_enable quirk
	writeFixture(t, filepath.Join(sys, "class/hwmon/hwmon1/name"), "dell_smm\n")
	writeFixture(t, filepath.Join(sys, "class/hwmon/hwmon1/fan1_label"), "Processor Fan\n")
	writeFixture(t, filepath.Join(sys, "class/hwmon/hwmon1/fan1_input"), "2000\n")
	writeFixture(t, filepath.Join(sys, "class/hwmon/hwmon1/pwm1"), "128\n")
	enPath := filepath.Join(sys, "class/hwmon/hwmon1/pwm1_enable")
	writeFixture(t, enPath, "2\n")
	if err := os.Chmod(enPath, 0o200); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(enPath, 0o644) }()

	b, err := NewLinuxBackendWithRoots(sys, proc, config.DefaultConfig().Fan)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := b.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	// Restore value should default to "2" when pwm1_enable is write-only
	if snap.Fan.HwmonEnables[enPath] != "2" {
		t.Fatalf("expected default restore '2' for write-only pwm1_enable, got %q", snap.Fan.HwmonEnables[enPath])
	}

	tel, err := b.ReadTelemetry()
	if err != nil {
		t.Fatal(err)
	}
	if tel.FanControl.Backend != "hwmon" || !tel.FanControl.DirectControl {
		t.Fatalf("expected active backend hwmon with direct control, got %+v", tel.FanControl)
	}
	if len(tel.Fans) != 1 || tel.Fans[0].Name != "Processor Fan" {
		t.Fatalf("expected only Processor Fan (amdgpu excluded), got %+v", tel.Fans)
	}

	if err := b.SetFanSpeed(50); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(enPath, 0o644)
	if got := strings.TrimSpace(readStringFile(enPath)); got != "1" {
		t.Fatalf("expected pwm1_enable='1', got %q", got)
	}
	if got := strings.TrimSpace(readStringFile(filepath.Join(sys, "class/hwmon/hwmon1/pwm1"))); got != "128" {
		t.Fatalf("expected pwm1='128' for 50%%, got %q", got)
	}

	if err := b.SetFanAuto(); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(readStringFile(enPath)); got != "2" {
		t.Fatalf("expected pwm1_enable='2' on SetFanAuto, got %q", got)
	}
}

func TestThinkPadACPIFanControl(t *testing.T) {
	root := t.TempDir()
	sys := filepath.Join(root, "sys")
	proc := filepath.Join(root, "proc")
	setupMinimalCPU(t, sys, proc)

	ibmPath := filepath.Join(proc, "acpi/ibm/fan")
	writeFixture(t, ibmPath, "status:\t\tenabled\nspeed:\t\t2300\nlevel:\t\tauto\ncommands:\tlevel <level> (<level> is 0-7, auto, disengaged, full-speed)\n")

	b, err := NewLinuxBackendWithRoots(sys, proc, config.DefaultConfig().Fan)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := b.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Fan.HasThinkPad || snap.Fan.ThinkPadLevel != "auto" {
		t.Fatalf("unexpected ThinkPad snapshot: %+v", snap.Fan)
	}

	tel, _ := b.ReadTelemetry()
	if tel.FanControl.Backend != "thinkpad" || !tel.FanControl.DirectControl {
		t.Fatalf("expected thinkpad backend, got %+v", tel.FanControl)
	}
	if len(tel.Fans) != 1 || tel.Fans[0].RPM != 2300 {
		t.Fatalf("expected 2300 RPM ThinkPad fan, got %+v", tel.Fans)
	}

	if err := b.SetFanSpeed(50); err != nil {
		t.Fatal(err)
	}
	if got := readStringFile(ibmPath); got != "level 4" {
		t.Fatalf("expected 'level 4' for 50%%, got %q", got)
	}

	if err := b.SetFanSpeed(0); err != nil {
		t.Fatal(err)
	}
	if got := readStringFile(ibmPath); got != "level 0" {
		t.Fatalf("expected 'level 0' for 0%%, got %q", got)
	}

	if err := b.Restore(snap); err != nil {
		t.Fatal(err)
	}
	if got := readStringFile(ibmPath); got != "level auto" {
		t.Fatalf("expected 'level auto' on restore, got %q", got)
	}
}

func TestACPICoolingDeviceFanControl(t *testing.T) {
	root := t.TempDir()
	sys := filepath.Join(root, "sys")
	proc := filepath.Join(root, "proc")
	setupMinimalCPU(t, sys, proc)

	// Processor cooling device must be ignored; Fan must be selected
	writeFixture(t, filepath.Join(sys, "class/thermal/cooling_device0/type"), "Processor\n")
	writeFixture(t, filepath.Join(sys, "class/thermal/cooling_device0/max_state"), "10\n")
	writeFixture(t, filepath.Join(sys, "class/thermal/cooling_device0/cur_state"), "0\n")

	fanCur := filepath.Join(sys, "class/thermal/cooling_device1/cur_state")
	writeFixture(t, filepath.Join(sys, "class/thermal/cooling_device1/type"), "Fan\n")
	writeFixture(t, filepath.Join(sys, "class/thermal/cooling_device1/max_state"), "4\n")
	writeFixture(t, fanCur, "1\n")

	b, err := NewLinuxBackendWithRoots(sys, proc, config.DefaultConfig().Fan)
	if err != nil {
		t.Fatal(err)
	}
	snap, _ := b.Snapshot()

	tel, _ := b.ReadTelemetry()
	if tel.FanControl.Backend != "acpi" || !tel.FanControl.DirectControl {
		t.Fatalf("expected acpi backend, got %+v", tel.FanControl)
	}
	if len(tel.Fans) != 1 || tel.Fans[0].SpeedPct != 25 {
		t.Fatalf("expected 1 ACPI fan at 25%%, got %+v", tel.Fans)
	}

	if err := b.SetFanSpeed(75); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(readStringFile(fanCur)); got != "3" {
		t.Fatalf("expected cur_state=3 for 75%%, got %q", got)
	}

	if err := b.Restore(snap); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(readStringFile(fanCur)); got != "1" {
		t.Fatalf("expected restored cur_state=1, got %q", got)
	}
}

func TestECRegisterControlAndInvertedRange(t *testing.T) {
	root := t.TempDir()
	sys := filepath.Join(root, "sys")
	proc := filepath.Join(root, "proc")
	setupMinimalCPU(t, sys, proc)

	ecFile := filepath.Join(root, "ec0_io")
	ecData := make([]byte, 256)
	ecData[34] = 0x01 // bit 2 unset initially
	ecData[22] = 100  // inverted min=100 -> 0%
	if err := os.WriteFile(ecFile, ecData, 0o644); err != nil {
		t.Fatal(err)
	}

	fanCfg := config.DefaultConfig().Fan
	fanCfg.Backend = "ec"
	fanCfg.EC = config.ECConfig{
		Enabled: true,
		IOPath:  ecFile,
		Fans: []config.ECFanEntry{
			{
				Name:               "EC CPU Fan",
				ReadRegister:       22,
				WriteRegister:      22,
				MinSpeedValue:      100, // inverted: 100 = 0%, 0 = 100%
				MaxSpeedValue:      0,
				ResetRequired:      true,
				FanSpeedResetValue: 255,
			},
		},
		InitWrites: []config.ECRegisterWrite{
			{
				Mode:          "or",
				Occasion:      "init",
				Register:      34,
				Value:         0x04,
				ResetRequired: true,
				ResetValue:    0xFB, // ~0x04
				ResetMode:     "and",
			},
		},
	}

	b, err := NewLinuxBackendWithRoots(sys, proc, fanCfg)
	if err != nil {
		t.Fatal(err)
	}
	snap, _ := b.Snapshot()

	if err := b.SetFanSpeed(40); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(ecFile)
	if err != nil {
		t.Fatal(err)
	}
	if raw[34] != 0x05 {
		t.Fatalf("expected EC reg 34=0x05 after OR init write, got 0x%02x", raw[34])
	}
	if raw[22] != 60 {
		t.Fatalf("expected EC reg 22=60 for inverted 40%%, got %d", raw[22])
	}

	tel, _ := b.ReadTelemetry()
	if len(tel.Fans) != 1 || tel.Fans[0].SpeedPct < 39 || tel.Fans[0].SpeedPct > 41 {
		t.Fatalf("expected EC fan reading ~40%%, got %+v", tel.Fans)
	}

	if err := b.Restore(snap); err != nil {
		t.Fatal(err)
	}
	raw2, _ := os.ReadFile(ecFile)
	if raw2[22] != 255 || raw2[34] != 0x01 {
		t.Fatalf("expected EC reset reg22=255 reg34=0x01, got reg22=%d reg34=0x%02x", raw2[22], raw2[34])
	}
}

func TestPlatformProfileSyncAndProbeSystem(t *testing.T) {
	root := t.TempDir()
	sys := filepath.Join(root, "sys")
	proc := filepath.Join(root, "proc")
	setupMinimalCPU(t, sys, proc)

	writeFixture(t, filepath.Join(sys, "class/dmi/id/sys_vendor"), "Dell Inc.\n")
	writeFixture(t, filepath.Join(sys, "class/dmi/id/product_name"), "Inspiron 5420\n")
	writeFixture(t, filepath.Join(sys, "firmware/acpi/platform_profile_choices"), "low-power balanced performance\n")
	ppPath := filepath.Join(sys, "firmware/acpi/platform_profile")
	writeFixture(t, ppPath, "balanced\n")

	b, err := NewLinuxBackendWithRoots(sys, proc, config.DefaultConfig().Fan)
	if err != nil {
		t.Fatal(err)
	}
	snap, _ := b.Snapshot()

	// Asking for "quiet" when choices are [low-power balanced performance] maps cleanly to "low-power"
	chosen, err := b.SetPlatformProfile("quiet")
	if err != nil {
		t.Fatal(err)
	}
	if chosen != "low-power" || strings.TrimSpace(readStringFile(ppPath)) != "low-power" {
		t.Fatalf("expected low-power fallback, got %q", chosen)
	}

	if err := b.Restore(snap); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(readStringFile(ppPath)); got != "balanced" {
		t.Fatalf("expected platform_profile restored to balanced, got %q", got)
	}

	rep := ProbeSystem(sys, proc)
	formatted := FormatProbeReport(rep)
	if !strings.Contains(formatted, "Dell Inc.") || !strings.Contains(formatted, "platform_profile") {
		t.Fatalf("unexpected probe report:\n%s", formatted)
	}
}
