package controller

import (
	"context"
	"fmt"
	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/hardware"
	"math"
	"sync"
	"time"
)

// Phase describes the controller's live dynamic scaling state.
type Phase string

const (
	PhaseCruise    Phase = "CRUISE"
	PhaseArming    Phase = "ARMING"
	PhaseBoost     Phase = "BOOST"
	PhaseThermal   Phase = "THERMAL"
	PhaseEmergency Phase = "EMERGENCY"
	PhasePaused    Phase = "PAUSED"
)

// historyWindow is how far back the graph reaches. Samples are kept at the
// poll rate and resampled per request, so a graph can use one point per
// terminal column whatever the terminal width.
const historyWindow = 240 * time.Second

// Controller runs the closed-loop dynamic clock, EPP, turbo, thermal, and fan algorithm.
type Controller struct {
	changed       chan struct{} // pinged when the profile or auto-battery setting changes
	mu            sync.RWMutex
	cfg           *config.Config
	cfgPath       string
	backend       hardware.Backend
	version       string
	readOnly      bool
	demoMode      bool
	initialSnap   hardware.Snapshot
	hasSnap       bool
	activeProfile string
	lastACProfile string
	paused        bool

	phase             Phase
	pTargetPct        float64
	eTargetPct        float64
	pAppliedPct       float64
	eAppliedPct       float64
	thermalPenaltyPct float64
	highLoadSince     time.Time
	lowLoadSince      time.Time
	boostActive       bool
	lastTick          time.Time
	lastOnAC          *bool

	// Fan controller state
	fan               fanGovernor
	fanTargetPct      float64
	fanAppliedPct     float64
	fanEmergency      bool
	fanPlatformActive string
	badTempTicks      int
	fanManualActive   bool

	telemetry hardware.Telemetry
	history   []HistoryPoint
	lastErr   string
}

// New creates a Controller using the given config and hardware backend.
func New(cfg *config.Config, cfgPath string, backend hardware.Backend, version string, readOnly, demoMode bool) (*Controller, error) {
	c := &Controller{
		cfg:           cfg,
		cfgPath:       cfgPath,
		backend:       backend,
		version:       version,
		readOnly:      readOnly,
		demoMode:      demoMode,
		activeProfile: cfg.DefaultProfile,
		lastACProfile: cfg.ACProfile,
		phase:         PhaseCruise,
		changed:       make(chan struct{}, 1),
		history:       make([]HistoryPoint, 0, 1024),
	}
	if c.lastACProfile == "" {
		c.lastACProfile = cfg.DefaultProfile
	}

	c.loadPersistedState()

	if !readOnly {
		snap, err := backend.Snapshot()
		if err == nil {
			c.initialSnap = snap
			c.hasSnap = true
		}
	}

	p := c.cfg.Profiles[c.activeProfile]
	c.pTargetPct = p.PCoreCruisePct
	c.eTargetPct = p.ECoreCruisePct
	c.pAppliedPct = p.PCoreCruisePct
	c.eAppliedPct = p.ECoreCruisePct

	return c, nil
}

// Run executes the control loop until ctx is canceled, restoring hardware on exit.
func (c *Controller) Run(ctx context.Context) {
	// Immediate initial tick
	c.Step(time.Now())

	interval := time.Duration(c.cfg.PollIntervalMS) * time.Millisecond
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			c.Shutdown()
			return
		case now := <-ticker.C:
			c.Step(now)
		}
	}
}

// Shutdown restores original hardware settings if configured.
func (c *Controller) Shutdown() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fanManualActive = false
	c.fanEmergency = false
	if !c.readOnly && c.cfg.RestoreOnExit && c.hasSnap {
		_ = c.backend.Restore(c.initialSnap)
	} else if !c.readOnly {
		_ = c.backend.SetFanAuto()
	}
}

