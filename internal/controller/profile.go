package controller

import (
	"fmt"
	"github.com/Masturbain/quietclock/internal/config"
	"time"
)

// SetProfile switches the active profile immediately.
func (c *Controller) SetProfile(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.cfg.Profiles[name]; !ok {
		return fmt.Errorf("unknown profile %q", name)
	}
	c.switchProfileLocked(name, true)
	return nil
}

func (c *Controller) switchProfileLocked(name string, userInitiated bool) {
	c.activeProfile = name
	if userInitiated && c.telemetry.Power.OnAC {
		c.lastACProfile = name
	}
	p := c.cfg.Profiles[name]
	c.pTargetPct = p.PCoreCruisePct
	c.eTargetPct = p.ECoreCruisePct
	c.pAppliedPct = p.PCoreCruisePct
	c.eAppliedPct = p.ECoreCruisePct
	c.thermalPenaltyPct = 0
	// A new profile should take effect now, not after the old fan hold.
	c.fan.holdUntil = time.Time{}
	c.boostActive = false
	c.highLoadSince = time.Time{}
	c.lowLoadSince = time.Time{}
	c.paused = false
	c.phase = PhaseCruise
	if !c.readOnly && len(c.telemetry.Cores) > 0 {
		c.applyHardwareLocked(c.telemetry, p)
	}
	if !c.readOnly && c.cfg.Fan.Enabled && c.cfg.Fan.SyncPlatformProfile && p.PlatformProfile != "" {
		if active, err := c.backend.SetPlatformProfile(p.PlatformProfile); err == nil && active != "" {
			c.fanPlatformActive = active
		}
	}
	if !c.readOnly && p.FanMode == config.FanModeAuto && c.fanManualActive {
		_ = c.backend.SetFanAuto()
		c.fanManualActive = false
	}
	c.savePersistedStateLocked()
	c.notifyLocked()
}

// TuneActiveProfile live-adjusts target temperature, P-core cruise ceiling, or fan limit.
func (c *Controller) TuneActiveProfile(tempDeltaC, cruiseDeltaPct, fanDeltaPct float64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.cfg.Profiles[c.activeProfile]
	if tempDeltaC != 0 {
		p.TargetTempC = clamp(p.TargetTempC+tempDeltaC, 45, 95)
	}
	if cruiseDeltaPct != 0 {
		p.PCoreCruisePct = clamp(p.PCoreCruisePct+cruiseDeltaPct, p.MinFreqPct, 100)
		if p.PCoreBoostPct < p.PCoreCruisePct {
			p.PCoreBoostPct = p.PCoreCruisePct
		}
		if !c.boostActive {
			c.pTargetPct = p.PCoreCruisePct
		}
	}
	if fanDeltaPct != 0 {
		if p.FanMode == config.FanModeFixed {
			p.FanFixedPct = clamp(p.FanFixedPct+fanDeltaPct, 0, 100)
			if p.FanMaxPct < p.FanFixedPct {
				p.FanMaxPct = p.FanFixedPct
			}
			if p.FanMinPct > p.FanFixedPct {
				p.FanMinPct = p.FanFixedPct
			}
		} else {
			p.FanMaxPct = clamp(p.FanMaxPct+fanDeltaPct, p.FanMinPct, 100)
		}
	}
	c.cfg.Profiles[c.activeProfile] = p
	return nil
}

// SetFanMode changes the active profile's fan mode (curve, auto, fixed) and optional fixed percentage.
func (c *Controller) SetFanMode(mode config.FanMode, fixedPct *float64) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	switch mode {
	case config.FanModeCurve, config.FanModeAuto, config.FanModeFixed:
	default:
		return fmt.Errorf("invalid fan mode %q (expected curve, auto, or fixed)", mode)
	}

	p := c.cfg.Profiles[c.activeProfile]
	p.FanMode = mode
	if fixedPct != nil {
		pct := clamp(*fixedPct, 0, 100)
		p.FanFixedPct = pct
		if p.FanMaxPct < pct {
			p.FanMaxPct = pct
		}
		if p.FanMinPct > pct {
			p.FanMinPct = pct
		}
	}
	c.cfg.Profiles[c.activeProfile] = p

	if mode == config.FanModeAuto && !c.readOnly {
		_ = c.backend.SetFanAuto()
		c.fanManualActive = false
		c.fanTargetPct = 0
		c.fanAppliedPct = 0
	}
	return nil
}

// CycleFanMode cycles the active profile's fan mode: curve -> fixed -> auto -> curve.
func (c *Controller) CycleFanMode() (config.FanMode, error) {
	c.mu.Lock()
	p := c.cfg.Profiles[c.activeProfile]
	var next config.FanMode
	switch p.FanMode {
	case config.FanModeCurve:
		next = config.FanModeFixed
	case config.FanModeFixed:
		next = config.FanModeAuto
	default:
		next = config.FanModeCurve
	}
	c.mu.Unlock()

	if err := c.SetFanMode(next, nil); err != nil {
		return "", err
	}
	return next, nil
}

// SetFanMax sets the active profile's maximum fan ceiling (0..100%).
func (c *Controller) SetFanMax(pct float64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	pct = clamp(pct, 0, 100)
	p := c.cfg.Profiles[c.activeProfile]
	p.FanMaxPct = pct
	if p.FanMinPct > pct {
		p.FanMinPct = pct
	}
	c.cfg.Profiles[c.activeProfile] = p
	return nil
}

// SetPaused toggles pausing dynamic control (restoring stock hardware clocks and fans while paused).
func (c *Controller) SetPaused(paused bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.paused == paused {
		return nil
	}
	c.paused = paused
	if paused {
		c.phase = PhasePaused
		c.fanManualActive = false
		c.fanEmergency = false
		if !c.readOnly && c.hasSnap {
			_ = c.backend.Restore(c.initialSnap)
		}
	} else {
		p := c.cfg.Profiles[c.activeProfile]
		c.phase = PhaseCruise
		c.pTargetPct = p.PCoreCruisePct
		c.eTargetPct = p.ECoreCruisePct
		c.thermalPenaltyPct = 0
	}
	return nil
}

// ToggleAutoBattery enables or disables automatic battery profile switching.
func (c *Controller) ToggleAutoBattery() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.AutoBatterySwitch = !c.cfg.AutoBatterySwitch
	c.savePersistedStateLocked()
	c.notifyLocked()
	return c.cfg.AutoBatterySwitch
}

// Changed delivers a ping whenever the active profile or auto-battery setting
// changes, so integrations can react at once instead of polling.
func (c *Controller) Changed() <-chan struct{} { return c.changed }

func (c *Controller) notifyLocked() {
	select {
	case c.changed <- struct{}{}:
	default: // a ping is already pending
	}
}

// SetAutoBattery enables or disables automatic battery profile switching.
func (c *Controller) SetAutoBattery(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.AutoBatterySwitch = on
	c.savePersistedStateLocked()
	c.notifyLocked()
}

// SaveConfig persists any live-tuned profile changes back to config.toml.
func (c *Controller) SaveConfig() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfgPath == "" || c.demoMode {
		return nil
	}
	c.cfg.DefaultProfile = c.activeProfile
	return c.cfg.Save(c.cfgPath)
}
