package hardware

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type cpuStatSample struct {
	total uint64
	idle  uint64
}

type raplConstraint struct {
	limitPath    string
	maxPowerPath string
	maxPowerUW   int64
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
