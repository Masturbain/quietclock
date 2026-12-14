package hardware

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Masturbain/quietclock/internal/config"
)

// CoreType distinguishes Intel 12th gen+ hybrid P-cores and E-cores from uniform cores.
type CoreType string

const (
	CoreP        CoreType = "P"
	CoreE        CoreType = "E"
	CoreStandard CoreType = "S"
)

// CoreInfo holds static capabilities and live readings for a single logical CPU.
type CoreInfo struct {
	ID         int      `json:"id"`
	Type       CoreType `json:"type"`
	MinFreqKHz int64    `json:"min_freq_khz"`
	MaxFreqKHz int64    `json:"max_freq_khz"`
	CurFreqKHz int64    `json:"cur_freq_khz"`
	CapFreqKHz int64    `json:"cap_freq_khz"`
	LoadPct    float64  `json:"load_pct"`
	EPP        string   `json:"epp"`
	Governor   string   `json:"governor"`
}

// FanReading represents a detected cooling fan sensor and its control state.
type FanReading struct {
	Name         string  `json:"name"`
	Source       string  `json:"source"`
	RPM          int     `json:"rpm"`
	SpeedPct     float64 `json:"speed_pct"`
	Controllable bool    `json:"controllable"`
	ManualMode   bool    `json:"manual_mode"`
}

// FanControlInfo describes discovered fan control capabilities on the host.
type FanControlInfo struct {
	Backend                string   `json:"backend"`
	DirectControl          bool     `json:"direct_control"`
	FanCount               int      `json:"fan_count"`
	PlatformProfileAvail   bool     `json:"platform_profile_avail"`
	PlatformProfile        string   `json:"platform_profile,omitempty"`
	PlatformProfileChoices []string `json:"platform_profile_choices,omitempty"`
	Hint                   string   `json:"hint,omitempty"`
}

// PowerInfo represents AC adapter and battery state.
type PowerInfo struct {
	OnAC          bool   `json:"on_ac"`
	HasBattery    bool   `json:"has_battery"`
	BatteryPct    int    `json:"battery_pct"`
	BatteryStatus string `json:"battery_status"`
}

// RAPLInfo represents Intel RAPL package power telemetry and limits.
type RAPLInfo struct {
	Available  bool    `json:"available"`
	Writable   bool    `json:"writable"`
	PowerWatts float64 `json:"power_watts"`
	PL1Watts   float64 `json:"pl1_watts"`
	PL2Watts   float64 `json:"pl2_watts"`
	MaxPL1W    float64 `json:"max_pl1_watts"`
	MaxPL2W    float64 `json:"max_pl2_watts"`
}

// Telemetry is a single point-in-time hardware reading.
type Telemetry struct {
	Timestamp    time.Time      `json:"timestamp"`
	CPUModel     string         `json:"cpu_model"`
	IsHybrid     bool           `json:"is_hybrid"`
	PackageTempC float64        `json:"package_temp_c"`
	GPUTempC     float64        `json:"gpu_temp_c,omitempty"`
	TempSource   string         `json:"temp_source"`
	TotalLoadPct float64        `json:"total_load_pct"`
	MaxCoreLoad  float64        `json:"max_core_load"`
	TurboEnabled bool           `json:"turbo_enabled"`
	TurboControl bool           `json:"turbo_control"`
	Cores        []CoreInfo     `json:"cores"`
	Fans         []FanReading   `json:"fans"`
	FanControl   FanControlInfo `json:"fan_control"`
	Power        PowerInfo      `json:"power"`
	RAPL         RAPLInfo       `json:"rapl"`
}

// Snapshot stores original hardware settings so they can be restored on exit or pause.
type Snapshot struct {
	CoreMaxFreqKHz map[int]int64
	Uncapped       []int // cores that had no frequency limit of their own
	CoreEPP        map[int]string
	HasTurbo       bool
	TurboEnabled   bool
	HasPL1         bool
	PL1UW          int64
	HasPL2         bool
	PL2UW          int64
	Fan            FanSnapshot
}

