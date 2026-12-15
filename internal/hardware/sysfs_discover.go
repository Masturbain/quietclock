package hardware

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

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
