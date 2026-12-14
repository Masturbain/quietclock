package hardware

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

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
