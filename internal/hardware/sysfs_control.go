package hardware

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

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
