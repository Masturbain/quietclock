package hardware

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// ---------- clevo_acpi sysfs backend ----------

type clevoACPIDriver struct {
	baseDir      string
	fanPaths     []string
	releasePath  string
	watchdogPath string
	writable     bool
	manual       bool
	lastPct      int
	lastWriteAt  time.Time
}

func discoverClevoACPI(sysRoot string) *clevoACPIDriver {
	base := filepath.Join(sysRoot, "class", "leds", "clevo-acpi::kbd_backlight", "device")
	if _, err := os.Stat(base); err != nil {
		return nil
	}
	var fans []string
	for _, n := range []int{1, 2, 3} {
		p := filepath.Join(base, fmt.Sprintf("fan%d_manual_duty", n))
		if _, err := os.Stat(p); err == nil {
			fans = append(fans, p)
		}
	}
	if len(fans) == 0 {
		return nil
	}
	rel := filepath.Join(base, "fan_release")
	wd := filepath.Join(base, "fan_watchdog_timeout_ms")
	return &clevoACPIDriver{
		baseDir:      base,
		fanPaths:     fans,
		releasePath:  rel,
		watchdogPath: wd,
		writable:     isWritable(fans[0]),
		lastPct:      -1,
	}
}

func (d *clevoACPIDriver) readFans() []FanReading {
	if d == nil {
		return nil
	}
	out := make([]FanReading, 0, len(d.fanPaths))
	for i, p := range d.fanPaths {
		name := fmt.Sprintf("Fan %d", i+1)
		if i == 0 {
			name = "CPU Fan"
		} else if i == 1 {
			name = "GPU Fan"
		}
		pct := -1.0
		if v, err := readInt64File(p); err == nil && v >= 0 && v <= 100 {
			pct = float64(v)
		} else if d.manual && d.lastPct >= 0 {
			pct = float64(d.lastPct)
		}
		out = append(out, FanReading{
			Name:         name,
			Source:       "clevo_acpi",
			RPM:          -1,
			SpeedPct:     pct,
			Controllable: d.writable,
			ManualMode:   d.manual,
		})
	}
	return out
}

func (d *clevoACPIDriver) setSpeed(pct float64, now time.Time) error {
	if d == nil || !d.writable {
		return nil
	}
	shaped := int(math.Round(shapeClevoDutyPct(pct)))
	if d.manual && d.lastPct == shaped && now.Sub(d.lastWriteAt) < 2*time.Second {
		return nil
	}
	if !d.manual {
		if _, err := os.Stat(d.watchdogPath); err == nil {
			_ = os.WriteFile(d.watchdogPath, []byte("15000"), 0o644)
		}
	}
	val := strconv.Itoa(shaped)
	var firstErr error
	for _, p := range d.fanPaths {
		if err := os.WriteFile(p, []byte(val), 0o644); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		d.manual = true
		d.lastPct = shaped
		d.lastWriteAt = now
	}
	return firstErr
}

func (d *clevoACPIDriver) setAuto() error {
	if d == nil || !d.writable {
		return nil
	}
	var err error
	if _, statErr := os.Stat(d.releasePath); statErr == nil {
		err = os.WriteFile(d.releasePath, []byte("1"), 0o644)
	}
	d.manual = false
	d.lastPct = -1
	return err
}
