package hardware

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetectClevoHardware(t *testing.T) {
	t.Run("WMI UUID confirmed plus MEDION Deputy P60 DMI", func(t *testing.T) {
		sysRoot := t.TempDir()
		dmiDir := filepath.Join(sysRoot, "class", "dmi", "id")
		if err := os.MkdirAll(dmiDir, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dmiDir, "sys_vendor"), []byte("MEDION\n"), 0o644)
		_ = os.WriteFile(filepath.Join(dmiDir, "product_name"), []byte("Deputy P60\n"), 0o644)
		_ = os.WriteFile(filepath.Join(dmiDir, "board_vendor"), []byte("CLEVO\n"), 0o644)

		wmiDir := filepath.Join(sysRoot, "bus", "wmi", "devices", clevoWMIMethodGUID)
		if err := os.MkdirAll(wmiDir, 0o755); err != nil {
			t.Fatal(err)
		}

		confirmedWMI, dmiMatch, detail := detectClevoHardware(sysRoot)
		if !confirmedWMI || !dmiMatch {
			t.Fatalf("expected confirmedWMI=true dmiMatch=true, got wmi=%v dmi=%v detail=%q", confirmedWMI, dmiMatch, detail)
		}
	})

	t.Run("Non-Clevo system", func(t *testing.T) {
		sysRoot := t.TempDir()
		dmiDir := filepath.Join(sysRoot, "class", "dmi", "id")
		if err := os.MkdirAll(dmiDir, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dmiDir, "sys_vendor"), []byte("LENOVO\n"), 0o644)
		_ = os.WriteFile(filepath.Join(dmiDir, "product_name"), []byte("ThinkPad T14\n"), 0o644)

		confirmedWMI, dmiMatch, _ := detectClevoHardware(sysRoot)
		if confirmedWMI || dmiMatch {
			t.Fatalf("expected non-Clevo to return false/false, got wmi=%v dmi=%v", confirmedWMI, dmiMatch)
		}
	})
}

type fakePortIO struct {
	regs       map[byte]byte
	outData    []byte
	cmdPending bool
	writeFan   bool
	fanArgs    []byte
	writes     [][2]byte // (port byte-low, val) for verification
}

func newFakePortIO(regs map[byte]byte) *fakePortIO {
	cp := make(map[byte]byte, len(regs))
	for k, v := range regs {
		cp[k] = v
	}
	return &fakePortIO{regs: cp}
}

func (f *fakePortIO) inb(port uint16) (byte, error) {
	switch port {
	case 0x66:
		if len(f.outData) > 0 {
			return 0x01, nil // OBF=1, IBF=0
		}
		return 0x00, nil // OBF=0, IBF=0
	case 0x62:
		if len(f.outData) > 0 {
			v := f.outData[0]
			f.outData = f.outData[1:]
			return v, nil
		}
		return 0x00, nil
	default:
		return 0, errors.New("unexpected port read")
	}
}

func (f *fakePortIO) outb(port uint16, val byte) error {
	switch port {
	case 0x66:
		f.writes = append(f.writes, [2]byte{0x66, val})
		switch val {
		case 0x80:
			f.cmdPending = true
			f.writeFan = false
		case 0x99:
			f.writeFan = true
			f.cmdPending = false
			f.fanArgs = nil
		default:
			f.cmdPending = false
			f.writeFan = false
		}
	case 0x62:
		f.writes = append(f.writes, [2]byte{0x62, val})
		if f.cmdPending {
			f.cmdPending = false
			f.outData = append(f.outData, f.regs[val])
		} else if f.writeFan {
			f.fanArgs = append(f.fanArgs, val)
			if len(f.fanArgs) >= 2 {
				f.writeFan = false
			}
		}
	default:
		return errors.New("unexpected port write")
	}
	return nil
}

func (f *fakePortIO) close() error { return nil }