// Backend abstracts Linux sysfs/procfs hardware interactions so the controller
// can run against real hardware, temp test fixtures, or a live simulator.
type Backend interface {
	ReadTelemetry() (Telemetry, error)
	Snapshot() (Snapshot, error)
	Restore(Snapshot) error
	SetCoreMaxFreq(coreID int, freqKHz int64) error
	SetCoreEPP(coreID int, epp string) error
	SetTurbo(enabled bool) error
	SetRAPLLimits(pl1Watts, pl2Watts float64) error
	SetFanSpeed(pct float64) error
	SetFanAuto() error
	SetPlatformProfile(preferred string) (string, error)
}

type cpuStatSample struct {
	total uint64
	idle  uint64
}

type raplConstraint struct {
	limitPath    string
	maxPowerPath string
	maxPowerUW   int64
}

// LinuxBackend implements Backend against Linux /sys and /proc filesystems.
type LinuxBackend struct {
	sysRoot  string
	procRoot string
	fanCfg   config.FanConfig

	mu             sync.Mutex
	cpuModel       string
	isHybrid       bool
	coreTypes      map[int]CoreType
	coreMinKHz     map[int]int64
	coreMaxKHz     map[int]int64
	coreAvailEPP   map[int]map[string]bool
	coreIDs        []int
	lastSetFreq    map[int]int64
	lastSetEPP     map[int]string
	turboPath      string
	turboInverted  bool // true for intel_pstate/no_turbo (1 = off), false for cpufreq/boost (1 = on)
	lastTurbo      *bool
	tempPath       string
	tempSource     string
	raplDir        string
	raplEnergyPath string
	raplMaxRangeUJ uint64
	raplPL1        *raplConstraint
	raplPL2        *raplConstraint
	raplWritable   bool
	lastEnergyUJ   uint64
	lastEnergyTime time.Time
	hasLastEnergy  bool
	lastCPUStats   map[string]cpuStatSample
	lastPL1UW      int64
	lastPL2UW      int64

	fanMgr *fanManager
}

// NewLinuxBackend discovers hardware interfaces on the running Linux host.
func NewLinuxBackend(fanCfg config.FanConfig) (*LinuxBackend, error) {
	return NewLinuxBackendWithRoots("/sys", "/proc", fanCfg)
}

// NewLinuxBackendWithRoots creates a LinuxBackend rooted at custom /sys and /proc paths (for testing).
func NewLinuxBackendWithRoots(sysRoot, procRoot string, fanCfg config.FanConfig) (*LinuxBackend, error) {
	b := &LinuxBackend{
		sysRoot:      sysRoot,
		procRoot:     procRoot,
		fanCfg:       fanCfg,
		coreTypes:    make(map[int]CoreType),
		coreMinKHz:   make(map[int]int64),
		coreMaxKHz:   make(map[int]int64),
		coreAvailEPP: make(map[int]map[string]bool),
		lastSetFreq:  make(map[int]int64),
		lastSetEPP:   make(map[int]string),
		lastCPUStats: make(map[string]cpuStatSample),
	}
	if err := b.discover(); err != nil {
		return nil, err
	}
	return b, nil
}

func (b *LinuxBackend) discover() error {
	b.cpuModel = b.readCPUModel()
	if err := b.discoverCPUs(); err != nil {
		return err
	}
	b.discoverTurbo()
	b.probeTurboMax()
	b.discoverTempSensor()
	b.discoverRAPL()
	b.discoverFans()
	// Prime /proc/stat and RAPL energy counters for delta computation.
	if stats, err := b.readCPUStats(); err == nil {
		b.lastCPUStats = stats
	}
	if b.raplEnergyPath != "" {
		if uj, err := readUint64File(b.raplEnergyPath); err == nil {
			b.lastEnergyUJ = uj
			b.lastEnergyTime = time.Now()
			b.hasLastEnergy = true
		}
	}
	return nil
}

func (b *LinuxBackend) readCPUModel() string {
	f, err := os.Open(filepath.Join(b.procRoot, "cpuinfo"))
	if err != nil {
		return "Linux CPU"
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "model name") {
			parts := strings.SplitN(line, ":", 2)
			if len(parts) == 2 {
				return strings.TrimSpace(parts[1])
			}
		}
	}
	return "Linux CPU"
}

