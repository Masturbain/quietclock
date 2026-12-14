package controller

import (
	"fmt"
	"time"

	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/hardware"
)

// stepFanControlLocked runs one tick of fan control, including the
// non-negotiable thermal safety overrides.
func (c *Controller) stepFanControlLocked(tel hardware.Telemetry, prof config.Profile, now time.Time, dt float64) {
	temp := tel.PackageTempC
	if tel.GPUTempC > temp && tel.GPUTempC <= 115 {
		temp = tel.GPUTempC
	}
	if temp <= 0 {
		c.badTempTicks++
		if c.badTempTicks >= 10 {
			c.releaseFanLocked()
		}
		return
	}
	c.badTempTicks = 0

	r := c.fanResponse(prof)
	c.fan.observe(temp, dt, r.smoothingSec)
	// Take over from whatever the firmware was doing instead of dropping to 0%.
	if !c.fanManualActive && c.fan.applied == 0 && len(tel.Fans) > 0 && tel.Fans[0].SpeedPct > 0 {
		c.fan.force(tel.Fans[0].SpeedPct, r, now)
	}

	c.syncPlatformProfileLocked(tel, prof)
	direct := c.cfg.Fan.Enabled && c.cfg.Fan.Backend != "none"
	emergencyC, criticalC := c.cfg.Fan.EmergencyTempC, c.cfg.Fan.CriticalTempC

	c.fanEmergency = c.fan.emergency(temp, emergencyC, c.fanEmergency, now)
	if c.fanEmergency {
		c.fan.force(100, r, now)
		c.fanTargetPct, c.fanAppliedPct = 100, 100
		if direct {
			c.writeFanLocked(100, "emergency fan override")
		}
		return
	}

	if !direct {
		c.releaseFanLocked()
		return
	}

	// Critical zone: ramp past the profile's fan_max_pct up to 100%.
	if c.fan.fastC >= criticalC {
		base := clamp(evalFanCurve(prof.FanCurve, c.fan.smoothC), prof.FanMinPct, prof.FanMaxPct)
		switch prof.FanMode {
		case config.FanModeFixed:
			base = clamp(prof.FanFixedPct, prof.FanMinPct, prof.FanMaxPct)
		case config.FanModeAuto:
			base = 50
		}
		ratio := clamp((c.fan.fastC-criticalC)/max(1, emergencyC-criticalC), 0, 1)
		c.fanTargetPct = clamp(base+ratio*(100-base), 0, 100)
		c.fan.force(rampToward(c.fan.applied, c.fanTargetPct, fanFastRampPerSec*dt, r.rampDown*dt), r, now)
		c.fanAppliedPct = c.fan.applied
		c.writeFanLocked(c.fanAppliedPct, "critical fan control")
		return
	}

	switch prof.FanMode {
	case config.FanModeAuto:
		c.releaseFanLocked()
	case config.FanModeFixed:
		c.fanTargetPct = clamp(prof.FanFixedPct, prof.FanMinPct, prof.FanMaxPct)
		c.fan.force(rampToward(c.fan.applied, c.fanTargetPct, fanFastRampPerSec*dt, fanFastRampPerSec*dt), r, now)
		c.fanAppliedPct = c.fan.applied
		c.writeFanLocked(c.fanAppliedPct, "set fixed fan speed")
	default: // FanModeCurve
		c.fanTargetPct = clamp(evalFanCurve(prof.FanCurve, c.fan.smoothC), prof.FanMinPct, prof.FanMaxPct)
		c.fanAppliedPct = c.fan.follow(c.fanTargetPct, r, now, dt)
		c.writeFanLocked(c.fanAppliedPct, "set fan curve speed")
	}
}

func (c *Controller) fanResponse(prof config.Profile) fanResponse {
	return fanResponse{
		smoothingSec: prof.FanSmoothingSec,
		holdSec:      prof.FanHoldSec,
		rampUp:       prof.FanRampUpPctPerSec,
		rampDown:     prof.FanRampDownPctPerSec,
		minSpin:      min(c.cfg.Fan.MinSpinPct, max(prof.FanMaxPct, 1)),
	}
}

func (c *Controller) writeFanLocked(pct float64, what string) {
	if c.readOnly {
		return
	}
	if err := c.backend.SetFanSpeed(pct); err != nil && c.lastErr == "" {
		c.lastErr = fmt.Sprintf("%s: %v", what, err)
	}
	c.fanManualActive = true
}

// releaseFanLocked hands the fan back to the firmware.
func (c *Controller) releaseFanLocked() {
	c.fanEmergency = false
	c.fanTargetPct, c.fanAppliedPct = 0, 0
	c.fan.applied, c.fan.spinning = 0, false
	if !c.readOnly && c.fanManualActive {
		if err := c.backend.SetFanAuto(); err != nil && c.lastErr == "" {
			c.lastErr = fmt.Sprintf("set fan auto: %v", err)
		}
		c.fanManualActive = false
	}
}

func (c *Controller) syncPlatformProfileLocked(tel hardware.Telemetry, prof config.Profile) {
	if !c.readOnly && c.cfg.Fan.Enabled && c.cfg.Fan.SyncPlatformProfile && prof.PlatformProfile != "" {
		if active, err := c.backend.SetPlatformProfile(prof.PlatformProfile); err == nil && active != "" {
			c.fanPlatformActive = active
		}
	} else if tel.FanControl.PlatformProfile != "" {
		c.fanPlatformActive = tel.FanControl.PlatformProfile
	}
}

func evalFanCurve(points []config.FanCurvePoint, tempC float64) float64 {
	if len(points) == 0 {
		return 0
	}
	if tempC <= points[0].TempC {
		return points[0].SpeedPct
	}
	for i := 1; i < len(points); i++ {
		p0, p1 := points[i-1], points[i]
		if tempC <= p1.TempC {
			if p1.TempC <= p0.TempC {
				return p1.SpeedPct
			}
			t := (tempC - p0.TempC) / (p1.TempC - p0.TempC)
			return p0.SpeedPct + t*(p1.SpeedPct-p0.SpeedPct)
		}
	}
	return points[len(points)-1].SpeedPct
}
