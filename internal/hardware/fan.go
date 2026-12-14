package hardware

import (
	"fmt"
	"os"
	"strings"
	"time"
)

const (
	fanRefreshInterval = 2 * time.Second
)

type fanManager struct {
	activeBackend string // "ec", "tuxedo_io", "clevo_acpi", "hwmon", "thinkpad", "acpi", "clevo_ec", "platform", "none"
	directControl bool
	hint          string

	// Clevo / Tongfang hardware identity
	clevoConfirmedWMI bool
	clevoDMIMatch     bool
	clevoDetail       string

	// ACPI platform profile / vendor policy
	platformPath        string
	platformChoicesPath string
	platformChoices     []string
	platformWritable    bool
	lastPlatformProfile string
	asusPolicyPath      string
	asusPolicyWritable  bool
	lastAsusPolicy      string

	// Backends
	ec        *ecFanRuntime
	tuxedoIO  *tuxedoIODriver
	clevoACPI *clevoACPIDriver
	clevoEC   *clevoECDriver
	hwmons    []*hwmonFan
	thinkpad  *thinkPadFan
	acpiFans  []*acpiCoolingFan
}

func (b *LinuxBackend) discoverFans() {
	m := &fanManager{
		activeBackend: "none",
	}

	m.clevoConfirmedWMI, m.clevoDMIMatch, m.clevoDetail = detectClevoHardware(b.sysRoot)
	b.discoverPlatformProfile(m)
	b.discoverECFans(m)
	b.discoverTuxedoIO(m)
	b.discoverClevoACPI(m)
	b.discoverHwmonFans(m)
	b.discoverThinkPadFan(m)
	b.discoverACPICoolingFans(m)
	b.discoverClevoEC(m)

	b.selectFanBackend(m)
	b.fanMgr = m
}

func (b *LinuxBackend) discoverTuxedoIO(m *fanManager) {
	if !b.fanCfg.Enabled || b.fanCfg.Backend == "none" {
		return
	}
	// Only probe /dev/tuxedo_io & /dev/clevo_io when running against real /sys
	if b.sysRoot != "/sys" {
		return
	}
	drv, hint := discoverTuxedoIOWithOpener([]string{"/dev/tuxedo_io", "/dev/clevo_io"}, m.clevoConfirmedWMI || m.clevoDMIMatch, defaultTuxedoOpener)
	if drv != nil {
		m.tuxedoIO = drv
	} else if hint != "" && m.hint == "" {
		m.hint = hint
	}
}

func (b *LinuxBackend) discoverClevoACPI(m *fanManager) {
	if !b.fanCfg.Enabled || b.fanCfg.Backend == "none" {
		return
	}
	m.clevoACPI = discoverClevoACPI(b.sysRoot)
}

func (b *LinuxBackend) discoverClevoEC(m *fanManager) {
	if !b.fanCfg.Enabled || b.fanCfg.Backend == "none" {
		return
	}
	if b.sysRoot != "/sys" {
		return
	}
	forced := b.fanCfg.Backend == "clevo_ec"
	if !forced {
		if b.fanCfg.Backend != "" && b.fanCfg.Backend != "auto" {
			return
		}
		if !m.clevoConfirmedWMI {
			return
		}
		// Avoid touching /dev/port if a kernel module backend already handles fans
		if (m.tuxedoIO != nil && m.tuxedoIO.writable) || (m.clevoACPI != nil && m.clevoACPI.writable) {
			return
		}
		for _, h := range m.hwmons {
			if h.writable {
				return
			}
		}
	}

	var coretempC float64
	if b.tempPath != "" {
		if milli, err := readInt64File(b.tempPath); err == nil && milli > 0 {
			coretempC = float64(milli) / 1000.0
		}
	}

	drv, hint := discoverClevoECWithPorts(b.sysRoot, coretempC, m.clevoConfirmedWMI, forced, func() (portIO, error) {
		return openDevPort("/dev/port")
	})
	if drv != nil {
		m.clevoEC = drv
	} else if hint != "" && m.hint == "" {
		m.hint = hint
	}
}