func (b *LinuxBackend) discoverCPUs() error {
	cpuBase := filepath.Join(b.sysRoot, "devices", "system", "cpu")
	entries, err := os.ReadDir(cpuBase)
	if err != nil {
		return fmt.Errorf("reading %s: %w", cpuBase, err)
	}

	// Read Linux 5.18+ Intel hybrid topology lists if present.
	pSet := parseCPUListFile(filepath.Join(b.sysRoot, "devices", "cpu_core", "cpus"))
	eSet := parseCPUListFile(filepath.Join(b.sysRoot, "devices", "cpu_atom", "cpus"))

	var ids []int
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "cpu") {
			continue
		}
		id, err := strconv.Atoi(strings.TrimPrefix(name, "cpu"))
		if err != nil {
			continue
		}
		freqDir := filepath.Join(cpuBase, name, "cpufreq")
		if _, err := os.Stat(freqDir); err != nil {
			continue
		}
		minFreq, errMin := readInt64File(filepath.Join(freqDir, "cpuinfo_min_freq"))
		maxFreq, errMax := readInt64File(filepath.Join(freqDir, "cpuinfo_max_freq"))
		if errMin != nil || errMax != nil || maxFreq <= 0 {
			continue
		}
		ids = append(ids, id)
		b.coreMinKHz[id] = minFreq
		b.coreMaxKHz[id] = maxFreq

		if rawAvail, err := os.ReadFile(filepath.Join(freqDir, "energy_performance_available_preferences")); err == nil {
			avail := make(map[string]bool)
			for _, tok := range strings.Fields(string(rawAvail)) {
				avail[tok] = true
			}
			b.coreAvailEPP[id] = avail
		}
	}

	sort.Ints(ids)
	if len(ids) == 0 {
		return fmt.Errorf("no cpufreq-capable CPUs found under %s", cpuBase)
	}
	b.coreIDs = ids

	// Classify P-cores vs E-cores.
	if len(pSet) > 0 && len(eSet) > 0 {
		b.isHybrid = true
		for _, id := range ids {
			if pSet[id] {
				b.coreTypes[id] = CoreP
			} else if eSet[id] {
				b.coreTypes[id] = CoreE
			} else {
				b.coreTypes[id] = CoreStandard
			}
		}
		return nil
	}

	// Fallback hybrid detection via distinct cpuinfo_max_freq values (e.g. 4400MHz vs 3300MHz).
	var minOfMax, maxOfMax int64
	for i, id := range ids {
		mx := b.coreMaxKHz[id]
		if i == 0 || mx < minOfMax {
			minOfMax = mx
		}
		if i == 0 || mx > maxOfMax {
			maxOfMax = mx
		}
	}
	if maxOfMax-minOfMax >= 400000 { // >= 400 MHz difference indicates hybrid P/E cores
		b.isHybrid = true
		midpoint := (minOfMax + maxOfMax) / 2
		for _, id := range ids {
			if b.coreMaxKHz[id] >= midpoint {
				b.coreTypes[id] = CoreP
			} else {
				b.coreTypes[id] = CoreE
			}
		}
	} else {
		for _, id := range ids {
			b.coreTypes[id] = CoreStandard
		}
	}
	return nil
}

func (b *LinuxBackend) discoverTurbo() {
	intelNoTurbo := filepath.Join(b.sysRoot, "devices", "system", "cpu", "intel_pstate", "no_turbo")
	if _, err := os.Stat(intelNoTurbo); err == nil {
		b.turboPath = intelNoTurbo
		b.turboInverted = true
		return
	}
	genericBoost := filepath.Join(b.sysRoot, "devices", "system", "cpu", "cpufreq", "boost")
	if _, err := os.Stat(genericBoost); err == nil {
		b.turboPath = genericBoost
		b.turboInverted = false
	}
}