func TestClevoECDriverSafetyAndDualFanIO(t *testing.T) {
	sysRoot := t.TempDir()
	baseRegs := map[byte]byte{
		0x07: 45,   // CPU temp 45C
		0xCD: 58,   // GPU temp 58C
		0xCE: 128,  // ~50% duty
		0xD0: 0x03, // Fan 1 RPM raw hi (1000 -> ~2156 RPM)
		0xD1: 0xE8, // Fan 1 RPM raw lo
		0xD2: 0x04, // Fan 2 RPM raw hi (1024 -> ~2105 RPM)
		0xD3: 0x00, // Fan 2 RPM raw lo
	}

	t.Run("Rejected without confirmed WMI unless forced", func(t *testing.T) {
		fp := newFakePortIO(baseRegs)
		drv, _ := discoverClevoECWithPorts(sysRoot, 45.0, false, false, func() (portIO, error) { return fp, nil })
		if drv != nil {
			t.Fatalf("expected clevo_ec discovery to be refused when WMI is unconfirmed and not forced")
		}
	})

	t.Run("Rejected when EC reg 0x07 mismatches coretemp", func(t *testing.T) {
		badRegs := newFakePortIO(baseRegs)
		badRegs.regs[0x07] = 120 // Bogus vs 43C coretemp
		drv, reason := discoverClevoECWithPorts(sysRoot, 43.0, true, false, func() (portIO, error) { return badRegs, nil })
		if drv != nil {
			t.Fatalf("expected clevo_ec discovery to fail temperature sanity check, reason=%s", reason)
		}
	})

	t.Run("Reads CPU+GPU fans and GPUTempC, writes cmd 0x99 and auto restore", func(t *testing.T) {
		fp := newFakePortIO(baseRegs)
		drv, reason := discoverClevoECWithPorts(sysRoot, 43.0, true, false, func() (portIO, error) { return fp, nil })
		if drv == nil {
			t.Fatalf("expected clevo_ec driver to initialize cleanly, got nil (%s)", reason)
		}

		b := &LinuxBackend{
			sysRoot: sysRoot,
			fanMgr: &fanManager{
				activeBackend: "clevo_ec",
				directControl: true,
				clevoEC:       drv,
			},
		}

		fans, gpuTemp, info := b.readFanTelemetry()
		if !info.DirectControl || info.Backend != "clevo_ec" {
			t.Fatalf("expected clevo_ec DirectControl=true, got %+v", info)
		}
		if gpuTemp != 58.0 {
			t.Fatalf("expected GPUTempC=58.0 from EC reg 0xCD, got %.1f", gpuTemp)
		}
		if len(fans) < 2 {
			t.Fatalf("expected 2 fans (CPU + GPU), got %+v", fans)
		}
		if fans[0].RPM < 2000 || fans[1].RPM < 2000 {
			t.Fatalf("expected positive RPMs on CPU & GPU fans, got %+v", fans)
		}

		// Clear write log, then test SetFanSpeed(60)
		fp.writes = nil
		if err := b.SetFanSpeed(60); err != nil {
			t.Fatalf("SetFanSpeed(60) failed: %v", err)
		}
		sawFan1, sawFan2 := false, false
		for i := 0; i+2 < len(fp.writes); i++ {
			if fp.writes[i] == [2]byte{0x66, 0x99} && fp.writes[i+1][0] == 0x62 && fp.writes[i+2][0] == 0x62 {
				if fp.writes[i+1][1] == 0x01 && fp.writes[i+2][1] > 100 {
					sawFan1 = true
				}
				if fp.writes[i+1][1] == 0x02 && fp.writes[i+2][1] > 100 {
					sawFan2 = true
				}
			}
		}
		if !sawFan1 || !sawFan2 {
			t.Fatalf("expected 0x99 dual-fan writes (0x01 and 0x02), writes=%v", fp.writes)
		}

		// 5% (<= 5%) maps to 0 (silent off), while 10% (5% < pct < 25%) maps to stall-free 25% floor (raw 64)
		fp.writes = nil
		if err := b.SetFanSpeed(5); err != nil {
			t.Fatalf("SetFanSpeed(5) failed: %v", err)
		}
		var duty5 byte = 255
		for i := 0; i+2 < len(fp.writes); i++ {
			if fp.writes[i] == [2]byte{0x66, 0x99} && fp.writes[i+1] == [2]byte{0x62, 0x01} {
				duty5 = fp.writes[i+2][1]
			}
		}
		if duty5 != 0 {
			t.Fatalf("expected 5%% fan request to map to 0x00 (silent off), got %d", duty5)
		}

		fp.writes = nil
		if err := b.SetFanSpeed(10); err != nil {
			t.Fatalf("SetFanSpeed(10) failed: %v", err)
		}
		var duty10 byte
		for i := 0; i+2 < len(fp.writes); i++ {
			if fp.writes[i] == [2]byte{0x66, 0x99} && fp.writes[i+1] == [2]byte{0x62, 0x01} {
				duty10 = fp.writes[i+2][1]
			}
		}
		if duty10 < 60 {
			t.Fatalf("expected stall-free floor >= 60 (raw 64 = 25%%) for 10%% fan request, got %d", duty10)
		}

		// SetFanAuto restores automatic mode via 0x99 0xFF 0x01/0x02
		fp.writes = nil
		if err := b.SetFanAuto(); err != nil {
			t.Fatalf("SetFanAuto failed: %v", err)
		}
		sawAuto1, sawAuto2 := false, false
		for i := 0; i+2 < len(fp.writes); i++ {
			if fp.writes[i] == [2]byte{0x66, 0x99} && fp.writes[i+1] == [2]byte{0x62, 0xFF} {
				if fp.writes[i+2][1] == 0x01 {
					sawAuto1 = true
				}
				if fp.writes[i+2][1] == 0x02 {
					sawAuto2 = true
				}
			}
		}
		if !sawAuto1 || !sawAuto2 {
			t.Fatalf("expected 0x99 0xFF 0x01/0x02 auto restore commands, writes=%v", fp.writes)
		}
	})
}

