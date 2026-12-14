package hardware

import (
	"os"
	"strconv"
	"strings"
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