// probeTurboMax learns the turbo clocks when the daemon starts with turbo off:
// intel_pstate reports only the base clock as cpuinfo_max_freq in that state,
// so turbo is switched on just long enough to read the real maximum.
func (b *LinuxBackend) probeTurboMax() {
	if b.turboPath == "" || !isWritable(b.turboPath) {
		return
	}
	off, on := "0", "1"
	if b.turboInverted {
		off, on = "1", "0"
	}
	if strings.TrimSpace(readStringFile(b.turboPath)) != off {
		return
	}
	if os.WriteFile(b.turboPath, []byte(on), 0o644) != nil {
		return
	}
	for _, id := range b.coreIDs {
		b.refreshMaxFreq(id)
	}
	_ = os.WriteFile(b.turboPath, []byte(off), 0o644)
}

// refreshMaxFreq keeps the highest hardware maximum seen for a core.
func (b *LinuxBackend) refreshMaxFreq(id int) {
	path := filepath.Join(b.sysRoot, "devices", "system", "cpu", fmt.Sprintf("cpu%d", id), "cpufreq", "cpuinfo_max_freq")
	if v, err := readInt64File(path); err == nil && v > b.coreMaxKHz[id] {
		b.coreMaxKHz[id] = v
	}
}

func (b *LinuxBackend) discoverTempSensor() {
	// Priority 1: hwmon coretemp / k10temp / zenpower package sensor
	hwmonBase := filepath.Join(b.sysRoot, "class", "hwmon")
	if entries, err := os.ReadDir(hwmonBase); err == nil {
		preferredNames := []string{"coretemp", "k10temp", "zenpower", "thinkpad", "dell_smm"}
		for _, want := range preferredNames {
			for _, e := range entries {
				dir := filepath.Join(hwmonBase, e.Name())
				name := strings.TrimSpace(readStringFile(filepath.Join(dir, "name")))
				if name != want {
					continue
				}
				if p, label := findBestHwmonTemp(dir); p != "" {
					b.tempPath = p
					if label != "" {
						b.tempSource = fmt.Sprintf("%s (%s)", name, label)
					} else {
						b.tempSource = name
					}
					return
				}
			}
		}
	}

	// Priority 2: thermal_zone x86_pkg_temp or acpitz
	tzBase := filepath.Join(b.sysRoot, "class", "thermal")
	if entries, err := os.ReadDir(tzBase); err == nil {
		var fallbackPath, fallbackName string
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), "thermal_zone") {
				continue
			}
			dir := filepath.Join(tzBase, e.Name())
			tzType := strings.TrimSpace(readStringFile(filepath.Join(dir, "type")))
			tPath := filepath.Join(dir, "temp")
			val, err := readInt64File(tPath)
			if err != nil || val <= 0 || val > 130000 {
				continue
			}
			if tzType == "x86_pkg_temp" || tzType == "TCPU" {
				b.tempPath = tPath
				b.tempSource = tzType
				return
			}
			if fallbackPath == "" {
				fallbackPath = tPath
				fallbackName = tzType
			}
		}
		if fallbackPath != "" {
			b.tempPath = fallbackPath
			b.tempSource = fallbackName
		}
	}
}

func findBestHwmonTemp(dir string) (string, string) {
	matches, _ := filepath.Glob(filepath.Join(dir, "temp*_input"))
	sort.Strings(matches)
	var fallbackPath, fallbackLabel string
	for _, inputPath := range matches {
		val, err := readInt64File(inputPath)
		if err != nil || val <= 0 || val > 130000 {
			continue
		}
		labelPath := strings.TrimSuffix(inputPath, "_input") + "_label"
		label := strings.TrimSpace(readStringFile(labelPath))
		lower := strings.ToLower(label)
		if strings.Contains(lower, "package") || lower == "tctl" || lower == "tdie" {
			return inputPath, label
		}
		if fallbackPath == "" {
			fallbackPath = inputPath
			fallbackLabel = label
		}
	}
	return fallbackPath, fallbackLabel
}

