package hardware

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type thinkPadFan struct {
	path         string
	hasCommands  bool
	writable     bool
	manualActive bool
	lastLevel    string
	lastWriteAt  time.Time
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
