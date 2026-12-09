package hardware

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Masturbain/quietclock/internal/config"
)

const (
	fanRefreshInterval = 2 * time.Second
)

// FanSnapshot captures pre-existing fan/platform state for safe restoration.
type FanSnapshot struct {
	HasPlatformProfile  bool
	PlatformProfile     string
	AsusPolicyPath      string
	AsusPolicyVal       string
	HwmonEnables        map[string]string
	HwmonPWMs           map[string]string
	HasThinkPad         bool
	ThinkPadLevel       string
	ACPICoolStates      map[string]int64
	ECNeedsReset        bool
	TuxedoNeedsReset    bool
	ClevoACPINeedsReset bool
	ClevoECNeedsReset   bool
}

type hwmonFan struct {
	id           int
	chip         string
	name         string
	rpmPath      string
	pwmPath      string
	enablePath   string
	pwmMax       int
	writable     bool
	manualActive bool
	lastPWM      int
	lastWriteAt  time.Time
}

type thinkPadFan struct {
	path         string
	hasCommands  bool
	writable     bool
	manualActive bool
	lastLevel    string
	lastWriteAt  time.Time
}

type acpiCoolingFan struct {
	name         string
	cType        string
	curPath      string
	maxState     int64
	writable     bool
	manualActive bool
	lastState    int64
	lastWriteAt  time.Time
}

type ecFanRuntime struct {
	cfg      config.ECConfig
	ioPath   string
	readable bool
	writable bool
	initDone bool
	manual   bool
	lastVals []int
	lastAt   time.Time
}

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