func (b *LinuxBackend) discoverRAPL() {
	candidates := []string{
		filepath.Join(b.sysRoot, "class", "powercap", "intel-rapl:0"),
		filepath.Join(b.sysRoot, "devices", "virtual", "powercap", "intel-rapl", "intel-rapl:0"),
	}
	for _, dir := range candidates {
		name := strings.TrimSpace(readStringFile(filepath.Join(dir, "name")))
		if !strings.HasPrefix(name, "package") {
			continue
		}
		b.raplDir = dir
		ep := filepath.Join(dir, "energy_uj")
		if _, err := os.Stat(ep); err == nil {
			b.raplEnergyPath = ep
			if mr, err := readUint64File(filepath.Join(dir, "max_energy_range_uj")); err == nil {
				b.raplMaxRangeUJ = mr
			}
		}
		for i := 0; i < 4; i++ {
			cName := strings.TrimSpace(readStringFile(filepath.Join(dir, fmt.Sprintf("constraint_%d_name", i))))
			limitPath := filepath.Join(dir, fmt.Sprintf("constraint_%d_power_limit_uw", i))
			if _, err := os.Stat(limitPath); err != nil {
				continue
			}
			maxPath := filepath.Join(dir, fmt.Sprintf("constraint_%d_max_power_uw", i))
			maxUW, _ := readInt64File(maxPath)
			c := &raplConstraint{
				limitPath:    limitPath,
				maxPowerPath: maxPath,
				maxPowerUW:   maxUW,
			}
			switch cName {
			case "long_term":
				b.raplPL1 = c
			case "short_term":
				b.raplPL2 = c
			}
		}
		if b.raplPL1 != nil {
			b.raplWritable = isWritable(b.raplPL1.limitPath)
		}
		return
	}
}

// ReadTelemetry samples all CPU, temperature, fan, power, and RAPL sensors.
func (b *LinuxBackend) ReadTelemetry() (Telemetry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := time.Now()
	t := Telemetry{
		Timestamp:    now,
		CPUModel:     b.cpuModel,
		IsHybrid:     b.isHybrid,
		TempSource:   b.tempSource,
		TurboControl: b.turboPath != "",
	}

	// Package temperature
	if b.tempPath != "" {
		if milli, err := readInt64File(b.tempPath); err == nil {
			t.PackageTempC = float64(milli) / 1000.0
		}
	}

	// Turbo state
	if b.turboPath != "" {
		if v, err := readInt64File(b.turboPath); err == nil {
			if b.turboInverted {
				t.TurboEnabled = v == 0
			} else {
				t.TurboEnabled = v != 0
			}
		}
	}

	// CPU load deltas from /proc/stat
	totalLoad, coreLoads := b.sampleCPULoads()
	t.TotalLoadPct = totalLoad

	// Per-core telemetry
	cpuBase := filepath.Join(b.sysRoot, "devices", "system", "cpu")
	t.Cores = make([]CoreInfo, 0, len(b.coreIDs))
	for _, id := range b.coreIDs {
		freqDir := filepath.Join(cpuBase, fmt.Sprintf("cpu%d", id), "cpufreq")
		curFreq, _ := readInt64File(filepath.Join(freqDir, "scaling_cur_freq"))
		capFreq, _ := readInt64File(filepath.Join(freqDir, "scaling_max_freq"))
		epp := strings.TrimSpace(readStringFile(filepath.Join(freqDir, "energy_performance_preference")))
		gov := strings.TrimSpace(readStringFile(filepath.Join(freqDir, "scaling_governor")))
		b.refreshMaxFreq(id)
		load := coreLoads[id]
		if load > t.MaxCoreLoad {
			t.MaxCoreLoad = load
		}
		t.Cores = append(t.Cores, CoreInfo{
			ID:         id,
			Type:       b.coreTypes[id],
			MinFreqKHz: b.coreMinKHz[id],
			MaxFreqKHz: b.coreMaxKHz[id],
			CurFreqKHz: curFreq,
			CapFreqKHz: capFreq,
			LoadPct:    load,
			EPP:        epp,
			Governor:   gov,
		})
	}

	// Fan sensors, optional dGPU temp, and fan control status
	t.Fans, t.GPUTempC, t.FanControl = b.readFanTelemetry()

	// AC / Battery
	t.Power = b.readPowerSupply()

	// RAPL power & limits
	t.RAPL = b.readRAPL(now)

	return t, nil
}