func (b *LinuxBackend) selectFanBackend(m *fanManager) {
	if !b.fanCfg.Enabled || b.fanCfg.Backend == "none" {
		m.activeBackend = "none"
		m.directControl = false
		return
	}

	hasWritableHwmon := false
	for _, h := range m.hwmons {
		if h.writable {
			hasWritableHwmon = true
			break
		}
	}
	hasWritableACPI := false
	for _, a := range m.acpiFans {
		if a.writable {
			hasWritableACPI = true
			break
		}
	}
	hasWritableEC := m.ec != nil && m.ec.writable
	hasWritableTuxedo := m.tuxedoIO != nil && m.tuxedoIO.writable
	hasWritableClevoACPI := m.clevoACPI != nil && m.clevoACPI.writable
	hasWritableClevoEC := m.clevoEC != nil && m.clevoEC.writable
	hasWritableTP := m.thinkpad != nil && m.thinkpad.writable
	hasWritablePlatform := (m.platformPath != "" && m.platformWritable) || (m.asusPolicyPath != "" && m.asusPolicyWritable)

	pick := func(name string) bool {
		switch name {
		case "ec":
			if hasWritableEC {
				m.activeBackend = "ec"
				m.directControl = true
				return true
			}
		case "tuxedo_io":
			if hasWritableTuxedo {
				m.activeBackend = "tuxedo_io"
				m.directControl = true
				return true
			}
		case "clevo_acpi":
			if hasWritableClevoACPI {
				m.activeBackend = "clevo_acpi"
				m.directControl = true
				return true
			}
		case "hwmon":
			if hasWritableHwmon {
				m.activeBackend = "hwmon"
				m.directControl = true
				return true
			}
		case "thinkpad":
			if hasWritableTP {
				m.activeBackend = "thinkpad"
				m.directControl = true
				return true
			}
		case "acpi":
			if hasWritableACPI {
				m.activeBackend = "acpi"
				m.directControl = true
				return true
			}
		case "clevo_ec":
			if hasWritableClevoEC {
				m.activeBackend = "clevo_ec"
				m.directControl = true
				return true
			}
		case "platform":
			if hasWritablePlatform {
				m.activeBackend = "platform"
				m.directControl = false
				return true
			}
		}
		return false
	}

	if b.fanCfg.Backend != "" && b.fanCfg.Backend != "auto" {
		if !pick(b.fanCfg.Backend) && m.hint == "" {
			m.hint = fmt.Sprintf("Requested fan backend %q unavailable or not writable; run 'sudo quietclock probe'", b.fanCfg.Backend)
		}
	} else {
		for _, cand := range []string{"ec", "tuxedo_io", "clevo_acpi", "hwmon", "thinkpad", "acpi", "clevo_ec", "platform"} {
			if pick(cand) {
				break
			}
		}
	}

	if !m.directControl && m.hint == "" {
		switch {
		case m.clevoConfirmedWMI || m.clevoDMIMatch:
			m.hint = "Clevo chassis detected; run 'sudo quietclock probe' or install 'tuxedo-drivers-dkms'"
		case m.thinkpad != nil && !m.thinkpad.hasCommands:
			m.hint = "ThinkPad fan readable; enable write control via 'options thinkpad_acpi fan_control=1'"
		case m.activeBackend == "platform":
			m.hint = "EC locks raw PWM; using ACPI platform_profile policy (run 'quietclock probe' to unlock EC)"
		default:
			m.hint = "EC hides fan sensors; run 'sudo quietclock probe' for unlock/NBFC options"
		}
	}
}

func (b *LinuxBackend) readFanTelemetry() ([]FanReading, float64, FanControlInfo) {
	m := b.fanMgr
	if m == nil {
		return nil, 0, FanControlInfo{Backend: "none"}
	}

	var fans []FanReading
	var gpuTempC float64
	now := time.Now()

	// 1. EC (NBFC) fans
	if m.ec != nil && m.ec.readable {
		for _, f := range m.ec.cfg.Fans {
			words := f.ReadWords || m.ec.cfg.ReadWriteWords
			rawVal, err := ecReadVal(m.ec.ioPath, f.ReadRegister, words)
			pct := -1.0
			if err == nil {
				pct = ecValToPct(f, rawVal)
			}
			fans = append(fans, FanReading{
				Name:         f.Name,
				Source:       "ec",
				RPM:          -1,
				SpeedPct:     pct,
				Controllable: m.ec.writable,
				ManualMode:   m.ec.manual,
			})
		}
	}

	// 2. tuxedo_io (Clevo/Uniwill WMI ioctls)
	if m.tuxedoIO != nil {
		tFans, gTemp := m.tuxedoIO.readFans()
		fans = append(fans, tFans...)
		if gTemp > gpuTempC {
			gpuTempC = gTemp
		}
	}

	// 3. clevo_acpi sysfs fans
	if m.clevoACPI != nil {
		fans = append(fans, m.clevoACPI.readFans()...)
	}

	// 4. hwmon fans & PWMs
	for _, h := range m.hwmons {
		rpm := -1
		if h.rpmPath != "" {
			if v, err := readInt64File(h.rpmPath); err == nil && v >= 0 {
				rpm = int(v)
			}
		}
		pct := -1.0
		if h.pwmPath != "" && h.pwmMax > 0 {
			if v, err := readInt64File(h.pwmPath); err == nil && v >= 0 {
				pct = clampF(float64(v)/float64(h.pwmMax)*100.0, 0, 100)
			}
		}
		manual := h.manualActive
		if h.enablePath != "" {
			if en := strings.TrimSpace(readStringFile(h.enablePath)); en == "1" {
				manual = true
			}
		}
		if rpm >= 0 || pct >= 0 {
			fans = append(fans, FanReading{
				Name:         h.name,
				Source:       "hwmon",
				RPM:          rpm,
				SpeedPct:     pct,
				Controllable: h.writable,
				ManualMode:   manual,
			})
		}
	}

	// 5. ThinkPad ACPI fan
	if m.thinkpad != nil {
		if rpm, pct, manual, ok := parseThinkPadFan(m.thinkpad.path); ok {
			fans = append(fans, FanReading{
				Name:         "ThinkPad Fan",
				Source:       "thinkpad",
				RPM:          rpm,
				SpeedPct:     pct,
				Controllable: m.thinkpad.writable,
				ManualMode:   manual || m.thinkpad.manualActive,
			})
		}
	}

	// 6. ACPI cooling device fans
	for _, a := range m.acpiFans {
		cur, err := readInt64File(a.curPath)
		pct := -1.0
		if err == nil && a.maxState > 0 {
			pct = clampF(float64(cur)/float64(a.maxState)*100.0, 0, 100)
		}
		fans = append(fans, FanReading{
			Name:         a.name,
			Source:       "acpi",
			RPM:          -1,
			SpeedPct:     pct,
			Controllable: a.writable,
			ManualMode:   a.manualActive,
		})
	}

	// 7. Zero-DKMS Clevo EC port I/O fans (only when active)
	if m.clevoEC != nil {
		cFans, gTemp := m.clevoEC.readFans(now)
		fans = append(fans, cFans...)
		if gTemp > gpuTempC {
			gpuTempC = gTemp
		}
	}

	curProfile := ""
	platformAvail := m.platformPath != "" || m.asusPolicyPath != ""
	choices := append([]string(nil), m.platformChoices...)

	if m.platformPath != "" {
		curProfile = strings.TrimSpace(readStringFile(m.platformPath))
	} else if m.asusPolicyPath != "" {
		switch strings.TrimSpace(readStringFile(m.asusPolicyPath)) {
		case "2":
			curProfile = "quiet"
		case "0":
			curProfile = "balanced"
		case "1":
			curProfile = "performance"
		}
	} else if m.tuxedoIO != nil && m.tuxedoIO.writable && m.tuxedoIO.isClevo {
		platformAvail = true
		curProfile = m.tuxedoIO.lastProfile
		choices = []string{"low-power", "quiet", "balanced", "performance"}
	}

	info := FanControlInfo{
		Backend:                m.activeBackend,
		DirectControl:          m.directControl,
		FanCount:               len(fans),
		PlatformProfileAvail:   platformAvail,
		PlatformProfile:        curProfile,
		PlatformProfileChoices: choices,
		Hint:                   m.hint,
	}
	return fans, gpuTempC, info
}