// Step performs a single deterministic control tick (exported for unit tests).
func (c *Controller) Step(now time.Time) {
	tel, err := c.backend.ReadTelemetry()

	c.mu.Lock()
	defer c.mu.Unlock()

	if err != nil {
		c.lastErr = err.Error()
		return
	}
	c.lastErr = ""
	c.telemetry = tel

	dt := 0.3
	if !c.lastTick.IsZero() {
		dt = now.Sub(c.lastTick).Seconds()
		if dt <= 0 || dt > 5.0 {
			dt = float64(c.cfg.PollIntervalMS) / 1000.0
		}
	}
	c.lastTick = now

	// Handle AC / Battery automatic profile switching on power state transitions.
	if c.cfg.AutoBatterySwitch && tel.Power.HasBattery {
		if c.lastOnAC == nil {
			v := tel.Power.OnAC
			c.lastOnAC = &v
			if !tel.Power.OnAC && c.cfg.BatteryProfile != "" && c.activeProfile != c.cfg.BatteryProfile {
				if _, ok := c.cfg.Profiles[c.cfg.BatteryProfile]; ok {
					c.switchProfileLocked(c.cfg.BatteryProfile, false)
				}
			}
		} else if *c.lastOnAC != tel.Power.OnAC {
			v := tel.Power.OnAC
			c.lastOnAC = &v
			if !tel.Power.OnAC && c.cfg.BatteryProfile != "" {
				if _, ok := c.cfg.Profiles[c.cfg.BatteryProfile]; ok {
					c.switchProfileLocked(c.cfg.BatteryProfile, false)
				}
			} else if tel.Power.OnAC {
				target := c.lastACProfile
				if target == "" {
					target = c.cfg.ACProfile
				}
				if _, ok := c.cfg.Profiles[target]; ok {
					c.switchProfileLocked(target, false)
				}
			}
		}
	}

	prof := c.cfg.Profiles[c.activeProfile]

	if c.paused {
		c.phase = PhasePaused
		c.pAppliedPct = 100
		c.eAppliedPct = 100
		c.thermalPenaltyPct = 0
		c.fanEmergency = false
		c.fanManualActive = false
		c.fan = fanGovernor{}
		c.appendHistoryLocked(tel)
		return
	}

	// 1. Sustained-load detection (filters micro-bursts so fans don't rev on noise).
	heavyLoad := tel.TotalLoadPct >= prof.BoostLoadPct || tel.MaxCoreLoad >= prof.SingleCoreBoostPct
	if heavyLoad {
		c.lowLoadSince = time.Time{}
		if c.highLoadSince.IsZero() {
			c.highLoadSince = now
		}
		elapsedMS := now.Sub(c.highLoadSince).Milliseconds()
		if elapsedMS >= int64(prof.BoostDelayMS) {
			c.boostActive = true
		}
	} else {
		c.highLoadSince = time.Time{}
		if c.boostActive {
			if c.lowLoadSince.IsZero() {
				c.lowLoadSince = now
			}
			if now.Sub(c.lowLoadSince).Milliseconds() >= int64(prof.CooldownDelayMS) {
				c.boostActive = false
			}
		}
	}

	// 2. Smoothly ramp target P-core and E-core ceilings between Cruise and Boost.
	wantP := prof.PCoreCruisePct
	wantE := prof.ECoreCruisePct
	if c.boostActive {
		wantP = prof.PCoreBoostPct
		wantE = prof.ECoreBoostPct
	}
	c.pTargetPct = rampToward(c.pTargetPct, wantP, prof.RampUpPctPerSec*dt, prof.RampDownPctPerSec*dt)
	c.eTargetPct = rampToward(c.eTargetPct, wantE, prof.RampUpPctPerSec*dt, prof.RampDownPctPerSec*dt)

	// 3. Closed-loop Thermal Envelope Guard: step down ceiling before noisy fan curve triggers.
	temp := tel.PackageTempC
	if temp > 0 {
		if temp > prof.TargetTempC {
			excess := temp - prof.TargetTempC
			step := (2.5 + excess*1.8) * dt * 2.5
			c.thermalPenaltyPct = math.Min(70.0, c.thermalPenaltyPct+step)
		} else if temp < prof.TargetTempC-prof.HysteresisC {
			recoverStep := 8.0 * dt
			c.thermalPenaltyPct = math.Max(0.0, c.thermalPenaltyPct-recoverStep)
		}
	}

	// 4. Fan Curve Engine + Non-Negotiable Thermal Safety Override.
	c.stepFanControlLocked(tel, prof, now, dt)

	if c.fanEmergency {
		c.thermalPenaltyPct = 70.0
	}

	// 5. Compute effective CPU ceilings (E-cores need less thermal penalty than P-cores).
	c.pAppliedPct = clamp(c.pTargetPct-c.thermalPenaltyPct, prof.MinFreqPct, prof.PCoreBoostPct)
	c.eAppliedPct = clamp(c.eTargetPct-c.thermalPenaltyPct*0.65, prof.MinFreqPct, prof.ECoreBoostPct)

	// 6. Determine display phase.
	switch {
	case c.fanEmergency:
		c.phase = PhaseEmergency
	case c.thermalPenaltyPct >= 2.0:
		c.phase = PhaseThermal
	case c.boostActive:
		c.phase = PhaseBoost
	case !c.highLoadSince.IsZero() && prof.BoostDelayMS > 0:
		c.phase = PhaseArming
	default:
		c.phase = PhaseCruise
	}

	// 7. Apply CPU controls to hardware (if writable).
	if !c.readOnly {
		c.applyHardwareLocked(tel, prof)
	}

	c.appendHistoryLocked(tel)
}

func (c *Controller) applyHardwareLocked(tel hardware.Telemetry, prof config.Profile) {
	// Turbo control
	turbo := true
	switch prof.TurboMode {
	case config.TurboOff:
		turbo = false
	case config.TurboDynamic:
		turbo = c.boostActive && c.thermalPenaltyPct < 15.0
	case config.TurboOn:
		turbo = true
	}
	if err := c.backend.SetTurbo(turbo); err != nil {
		c.lastErr = fmt.Sprintf("set turbo: %v", err)
	}

	// EPP selection
	epp := prof.EPP
	if c.boostActive && prof.BoostEPP != "" && c.thermalPenaltyPct < 10.0 {
		epp = prof.BoostEPP
	}

	// Per-core frequency ceiling & EPP
	for _, core := range tel.Cores {
		pct := c.pAppliedPct
		if core.Type == hardware.CoreE {
			pct = c.eAppliedPct
		}
		targetKHz := int64(float64(core.MaxFreqKHz) * (pct / 100.0))
		if targetKHz < core.MinFreqKHz {
			targetKHz = core.MinFreqKHz
		}
		if err := c.backend.SetCoreMaxFreq(core.ID, targetKHz); err != nil && c.lastErr == "" {
			c.lastErr = fmt.Sprintf("cpu%d max freq: %v", core.ID, err)
		}
		if epp != "" {
			_ = c.backend.SetCoreEPP(core.ID, epp)
		}
	}

	// RAPL PL1 / PL2 limits
	if prof.PL1Watts > 0 || prof.PL2Watts > 0 {
		_ = c.backend.SetRAPLLimits(prof.PL1Watts, prof.PL2Watts)
	}
}

func rampToward(cur, target, maxUp, maxDown float64) float64 {
	if target > cur {
		if target-cur <= maxUp {
			return target
		}
		return cur + maxUp
	}
	if cur-target <= maxDown {
		return target
	}
	return cur - maxDown
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