func (b *LinuxBackend) sampleCPULoads() (float64, map[int]float64) {
	curr, err := b.readCPUStats()
	if err != nil {
		return 0, nil
	}
	coreLoads := make(map[int]float64, len(b.coreIDs))
	var totalLoad float64

	for key, cur := range curr {
		prev, ok := b.lastCPUStats[key]
		if !ok || cur.total <= prev.total {
			continue
		}
		dt := float64(cur.total - prev.total)
		di := float64(cur.idle - prev.idle)
		if di > dt {
			di = dt
		}
		pct := (1.0 - di/dt) * 100.0
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		if key == "cpu" {
			totalLoad = pct
		} else if strings.HasPrefix(key, "cpu") {
			if id, err := strconv.Atoi(strings.TrimPrefix(key, "cpu")); err == nil {
				coreLoads[id] = pct
			}
		}
	}
	b.lastCPUStats = curr
	return totalLoad, coreLoads
}

func (b *LinuxBackend) readCPUStats() (map[string]cpuStatSample, error) {
	f, err := os.Open(filepath.Join(b.procRoot, "stat"))
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := make(map[string]cpuStatSample)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "cpu") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		var total, idle uint64
		for i := 1; i < len(fields); i++ {
			v, err := strconv.ParseUint(fields[i], 10, 64)
			if err != nil {
				continue
			}
			total += v
			if i == 4 || i == 5 { // idle + iowait
				idle += v
			}
		}
		out[fields[0]] = cpuStatSample{total: total, idle: idle}
	}
	return out, nil
}

func (b *LinuxBackend) readPowerSupply() PowerInfo {
	psBase := filepath.Join(b.sysRoot, "class", "power_supply")
	entries, err := os.ReadDir(psBase)
	if err != nil {
		return PowerInfo{OnAC: true}
	}
	info := PowerInfo{OnAC: true}
	foundMains := false
	for _, e := range entries {
		dir := filepath.Join(psBase, e.Name())
		psType := strings.TrimSpace(readStringFile(filepath.Join(dir, "type")))
		switch psType {
		case "Mains":
			if online, err := readInt64File(filepath.Join(dir, "online")); err == nil {
				if !foundMains {
					info.OnAC = online == 1
					foundMains = true
				} else if online == 1 {
					info.OnAC = true
				}
			}
		case "Battery":
			info.HasBattery = true
			if capVal, err := readInt64File(filepath.Join(dir, "capacity")); err == nil {
				info.BatteryPct = int(capVal)
			}
			info.BatteryStatus = strings.TrimSpace(readStringFile(filepath.Join(dir, "status")))
			if !foundMains && strings.EqualFold(info.BatteryStatus, "Discharging") {
				info.OnAC = false
			}
		}
	}
	return info
}

func (b *LinuxBackend) readRAPL(now time.Time) RAPLInfo {
	if b.raplDir == "" {
		return RAPLInfo{}
	}
	info := RAPLInfo{
		Available: true,
		Writable:  b.raplWritable,
	}
	if b.raplEnergyPath != "" {
		if uj, err := readUint64File(b.raplEnergyPath); err == nil {
			if b.hasLastEnergy {
				dt := now.Sub(b.lastEnergyTime).Seconds()
				if dt > 0.05 {
					var delta uint64
					if uj >= b.lastEnergyUJ {
						delta = uj - b.lastEnergyUJ
					} else if b.raplMaxRangeUJ > b.lastEnergyUJ {
						delta = (b.raplMaxRangeUJ - b.lastEnergyUJ) + uj
					}
					info.PowerWatts = (float64(delta) / 1e6) / dt
				}
			}
			b.lastEnergyUJ = uj
			b.lastEnergyTime = now
			b.hasLastEnergy = true
		}
	}
	if b.raplPL1 != nil {
		if uw, err := readInt64File(b.raplPL1.limitPath); err == nil {
			info.PL1Watts = float64(uw) / 1e6
		}
		info.MaxPL1W = float64(b.raplPL1.maxPowerUW) / 1e6
	}
	if b.raplPL2 != nil {
		if uw, err := readInt64File(b.raplPL2.limitPath); err == nil {
			info.PL2Watts = float64(uw) / 1e6
		}
		info.MaxPL2W = float64(b.raplPL2.maxPowerUW) / 1e6
	}
	return info
}