func TestTuxedoIODriverClevoAndUniwill(t *testing.T) {
	t.Run("Clevo ioctl ABI, packed fan speed, auto 0x0F, and ODM profile", func(t *testing.T) {
		fakeDev := filepath.Join(t.TempDir(), "tuxedo_io")
		if err := os.WriteFile(fakeDev, nil, 0o644); err != nil {
			t.Fatal(err)
		}

		var autoArg int32
		var speedArg int32
		var profileArg int32 = -1

		opener := func(path string) (ioctlFunc, func() error, error) {
			if path != fakeDev {
				return nil, nil, errors.New("not found")
			}
			fn := func(req uint, arg *int32) error {
				switch req {
				case ioctlRHWCheckCL:
					*arg = 1
				case ioctlRHWCheckUW:
					*arg = 0
				case ioctlRCLFanInfo1:
					// duty raw = 128 (~50%), remote temp = 52C
					*arg = (52 << 16) | 128
				case ioctlRCLFanInfo2:
					// duty raw = 153 (~60%), gpu temp = 64C
					*arg = (64 << 16) | 153
				case ioctlRCLFanInfo3:
					*arg = 0
				case ioctlWCLFanSpeed:
					speedArg = *arg
				case ioctlWCLFanAuto:
					autoArg = *arg
				case ioctlWCLPerfProfile:
					profileArg = *arg
				}
				return nil
			}
			return fn, func() error { return nil }, nil
		}

		drv, reason := discoverTuxedoIOWithOpener([]string{fakeDev}, true, opener)
		if drv == nil {
			t.Fatalf("expected Clevo tuxedo_io driver, got nil (%s)", reason)
		}

		b := &LinuxBackend{
			sysRoot: t.TempDir(),
			fanMgr: &fanManager{
				activeBackend: "tuxedo_io",
				directControl: true,
				tuxedoIO:      drv,
			},
		}

		fans, gpuTemp, info := b.readFanTelemetry()
		if !info.DirectControl || len(fans) < 2 || gpuTemp != 64 {
			t.Fatalf("expected >=2 fans and gpuTemp=64 from tuxedo_io Clevo, got info=%+v gpu=%.1f fans=%+v", info, gpuTemp, fans)
		}

		if err := b.SetFanSpeed(50); err != nil {
			t.Fatalf("SetFanSpeed failed: %v", err)
		}
		if (speedArg&0xFF) == 0 || ((speedArg>>8)&0xFF) == 0 {
			t.Fatalf("expected packed dual-fan non-zero duties in W_CL_FANSPEED, got 0x%x", speedArg)
		}

		if err := b.SetFanAuto(); err != nil {
			t.Fatalf("SetFanAuto failed: %v", err)
		}
		if autoArg != 0x0F {
			t.Fatalf("expected W_CL_FANAUTO arg 0x0F (bitmask for all 4 fans), got 0x%x", autoArg)
		}

		if _, err := b.SetPlatformProfile("quiet"); err != nil {
			t.Fatalf("SetPlatformProfile quiet failed: %v", err)
		}
		if profileArg != 0 {
			t.Fatalf("expected tuxedo_io quiet ODM profile arg 0, got %d", profileArg)
		}

		if _, err := b.SetPlatformProfile("low-power"); err != nil {
			t.Fatalf("SetPlatformProfile low-power failed: %v", err)
		}
		if profileArg != 1 {
			t.Fatalf("expected tuxedo_io low-power ODM profile arg 1 (power_saving), got %d", profileArg)
		}
	})

	t.Run("Uniwill ioctl ABI reads two fans + temp and restores auto", func(t *testing.T) {
		fakeDev := filepath.Join(t.TempDir(), "tuxedo_io")
		if err := os.WriteFile(fakeDev, nil, 0o644); err != nil {
			t.Fatal(err)
		}

		var uwMode int32
		var uwSpeed1, uwSpeed2 int32
		var uwAuto int32

		opener := func(path string) (ioctlFunc, func() error, error) {
			if path != fakeDev {
				return nil, nil, errors.New("not found")
			}
			fn := func(req uint, arg *int32) error {
				switch req {
				case ioctlRHWCheckCL:
					*arg = 0
				case ioctlRHWCheckUW:
					*arg = 1
				case ioctlRUWFanSpeed:
					*arg = 42
				case ioctlRUWFanSpeed2:
					*arg = 55
				case ioctlRUWFanTemp:
					*arg = 48
				case ioctlRUWFanTemp2:
					*arg = 61
				case ioctlWUWMode:
					uwMode = *arg
				case ioctlWUWFanSpeed:
					uwSpeed1 = *arg
				case ioctlWUWFanSpeed2:
					uwSpeed2 = *arg
				case ioctlWUWFanAuto:
					uwAuto = 1
				}
				return nil
			}
			return fn, func() error { return nil }, nil
		}

		drv, reason := discoverTuxedoIOWithOpener([]string{fakeDev}, true, opener)
		if drv == nil {
			t.Fatalf("expected Uniwill tuxedo_io driver, got nil (%s)", reason)
		}

		b := &LinuxBackend{
			sysRoot: t.TempDir(),
			fanMgr: &fanManager{
				activeBackend: "tuxedo_io",
				directControl: true,
				tuxedoIO:      drv,
			},
		}

		fans, gpuTemp, _ := b.readFanTelemetry()
		if len(fans) < 2 || gpuTemp != 61 {
			t.Fatalf("expected 2 Uniwill fans and gpuTemp=61, got fans=%+v gpu=%.1f", fans, gpuTemp)
		}
		if err := b.SetFanSpeed(75); err != nil {
			t.Fatalf("SetFanSpeed Uniwill failed: %v", err)
		}
		if uwMode != 0x40 || uwSpeed1 == 0 || uwSpeed2 == 0 {
			t.Fatalf("expected Uniwill mode=0x40 and both fan speeds written, got mode=0x%x s1=%d s2=%d", uwMode, uwSpeed1, uwSpeed2)
		}
		if err := b.SetFanAuto(); err != nil {
			t.Fatalf("SetFanAuto Uniwill failed: %v", err)
		}
		if uwAuto != 1 {
			t.Fatalf("expected Uniwill fan auto ioctl invoked, got %d", uwAuto)
		}
	})
}

