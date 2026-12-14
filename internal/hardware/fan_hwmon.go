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

var gpuHwmonDrivers = map[string]bool{
	"amdgpu":  true,
	"nouveau": true,
	"radeon":  true,
	"nvidia":  true,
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