// SetFanSpeed sets the active direct fan controller to pct% (0..100).
// If no direct fan backend is available, it is a no-op returning nil.
func (b *LinuxBackend) SetFanSpeed(pct float64) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	m := b.fanMgr
	if m == nil || !m.directControl {
		return nil
	}
	pct = clampF(pct, 0, 100)
	now := time.Now()

	switch m.activeBackend {
	case "ec":
		return b.setECFanSpeedLocked(m.ec, pct, now)
	case "tuxedo_io":
		return m.tuxedoIO.setSpeed(pct, now)
	case "clevo_acpi":
		return m.clevoACPI.setSpeed(pct, now)
	case "hwmon":
		return b.setHwmonFanSpeedLocked(m.hwmons, pct, now)
	case "thinkpad":
		return b.setThinkPadFanSpeedLocked(m.thinkpad, pct, now)
	case "acpi":
		return b.setACPICoolingSpeedLocked(m.acpiFans, pct, now)
	case "clevo_ec":
		return m.clevoEC.setSpeed(pct, now)
	default:
		return nil
	}
}

// SetFanAuto returns direct fan control back to BIOS/EC automatic mode.
func (b *LinuxBackend) SetFanAuto() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	m := b.fanMgr
	if m == nil {
		return nil
	}
	var firstErr error
	switch m.activeBackend {
	case "ec":
		if err := b.resetECFansLocked(m.ec); err != nil {
			firstErr = err
		}
	case "tuxedo_io":
		if m.tuxedoIO != nil {
			firstErr = m.tuxedoIO.setAuto()
		}
	case "clevo_acpi":
		if m.clevoACPI != nil {
			firstErr = m.clevoACPI.setAuto()
		}
	case "hwmon":
		for _, h := range m.hwmons {
			if !h.writable || !h.manualActive {
				continue
			}
			if h.enablePath != "" {
				if err := os.WriteFile(h.enablePath, []byte("2"), 0o644); err != nil && firstErr == nil {
					firstErr = err
				}
			}
			h.manualActive = false
			h.lastPWM = -1
		}
	case "thinkpad":
		if m.thinkpad != nil && m.thinkpad.writable && m.thinkpad.manualActive {
			if err := os.WriteFile(m.thinkpad.path, []byte("level auto"), 0o644); err != nil {
				firstErr = err
			}
			m.thinkpad.manualActive = false
			m.thinkpad.lastLevel = "auto"
		}
	case "acpi":
		for _, a := range m.acpiFans {
			if !a.writable || !a.manualActive {
				continue
			}
			if err := os.WriteFile(a.curPath, []byte("0"), 0o644); err != nil && firstErr == nil {
				firstErr = err
			}
			a.manualActive = false
			a.lastState = -1
		}
	case "clevo_ec":
		if m.clevoEC != nil {
			firstErr = m.clevoEC.setAuto()
		}
	}
	return firstErr
}