func TestClevoACPIDriver(t *testing.T) {
	sysRoot := t.TempDir()
	devDir := filepath.Join(sysRoot, "class", "leds", "clevo-acpi::kbd_backlight", "device")
	if err := os.MkdirAll(devDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fan1Path := filepath.Join(devDir, "fan1_manual_duty")
	fan2Path := filepath.Join(devDir, "fan2_manual_duty")
	relPath := filepath.Join(devDir, "fan_release")
	wdPath := filepath.Join(devDir, "fan_watchdog_timeout_ms")

	_ = os.WriteFile(fan1Path, []byte("45\n"), 0o644)
	_ = os.WriteFile(fan2Path, []byte("45\n"), 0o644)
	_ = os.WriteFile(relPath, []byte("0\n"), 0o644)
	_ = os.WriteFile(wdPath, []byte("0\n"), 0o644)

	drv := discoverClevoACPI(sysRoot)
	if drv == nil {
		t.Fatalf("expected discoverClevoACPI to detect fake clevo-acpi sysfs node")
	}

	b := &LinuxBackend{
		sysRoot: sysRoot,
		fanMgr: &fanManager{
			activeBackend: "clevo_acpi",
			directControl: true,
			clevoACPI:     drv,
		},
	}
	fans, _, info := b.readFanTelemetry()
	if !info.DirectControl || len(fans) != 2 || fans[0].Name != "CPU Fan" || fans[1].Name != "GPU Fan" || fans[0].SpeedPct != 45 || fans[1].SpeedPct != 45 {
		t.Fatalf("expected clevo_acpi telemetry DirectControl=true and 2 fans at 45%%, got info=%+v fans=%+v", info, fans)
	}
	if err := b.SetFanSpeed(70); err != nil {
		t.Fatalf("clevo_acpi SetFanSpeed failed: %v", err)
	}
	for _, p := range []string{fan1Path, fan2Path} {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(raw)) != "70" {
			t.Fatalf("expected %s to contain \"70\", got %q", filepath.Base(p), string(raw))
		}
	}
	wdRaw, err := os.ReadFile(wdPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(wdRaw)) != "15000" {
		t.Fatalf("expected fan_watchdog_timeout_ms to be \"15000\", got %q", string(wdRaw))
	}

	if err := b.SetFanAuto(); err != nil {
		t.Fatalf("clevo_acpi SetFanAuto failed: %v", err)
	}
	relRaw, err := os.ReadFile(relPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(relRaw)) != "1" {
		t.Fatalf("expected fan_release to contain \"1\", got %q", string(relRaw))
	}
}