// Snapshot captures original hardware values for safe restoration.
func (b *LinuxBackend) Snapshot() (Snapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	snap := Snapshot{
		CoreMaxFreqKHz: make(map[int]int64, len(b.coreIDs)),
		CoreEPP:        make(map[int]string, len(b.coreIDs)),
	}
	cpuBase := filepath.Join(b.sysRoot, "devices", "system", "cpu")
	for _, id := range b.coreIDs {
		freqDir := filepath.Join(cpuBase, fmt.Sprintf("cpu%d", id), "cpufreq")
		if v, err := readInt64File(filepath.Join(freqDir, "scaling_max_freq")); err == nil {
			// A core sitting at its current maximum is uncapped; restore it to
			// the turbo maximum, not to whatever turbo-off reported.
			if hw, err := readInt64File(filepath.Join(freqDir, "cpuinfo_max_freq")); err == nil && v >= hw {
				v = b.coreMaxKHz[id]
				snap.Uncapped = append(snap.Uncapped, id)
			}
			snap.CoreMaxFreqKHz[id] = v
		}
		if epp := strings.TrimSpace(readStringFile(filepath.Join(freqDir, "energy_performance_preference"))); epp != "" {
			snap.CoreEPP[id] = epp
		}
	}
	if b.turboPath != "" {
		if v, err := readInt64File(b.turboPath); err == nil {
			snap.HasTurbo = true
			if b.turboInverted {
				snap.TurboEnabled = v == 0
			} else {
				snap.TurboEnabled = v != 0
			}
		}
	}
	if b.raplPL1 != nil {
		if uw, err := readInt64File(b.raplPL1.limitPath); err == nil && uw > 0 {
			snap.HasPL1 = true
			snap.PL1UW = uw
		}
	}
	if b.raplPL2 != nil {
		if uw, err := readInt64File(b.raplPL2.limitPath); err == nil && uw > 0 {
			snap.HasPL2 = true
			snap.PL2UW = uw
		}
	}
	snap.Fan = b.snapshotFansLocked()
	return snap, nil
}