var gpuHwmonDrivers = map[string]bool{
	"amdgpu":  true,
	"nouveau": true,
	"radeon":  true,
	"nvidia":  true,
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

func (b *LinuxBackend) discoverPlatformProfile(m *fanManager) {
	// 1. Legacy/standard ACPI aggregate interface
	legacyProfile := filepath.Join(b.sysRoot, "firmware", "acpi", "platform_profile")
	legacyChoices := filepath.Join(b.sysRoot, "firmware", "acpi", "platform_profile_choices")
	if _, err := os.Stat(legacyProfile); err == nil {
		m.platformPath = legacyProfile
		m.platformChoicesPath = legacyChoices
		m.platformChoices = strings.Fields(readStringFile(legacyChoices))
		m.platformWritable = isWritable(legacyProfile)
		m.lastPlatformProfile = strings.TrimSpace(readStringFile(legacyProfile))
		return
	}

	// 2. Linux 6.13+ class interface: /sys/class/platform-profile/platform-profile-*/profile
	classMatches, _ := filepath.Glob(filepath.Join(b.sysRoot, "class", "platform-profile", "platform-profile-*"))
	sort.Strings(classMatches)
	for _, dir := range classMatches {
		profPath := filepath.Join(dir, "profile")
		choicesPath := filepath.Join(dir, "choices")
		if _, err := os.Stat(profPath); err == nil {
			m.platformPath = profPath
			m.platformChoicesPath = choicesPath
			m.platformChoices = strings.Fields(readStringFile(choicesPath))
			m.platformWritable = isWritable(profPath)
			m.lastPlatformProfile = strings.TrimSpace(readStringFile(profPath))
			return
		}
	}

	// 3. ASUS WMI throttle_thermal_policy fallback (0=normal, 1=overboost, 2=silent)
	asusPath := filepath.Join(b.sysRoot, "devices", "platform", "asus-nb-wmi", "throttle_thermal_policy")
	if _, err := os.Stat(asusPath); err == nil {
		m.asusPolicyPath = asusPath
		m.asusPolicyWritable = isWritable(asusPath)
		m.lastAsusPolicy = strings.TrimSpace(readStringFile(asusPath))
		m.platformChoices = []string{"quiet", "balanced", "performance"}
	}
}

func (b *LinuxBackend) discoverECFans(m *fanManager) {
	if !b.fanCfg.Enabled {
		return
	}
	wantEC := b.fanCfg.Backend == "ec" ||
		(b.fanCfg.Backend == "auto" && (b.fanCfg.EC.Enabled || b.fanCfg.NBFCConfig != ""))
	if !wantEC {
		return
	}

	ecCfg := b.fanCfg.EC
	if b.fanCfg.NBFCConfig != "" {
		imported, _, err := config.ImportNBFCJSON(b.fanCfg.NBFCConfig)
		if err != nil {
			m.hint = fmt.Sprintf("EC/NBFC config error: %v", err)
			return
		}
		if ecCfg.IOPath != "" && ecCfg.IOPath != config.DefaultECIOPath {
			imported.IOPath = ecCfg.IOPath
		}
		ecCfg = imported
	}

	if len(ecCfg.Fans) == 0 {
		m.hint = "EC backend enabled but no fans configured; run 'quietclock fan import-nbfc <file.json>'"
		return
	}

	ioPath := ecCfg.IOPath
	if ioPath == "" {
		ioPath = config.DefaultECIOPath
	}
	if _, err := os.Stat(ioPath); err != nil {
		if ioPath == config.DefaultECIOPath {
			if _, errAlt := os.Stat("/dev/ec"); errAlt == nil {
				ioPath = "/dev/ec"
			} else {
				m.hint = fmt.Sprintf("EC IO path %s unavailable; load 'sudo modprobe ec_sys write_support=1'", ioPath)
				return
			}
		} else {
			m.hint = fmt.Sprintf("EC IO path %s unavailable: %v", ioPath, err)
			return
		}
	}

	readable := false
	if f, err := os.OpenFile(ioPath, os.O_RDONLY, 0); err == nil {
		readable = true
		_ = f.Close()
	}
	writable := isWritable(ioPath)

	m.ec = &ecFanRuntime{
		cfg:      ecCfg,
		ioPath:   ioPath,
		readable: readable,
		writable: writable,
		lastVals: make([]int, len(ecCfg.Fans)),
	}
	for i := range m.ec.lastVals {
		m.ec.lastVals[i] = -1
	}
}

func (b *LinuxBackend) discoverHwmonFans(m *fanManager) {
	hwmonBase := filepath.Join(b.sysRoot, "class", "hwmon")
	entries, err := os.ReadDir(hwmonBase)
	if err != nil {
		return
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	for _, e := range entries {
		dir := filepath.Join(hwmonBase, e.Name())
		chip := strings.TrimSpace(readStringFile(filepath.Join(dir, "name")))
		if gpuHwmonDrivers[strings.ToLower(chip)] {
			continue
		}

		idxSet := make(map[int]bool)
		fanInputs, _ := filepath.Glob(filepath.Join(dir, "fan*_input"))
		for _, p := range fanInputs {
			base := filepath.Base(p)
			numStr := strings.TrimSuffix(strings.TrimPrefix(base, "fan"), "_input")
			if id, err := strconv.Atoi(numStr); err == nil && id > 0 {
				idxSet[id] = true
			}
		}
		pwmFiles, _ := filepath.Glob(filepath.Join(dir, "pwm*"))
		for _, p := range pwmFiles {
			base := filepath.Base(p)
			if !strings.HasPrefix(base, "pwm") {
				continue
			}
			numStr := strings.TrimPrefix(base, "pwm")
			if numStr == "" {
				continue
			}
			if id, err := strconv.Atoi(numStr); err == nil && id > 0 {
				idxSet[id] = true
			}
		}

		if len(idxSet) == 0 {
			continue
		}
		var ids []int
		for id := range idxSet {
			ids = append(ids, id)
		}
		sort.Ints(ids)

		for _, id := range ids {
			rpmPath := filepath.Join(dir, fmt.Sprintf("fan%d_input", id))
			if _, err := os.Stat(rpmPath); err != nil {
				rpmPath = ""
			}
			pwmPath := filepath.Join(dir, fmt.Sprintf("pwm%d", id))
			if _, err := os.Stat(pwmPath); err != nil {
				pwmPath = ""
			}
			enablePath := filepath.Join(dir, fmt.Sprintf("pwm%d_enable", id))
			if _, err := os.Stat(enablePath); err != nil {
				enablePath = ""
			}

			pwmMax := 255
			if maxVal, err := readInt64File(filepath.Join(dir, fmt.Sprintf("pwm%d_max", id))); err == nil && maxVal > 0 {
				pwmMax = int(maxVal)
			}

			label := strings.TrimSpace(readStringFile(filepath.Join(dir, fmt.Sprintf("fan%d_label", id))))
			if label == "" {
				if chip != "" {
					label = fmt.Sprintf("%s/fan%d", chip, id)
				} else {
					label = fmt.Sprintf("fan%d", id)
				}
			}

			writable := false
			if pwmPath != "" && isWritable(pwmPath) {
				if enablePath == "" || isWritable(enablePath) {
					writable = true
				}
			}

			m.hwmons = append(m.hwmons, &hwmonFan{
				id:         id,
				chip:       chip,
				name:       label,
				rpmPath:    rpmPath,
				pwmPath:    pwmPath,
				enablePath: enablePath,
				pwmMax:     pwmMax,
				writable:   writable,
				lastPWM:    -1,
			})
		}
	}
}

func (b *LinuxBackend) discoverThinkPadFan(m *fanManager) {
	ibmPath := filepath.Join(b.procRoot, "acpi", "ibm", "fan")
	raw, err := os.ReadFile(ibmPath)
	if err != nil {
		return
	}
	text := string(raw)
	if !strings.Contains(text, "speed:") && !strings.Contains(text, "level:") {
		return
	}
	hasCmds := strings.Contains(text, "commands:")
	writable := hasCmds && isWritable(ibmPath)
	m.thinkpad = &thinkPadFan{
		path:        ibmPath,
		hasCommands: hasCmds,
		writable:    writable,
	}
}

func (b *LinuxBackend) discoverACPICoolingFans(m *fanManager) {
	tzBase := filepath.Join(b.sysRoot, "class", "thermal")
	entries, err := os.ReadDir(tzBase)
	if err != nil {
		return
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "cooling_device") {
			continue
		}
		dir := filepath.Join(tzBase, e.Name())
		cType := strings.TrimSpace(readStringFile(filepath.Join(dir, "type")))
		if !isCoolingDeviceFanType(cType) {
			continue
		}
		maxState, errMax := readInt64File(filepath.Join(dir, "max_state"))
		curPath := filepath.Join(dir, "cur_state")
		if errMax != nil || maxState < 1 {
			continue
		}
		if _, err := os.Stat(curPath); err != nil {
			continue
		}
		m.acpiFans = append(m.acpiFans, &acpiCoolingFan{
			name:      fmt.Sprintf("%s (%s)", cType, e.Name()),
			cType:     cType,
			curPath:   curPath,
			maxState:  maxState,
			writable:  isWritable(curPath),
			lastState: -1,
		})
	}
}

func isCoolingDeviceFanType(cType string) bool {
	lower := strings.ToLower(strings.TrimSpace(cType))
	if lower == "" {
		return false
	}
	for _, ignore := range []string{"processor", "powerclamp", "lcd", "pkg", "tcc", "memory", "rapl", "thermal"} {
		if strings.Contains(lower, ignore) {
			return false
		}
	}
	return lower == "fan" || strings.HasPrefix(lower, "dell-smm-fan") || strings.HasSuffix(lower, "fan")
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

// SetPlatformProfile sets /sys/firmware/acpi/platform_profile (or ASUS/Clevo WMI policy)
// to the closest matching choice for preferred ("low-power", "quiet", "balanced", "performance").
func (b *LinuxBackend) SetPlatformProfile(preferred string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	m := b.fanMgr
	if m == nil || preferred == "" {
		return "", nil
	}

	if m.platformPath != "" && m.platformWritable {
		chosen := matchPlatformChoice(preferred, m.platformChoices)
		if chosen == "" {
			return m.lastPlatformProfile, nil
		}
		if m.lastPlatformProfile == chosen {
			return chosen, nil
		}
		if err := os.WriteFile(m.platformPath, []byte(chosen), 0o644); err != nil {
			return m.lastPlatformProfile, err
		}
		m.lastPlatformProfile = chosen
		return chosen, nil
	}

	if m.asusPolicyPath != "" && m.asusPolicyWritable {
		val := "0"
		label := "balanced"
		switch strings.ToLower(preferred) {
		case "low-power", "quiet", "cool":
			val = "2"
			label = "quiet"
		case "performance", "balanced-performance":
			val = "1"
			label = "performance"
		default:
			val = "0"
			label = "balanced"
		}
		if m.lastAsusPolicy == val {
			return label, nil
		}
		if err := os.WriteFile(m.asusPolicyPath, []byte(val), 0o644); err != nil {
			return "", err
		}
		m.lastAsusPolicy = val
		return label, nil
	}

	if m.tuxedoIO != nil && m.tuxedoIO.writable && m.tuxedoIO.isClevo {
		return m.tuxedoIO.setPerfProfile(preferred)
	}

	return "", nil
}

func matchPlatformChoice(preferred string, choices []string) string {
	if len(choices) == 0 {
		return ""
	}
	avail := make(map[string]bool, len(choices))
	for _, c := range choices {
		avail[strings.ToLower(c)] = true
	}

	var candidates []string
	pref := strings.ToLower(strings.TrimSpace(preferred))
	candidates = append(candidates, pref)
	switch pref {
	case "low-power":
		candidates = append(candidates, "quiet", "cool", "balanced")
	case "quiet":
		candidates = append(candidates, "low-power", "cool", "balanced")
	case "balanced":
		candidates = append(candidates, "balanced-performance", "quiet")
	case "performance":
		candidates = append(candidates, "balanced-performance", "balanced")
	}

	for _, cand := range candidates {
		if avail[cand] {
			for _, orig := range choices {
				if strings.EqualFold(orig, cand) {
					return orig
				}
			}
		}
	}
	return ""
}

func (b *LinuxBackend) snapshotFansLocked() FanSnapshot {
	snap := FanSnapshot{
		HwmonEnables:   make(map[string]string),
		HwmonPWMs:      make(map[string]string),
		ACPICoolStates: make(map[string]int64),
	}
	m := b.fanMgr
	if m == nil {
		return snap
	}

	if m.platformPath != "" && m.platformWritable {
		if val := strings.TrimSpace(readStringFile(m.platformPath)); val != "" {
			snap.HasPlatformProfile = true
			snap.PlatformProfile = val
		}
	}
	if m.asusPolicyPath != "" && m.asusPolicyWritable {
		if val := strings.TrimSpace(readStringFile(m.asusPolicyPath)); val != "" {
			snap.AsusPolicyPath = m.asusPolicyPath
			snap.AsusPolicyVal = val
		}
	}

	for _, h := range m.hwmons {
		if !h.writable {
			continue
		}
		if h.enablePath != "" {
			val := strings.TrimSpace(readStringFile(h.enablePath))
			if val == "" {
				// dell_smm pwm1_enable is often write-only (0200); default BIOS auto is "2"
				val = "2"
			}
			snap.HwmonEnables[h.enablePath] = val
		}
		if h.pwmPath != "" {
			if val := strings.TrimSpace(readStringFile(h.pwmPath)); val != "" {
				snap.HwmonPWMs[h.pwmPath] = val
			}
		}
	}

	if m.thinkpad != nil && m.thinkpad.writable {
		if _, _, manual, ok := parseThinkPadFan(m.thinkpad.path); ok {
			snap.HasThinkPad = true
			if !manual {
				snap.ThinkPadLevel = "auto"
			} else {
				snap.ThinkPadLevel = readThinkPadLevel(m.thinkpad.path)
			}
		}
	}

	for _, a := range m.acpiFans {
		if !a.writable {
			continue
		}
		if cur, err := readInt64File(a.curPath); err == nil {
			snap.ACPICoolStates[a.curPath] = cur
		}
	}

	if m.ec != nil && m.ec.writable {
		snap.ECNeedsReset = true
	}
	if m.tuxedoIO != nil && m.tuxedoIO.writable {
		snap.TuxedoNeedsReset = true
	}
	if m.clevoACPI != nil && m.clevoACPI.writable {
		snap.ClevoACPINeedsReset = true
	}
	if m.clevoEC != nil && m.clevoEC.writable {
		snap.ClevoECNeedsReset = true
	}

	return snap
}

func (b *LinuxBackend) restoreFans(snap FanSnapshot) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	m := b.fanMgr
	if m == nil {
		return nil
	}
	var firstErr error

	if snap.HasPlatformProfile && m.platformPath != "" && m.platformWritable {
		if err := os.WriteFile(m.platformPath, []byte(snap.PlatformProfile), 0o644); err != nil && firstErr == nil {
			firstErr = err
		}
		m.lastPlatformProfile = snap.PlatformProfile
	}
	if snap.AsusPolicyPath != "" && snap.AsusPolicyVal != "" {
		if err := os.WriteFile(snap.AsusPolicyPath, []byte(snap.AsusPolicyVal), 0o644); err != nil && firstErr == nil {
			firstErr = err
		}
		m.lastAsusPolicy = snap.AsusPolicyVal
	}

	for path, val := range snap.HwmonEnables {
		if err := os.WriteFile(path, []byte(val), 0o644); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for path, val := range snap.HwmonPWMs {
		// Only rewrite PWM when no enablePath existed to return control to auto
		hasEnable := false
		for _, h := range m.hwmons {
			if h.pwmPath == path && h.enablePath != "" {
				hasEnable = true
				break
			}
		}
		if !hasEnable {
			if err := os.WriteFile(path, []byte(val), 0o644); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	for _, h := range m.hwmons {
		h.manualActive = false
		h.lastPWM = -1
	}

	if snap.HasThinkPad && m.thinkpad != nil && m.thinkpad.writable {
		lvl := snap.ThinkPadLevel
		if lvl == "" {
			lvl = "auto"
		}
		if err := os.WriteFile(m.thinkpad.path, []byte("level "+lvl), 0o644); err != nil && firstErr == nil {
			firstErr = err
		}
		m.thinkpad.manualActive = false
		m.thinkpad.lastLevel = lvl
	}

	for path, st := range snap.ACPICoolStates {
		if err := os.WriteFile(path, []byte(strconv.FormatInt(st, 10)), 0o644); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, a := range m.acpiFans {
		a.manualActive = false
		a.lastState = -1
	}

	if snap.ECNeedsReset && m.ec != nil {
		if err := b.resetECFansLocked(m.ec); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if snap.TuxedoNeedsReset && m.tuxedoIO != nil {
		if err := m.tuxedoIO.setAuto(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if snap.ClevoACPINeedsReset && m.clevoACPI != nil {
		if err := m.clevoACPI.setAuto(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if snap.ClevoECNeedsReset && m.clevoEC != nil {
		if err := m.clevoEC.setAuto(); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	return firstErr
}

func (b *LinuxBackend) setHwmonFanSpeedLocked(fans []*hwmonFan, pct float64, now time.Time) error {
	var firstErr error
	for _, h := range fans {
		if !h.writable {
			continue
		}
		target := int(math.Round((pct / 100.0) * float64(h.pwmMax)))
		if target < 0 {
			target = 0
		}
		if target > h.pwmMax {
			target = h.pwmMax
		}
		needRefresh := !h.manualActive || h.lastPWM != target || now.Sub(h.lastWriteAt) >= fanRefreshInterval
		if !needRefresh {
			continue
		}
		if h.enablePath != "" && (!h.manualActive || now.Sub(h.lastWriteAt) >= fanRefreshInterval) {
			if err := os.WriteFile(h.enablePath, []byte("1"), 0o644); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if err := os.WriteFile(h.pwmPath, []byte(strconv.Itoa(target)), 0o644); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		h.manualActive = true
		h.lastPWM = target
		h.lastWriteAt = now
	}
	return firstErr
}

func (b *LinuxBackend) setThinkPadFanSpeedLocked(tp *thinkPadFan, pct float64, now time.Time) error {
	if tp == nil || !tp.writable {
		return nil
	}
	var level string
	if pct <= 0.5 {
		level = "0"
	} else {
		lvl := int(math.Round(pct / 100.0 * 7.0))
		if lvl < 1 {
			lvl = 1
		}
		if lvl > 7 {
			lvl = 7
		}
		level = strconv.Itoa(lvl)
	}
	if tp.manualActive && tp.lastLevel == level && now.Sub(tp.lastWriteAt) < fanRefreshInterval {
		return nil
	}
	if err := os.WriteFile(tp.path, []byte("level "+level), 0o644); err != nil {
		return err
	}
	tp.manualActive = true
	tp.lastLevel = level
	tp.lastWriteAt = now
	return nil
}

func (b *LinuxBackend) setACPICoolingSpeedLocked(fans []*acpiCoolingFan, pct float64, now time.Time) error {
	var firstErr error
	for _, a := range fans {
		if !a.writable {
			continue
		}
		state := int64(math.Round((pct / 100.0) * float64(a.maxState)))
		if state < 0 {
			state = 0
		}
		if state > a.maxState {
			state = a.maxState
		}
		if a.manualActive && a.lastState == state && now.Sub(a.lastWriteAt) < fanRefreshInterval {
			continue
		}
		if err := os.WriteFile(a.curPath, []byte(strconv.FormatInt(state, 10)), 0o644); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		a.manualActive = true
		a.lastState = state
		a.lastWriteAt = now
	}
	return firstErr
}

func (b *LinuxBackend) setECFanSpeedLocked(ec *ecFanRuntime, pct float64, now time.Time) error {
	if ec == nil || !ec.writable {
		return nil
	}
	if !ec.initDone {
		for _, rw := range ec.cfg.InitWrites {
			if rw.Occasion == "" || rw.Occasion == "init" {
				if err := ecApplyRegWrite(ec.ioPath, rw, false); err != nil {
					return err
				}
			}
		}
		ec.initDone = true
	}

	needWrite := !ec.manual || now.Sub(ec.lastAt) >= fanRefreshInterval
	for i, f := range ec.cfg.Fans {
		val := ecPctToVal(f, pct)
		if i < len(ec.lastVals) && ec.lastVals[i] == val && !needWrite {
			continue
		}
		for _, rw := range ec.cfg.InitWrites {
			if rw.Occasion == "write" {
				if err := ecApplyRegWrite(ec.ioPath, rw, false); err != nil {
					return err
				}
			}
		}
		words := f.WriteWords || ec.cfg.ReadWriteWords
		if err := ecWriteVal(ec.ioPath, f.WriteRegister, val, words); err != nil {
			return err
		}
		if i < len(ec.lastVals) {
			ec.lastVals[i] = val
		}
		ec.manual = true
		ec.lastAt = now
	}
	return nil
}

func (b *LinuxBackend) resetECFansLocked(ec *ecFanRuntime) error {
	if ec == nil || !ec.writable {
		return nil
	}
	var firstErr error
	for _, f := range ec.cfg.Fans {
		if f.ResetRequired {
			words := f.WriteWords || ec.cfg.ReadWriteWords
			if err := ecWriteVal(ec.ioPath, f.WriteRegister, f.FanSpeedResetValue, words); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	for _, rw := range ec.cfg.InitWrites {
		if rw.ResetRequired {
			if err := ecApplyRegWrite(ec.ioPath, rw, true); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	ec.initDone = false
	ec.manual = false
	for i := range ec.lastVals {
		ec.lastVals[i] = -1
	}
	return firstErr
}

func ecPctToVal(f config.ECFanEntry, pct float64) int {
	pct = clampF(pct, 0, 100)
	for _, ov := range f.Overrides {
		if (ov.Operation == "" || ov.Operation == "write" || ov.Operation == "read_write") && math.Abs(ov.SpeedPct-pct) < 0.5 {
			return ov.Value
		}
	}
	span := float64(f.MaxSpeedValue - f.MinSpeedValue)
	val := int(math.Round(float64(f.MinSpeedValue) + (pct/100.0)*span))
	lo, hi := f.MinSpeedValue, f.MaxSpeedValue
	if lo > hi {
		lo, hi = hi, lo
	}
	if val < lo {
		val = lo
	}
	if val > hi {
		val = hi
	}
	return val
}

func ecValToPct(f config.ECFanEntry, rawVal int) float64 {
	for _, ov := range f.Overrides {
		if (ov.Operation == "" || ov.Operation == "read" || ov.Operation == "read_write") && ov.Value == rawVal {
			return clampF(ov.SpeedPct, 0, 100)
		}
	}
	minR, maxR := f.MinSpeedValue, f.MaxSpeedValue
	if f.IndependentReadMinMax {
		minR, maxR = f.MinSpeedValueRead, f.MaxSpeedValueRead
	}
	if maxR == minR {
		return -1
	}
	pct := (float64(rawVal-minR) / float64(maxR-minR)) * 100.0
	return clampF(pct, 0, 100)
}

func ecReadVal(ioPath string, reg int, words bool) (int, error) {
	if reg < 0 || reg > 255 || (words && reg > 254) {
		return 0, fmt.Errorf("EC read register %d out of bounds", reg)
	}
	f, err := os.OpenFile(ioPath, os.O_RDONLY, 0)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	if words {
		var buf [2]byte
		if _, err := f.ReadAt(buf[:], int64(reg)); err != nil {
			return 0, err
		}
		return int(binary.LittleEndian.Uint16(buf[:])), nil
	}
	var buf [1]byte
	if _, err := f.ReadAt(buf[:], int64(reg)); err != nil {
		return 0, err
	}
	return int(buf[0]), nil
}

func ecWriteVal(ioPath string, reg int, val int, words bool) error {
	if reg < 0 || reg > 255 || (words && reg > 254) {
		return fmt.Errorf("EC write register %d out of bounds", reg)
	}
	f, err := os.OpenFile(ioPath, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	if words {
		var buf [2]byte
		binary.LittleEndian.PutUint16(buf[:], uint16(val))
		_, err := f.WriteAt(buf[:], int64(reg))
		return err
	}
	buf := [1]byte{byte(val)}
	_, err = f.WriteAt(buf[:], int64(reg))
	return err
}

func ecApplyRegWrite(ioPath string, rw config.ECRegisterWrite, undo bool) error {
	mode := rw.Mode
	val := rw.Value
	if undo {
		mode = rw.ResetMode
		if mode == "" {
			mode = "set"
		}
		val = rw.ResetValue
	}
	if rw.Register < 0 || rw.Register > 255 {
		return fmt.Errorf("EC register %d out of bounds", rw.Register)
	}
	f, err := os.OpenFile(ioPath, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	var outByte byte
	switch mode {
	case "and":
		var cur [1]byte
		if _, err := f.ReadAt(cur[:], int64(rw.Register)); err != nil {
			return err
		}
		outByte = cur[0] & byte(val)
	case "or":
		var cur [1]byte
		if _, err := f.ReadAt(cur[:], int64(rw.Register)); err != nil {
			return err
		}
		outByte = cur[0] | byte(val)
	default:
		outByte = byte(val)
	}
	_, err = f.WriteAt([]byte{outByte}, int64(rw.Register))
	return err
}

func parseThinkPadFan(path string) (rpm int, pct float64, manual bool, ok bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return -1, -1, false, false
	}
	rpm = -1
	pct = -1
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "speed:":
			if v, err := strconv.Atoi(fields[1]); err == nil && v >= 0 {
				rpm = v
				ok = true
			}
		case "level:":
			ok = true
			lvl := strings.ToLower(fields[1])
			switch lvl {
			case "auto":
				manual = false
			case "full-speed", "disengaged":
				manual = true
				pct = 100
			default:
				if n, err := strconv.Atoi(lvl); err == nil && n >= 0 && n <= 7 {
					manual = true
					pct = float64(n) / 7.0 * 100.0
				}
			}
		}
	}
	return rpm, pct, manual, ok
}

func readThinkPadLevel(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "auto"
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "level:" {
			return fields[1]
		}
	}
	return "auto"
}