func TestProbeSystemMedionDeputyP60Clevo(t *testing.T) {
	sysRoot := t.TempDir()
	procRoot := t.TempDir()

	dmiDir := filepath.Join(sysRoot, "class", "dmi", "id")
	if err := os.MkdirAll(dmiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dmiDir, "sys_vendor"), []byte("MEDION\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dmiDir, "product_name"), []byte("Deputy P60\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dmiDir, "bios_version"), []byte("1.07.04RME5_00019\n"), 0o644)

	// Fake Clevo WMI GUID
	if err := os.MkdirAll(filepath.Join(sysRoot, "bus", "wmi", "devices", clevoWMIMethodGUID), 0o755); err != nil {
		t.Fatal(err)
	}

	// Fake coretemp sensor
	hwmonDir := filepath.Join(sysRoot, "class", "hwmon", "hwmon0")
	if err := os.MkdirAll(hwmonDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(hwmonDir, "name"), []byte("coretemp\n"), 0o444)
	_ = os.WriteFile(filepath.Join(hwmonDir, "temp1_label"), []byte("Package id 0\n"), 0o444)
	_ = os.WriteFile(filepath.Join(hwmonDir, "temp1_input"), []byte("43000\n"), 0o444)

	// Minimal procfs cpuinfo & modules
	_ = os.WriteFile(filepath.Join(procRoot, "cpuinfo"), []byte("model name\t: 12th Gen Intel(R) Core(TM) i5-12450H\n"), 0o444)
	_ = os.WriteFile(filepath.Join(procRoot, "modules"), []byte("coretemp 20480 0 - Live 0x0\n"), 0o444)

	report := ProbeSystem(sysRoot, procRoot)
	if !report.ClevoDetected {
		t.Fatalf("expected ClevoDetected=true on MEDION Deputy P60 + WMI GUID fixture, got false")
	}

	formatted := FormatProbeReport(report)
	for _, want := range []string{"Clevo / Tongfang compatible", "tuxedo_io", "clevo_acpi", "/dev/port"} {
		if !strings.Contains(formatted, want) {
			t.Fatalf("expected formatted probe report to contain %q:\n%s", want, formatted)
		}
	}

	recs := strings.Join(report.Recommendations, "\n")
	if !report.DirectControl {
		if !strings.Contains(recs, "clevo_ec") || !strings.Contains(recs, "tuxedo-drivers-dkms") {
			t.Fatalf("expected Clevo recommendations to mention clevo_ec and tuxedo-drivers-dkms, got:\n%s", recs)
		}
		if strings.Contains(recs, "quietclock fan import-nbfc") {
			t.Fatalf("expected generic nbfc-linux advice to be suppressed on Clevo laptops, got:\n%s", recs)
		}
	}
}