// Restore writes back previously snapshotted values.
func (b *LinuxBackend) Restore(snap Snapshot) error {
	var firstErr error
	b.forgetFreqWrites()
	// Turbo first: it decides how high the frequency limits may go.
	if snap.HasTurbo {
		if err := b.SetTurbo(snap.TurboEnabled); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for id, freq := range snap.CoreMaxFreqKHz {
		if slices.Contains(snap.Uncapped, id) {
			freq = max(freq, b.hardwareMax(id))
		}
		if err := b.SetCoreMaxFreq(id, freq); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for id, epp := range snap.CoreEPP {
		if err := b.SetCoreEPP(id, epp); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if snap.HasPL1 || snap.HasPL2 {
		pl1W := float64(snap.PL1UW) / 1e6
		pl2W := float64(snap.PL2UW) / 1e6
		_ = b.SetRAPLLimits(pl1W, pl2W)
	}
	if err := b.restoreFans(snap.Fan); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func (b *LinuxBackend) forgetFreqWrites() {
	b.mu.Lock()
	defer b.mu.Unlock()
	clear(b.lastSetFreq)
	b.lastTurbo = nil
}

// hardwareMax re-reads and returns a core's highest known frequency.
func (b *LinuxBackend) hardwareMax(id int) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.refreshMaxFreq(id)
	return b.coreMaxKHz[id]
}

// SetCoreMaxFreq updates scaling_max_freq for a logical CPU, clamped to hardware bounds.
func (b *LinuxBackend) SetCoreMaxFreq(coreID int, freqKHz int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	minF := b.coreMinKHz[coreID]
	maxF := b.coreMaxKHz[coreID]
	if freqKHz < minF {
		freqKHz = minF
	}
	if maxF > 0 && freqKHz > maxF {
		freqKHz = maxF
	}
	if prev, ok := b.lastSetFreq[coreID]; ok && prev == freqKHz {
		return nil
	}

	p := filepath.Join(b.sysRoot, "devices", "system", "cpu", fmt.Sprintf("cpu%d", coreID), "cpufreq", "scaling_max_freq")
	if err := os.WriteFile(p, []byte(strconv.FormatInt(freqKHz, 10)), 0o644); err != nil {
		return err
	}
	b.lastSetFreq[coreID] = freqKHz
	return nil
}

// SetCoreEPP sets Intel HWP / AMD energy_performance_preference if supported.
func (b *LinuxBackend) SetCoreEPP(coreID int, epp string) error {
	if epp == "" {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if prev, ok := b.lastSetEPP[coreID]; ok && prev == epp {
		return nil
	}
	if avail, ok := b.coreAvailEPP[coreID]; ok && len(avail) > 0 && !avail[epp] {
		return nil
	}
	p := filepath.Join(b.sysRoot, "devices", "system", "cpu", fmt.Sprintf("cpu%d", coreID), "cpufreq", "energy_performance_preference")
	if _, err := os.Stat(p); err != nil {
		return nil
	}
	if err := os.WriteFile(p, []byte(epp), 0o644); err != nil {
		return err
	}
	b.lastSetEPP[coreID] = epp
	return nil
}

// SetTurbo enables or disables Intel/AMD CPU turbo boost.
func (b *LinuxBackend) SetTurbo(enabled bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.turboPath == "" {
		return nil
	}
	if b.lastTurbo != nil && *b.lastTurbo == enabled {
		return nil
	}
	var val string
	if b.turboInverted {
		if enabled {
			val = "0"
		} else {
			val = "1"
		}
	} else {
		if enabled {
			val = "1"
		} else {
			val = "0"
		}
	}
	if err := os.WriteFile(b.turboPath, []byte(val), 0o644); err != nil {
		return err
	}
	v := enabled
	b.lastTurbo = &v
	// The kernel re-clamps frequency limits on a turbo change: write them again.
	clear(b.lastSetFreq)
	return nil
}

// SetRAPLLimits applies Intel RAPL PL1 (long_term) and PL2 (short_term) power caps.
func (b *LinuxBackend) SetRAPLLimits(pl1Watts, pl2Watts float64) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.raplDir == "" || !b.raplWritable {
		return nil
	}
	if b.raplPL1 != nil && pl1Watts > 0 {
		uw := int64(pl1Watts * 1e6)
		if b.raplPL1.maxPowerUW > 0 && uw > b.raplPL1.maxPowerUW {
			uw = b.raplPL1.maxPowerUW
		}
		if uw != b.lastPL1UW {
			if err := os.WriteFile(b.raplPL1.limitPath, []byte(strconv.FormatInt(uw, 10)), 0o644); err != nil {
				return err
			}
			b.lastPL1UW = uw
		}
	}
	if b.raplPL2 != nil && pl2Watts > 0 {
		uw := int64(pl2Watts * 1e6)
		if b.raplPL2.maxPowerUW > 0 && uw > b.raplPL2.maxPowerUW {
			uw = b.raplPL2.maxPowerUW
		}
		if uw != b.lastPL2UW {
			if err := os.WriteFile(b.raplPL2.limitPath, []byte(strconv.FormatInt(uw, 10)), 0o644); err != nil {
				return err
			}
			b.lastPL2UW = uw
		}
	}
	return nil
}

// parseCPUListFile parses Linux cpulist syntax like "0-3,8,10-11".
func parseCPUListFile(path string) map[int]bool {
	raw := strings.TrimSpace(readStringFile(path))
	if raw == "" {
		return nil
	}
	res := make(map[int]bool)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.Contains(part, "-") {
			bounds := strings.SplitN(part, "-", 2)
			lo, err1 := strconv.Atoi(bounds[0])
			hi, err2 := strconv.Atoi(bounds[1])
			if err1 == nil && err2 == nil && lo <= hi {
				for i := lo; i <= hi; i++ {
					res[i] = true
				}
			}
		} else if id, err := strconv.Atoi(part); err == nil {
			res[id] = true
		}
	}
	return res
}

func readStringFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

func readInt64File(path string) (int64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
}

func readUint64File(path string) (uint64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
}

func isWritable(path string) bool {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}
