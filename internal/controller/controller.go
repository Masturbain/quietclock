package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/hardware"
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

// HistoryPoint is a compact telemetry sample for TUI graphs.
type HistoryPoint struct {
	Timestamp  time.Time `json:"timestamp"`
	TempC      float64   `json:"temp_c"`
	LoadPct    float64   `json:"load_pct"`
	AvgFreqMHz float64   `json:"avg_freq_mhz"`
	CapFreqMHz float64   `json:"cap_freq_mhz"`
	PowerWatts float64   `json:"power_watts"`
	FanRPM     int       `json:"fan_rpm"`
	FanPct     float64   `json:"fan_pct"`
}

// Status is the full live state returned to the TUI and CLI over IPC.
type Status struct {
	Version           string                    `json:"version"`
	ActiveProfile     string                    `json:"active_profile"`
	ProfileOrder      []string                  `json:"profile_order"`
	Profiles          map[string]config.Profile `json:"profiles"`
	FanConfig         config.FanConfig          `json:"fan_config"`
	Phase             Phase                     `json:"phase"`
	Paused            bool                      `json:"paused"`
	AutoBatterySwitch bool                      `json:"auto_battery_switch"`
	BatteryProfile    string                    `json:"battery_profile"`
	ACProfile         string                    `json:"ac_profile"`
	PCoreCapPct       float64                   `json:"p_core_cap_pct"`
	ECoreCapPct       float64                   `json:"e_core_cap_pct"`
	ThermalPenaltyPct float64                   `json:"thermal_penalty_pct"`
	SustainedLoadMS   int64                     `json:"sustained_load_ms"`
	FanMode           config.FanMode            `json:"fan_mode"`
	FanTargetPct      float64                   `json:"fan_target_pct"`
	FanAppliedPct     float64                   `json:"fan_applied_pct"`
	FanEmergency      bool                      `json:"fan_emergency"`
	FanPlatformActive string                    `json:"fan_platform_active"`
	Telemetry         hardware.Telemetry        `json:"telemetry"`
	History           []HistoryPoint            `json:"history"`
	LastError         string                    `json:"last_error,omitempty"`
	ReadOnly          bool                      `json:"read_only"`
	DemoMode          bool                      `json:"demo_mode"`
}

type persistedState struct {
	ActiveProfile     string `json:"active_profile"`
	AutoBatterySwitch bool   `json:"auto_battery_switch"`
}

const maxHistoryLen = 60

// Controller runs the closed-loop dynamic clock, EPP, turbo, thermal, and fan algorithm.
type Controller struct {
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
	fanFilteredTempC  float64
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
		history:       make([]HistoryPoint, 0, maxHistoryLen),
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

func (c *Controller) loadPersistedState() {
	if c.cfg.StatePath == "" {
		return
	}
	data, err := os.ReadFile(c.cfg.StatePath)
	if err != nil {
		return
	}
	var st persistedState
	if err := json.Unmarshal(data, &st); err != nil {
		return
	}
	if _, ok := c.cfg.Profiles[st.ActiveProfile]; ok {
		c.activeProfile = st.ActiveProfile
	}
	c.cfg.AutoBatterySwitch = st.AutoBatterySwitch
}

func (c *Controller) savePersistedStateLocked() {
	if c.cfg.StatePath == "" || c.readOnly || c.demoMode {
		return
	}
	st := persistedState{
		ActiveProfile:     c.activeProfile,
		AutoBatterySwitch: c.cfg.AutoBatterySwitch,
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(c.cfg.StatePath), 0o755)
	_ = os.WriteFile(c.cfg.StatePath, data, 0o644)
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
	c.stepFanControlLocked(tel, prof, dt)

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

func (c *Controller) stepFanControlLocked(tel hardware.Telemetry, prof config.Profile, dt float64) {
	effectiveTemp := tel.PackageTempC
	if tel.GPUTempC > effectiveTemp && tel.GPUTempC <= 115 {
		effectiveTemp = tel.GPUTempC
	}
	if effectiveTemp <= 0 {
		c.badTempTicks++
		if c.badTempTicks >= 10 {
			c.fanEmergency = false
			c.fanTargetPct = 0
			c.fanAppliedPct = 0
			if !c.readOnly && c.fanManualActive {
				_ = c.backend.SetFanAuto()
				c.fanManualActive = false
			}
		}
		return
	}
	c.badTempTicks = 0

	// Asymmetric thermal filter: responds smoothly on heat-up, resists rapid spin-down hunting.
	if c.fanFilteredTempC <= 0 {
		c.fanFilteredTempC = effectiveTemp
	} else if effectiveTemp > c.fanFilteredTempC {
		alpha := clamp(dt/1.5, 0.15, 0.6)
		c.fanFilteredTempC += (effectiveTemp - c.fanFilteredTempC) * alpha
	} else if effectiveTemp < c.fanFilteredTempC-c.cfg.Fan.HysteresisC {
		targetFilt := effectiveTemp + c.cfg.Fan.HysteresisC*0.5
		alpha := clamp(dt/2.0, 0.12, 0.5)
		c.fanFilteredTempC += (targetFilt - c.fanFilteredTempC) * alpha
	}

	// Sync ACPI platform_profile if enabled.
	if !c.readOnly && c.cfg.Fan.Enabled && c.cfg.Fan.SyncPlatformProfile && prof.PlatformProfile != "" {
		if active, err := c.backend.SetPlatformProfile(prof.PlatformProfile); err == nil && active != "" {
			c.fanPlatformActive = active
		}
	} else if tel.FanControl.PlatformProfile != "" {
		c.fanPlatformActive = tel.FanControl.PlatformProfile
	}

	// Emergency thermal override (non-negotiable safety net).
	emergTemp := c.cfg.Fan.EmergencyTempC
	critTemp := c.cfg.Fan.CriticalTempC
	enterEmerg := effectiveTemp >= emergTemp
	stayEmerg := c.fanEmergency && effectiveTemp > emergTemp-5.0
	if enterEmerg || stayEmerg {
		c.fanEmergency = true
		c.fanTargetPct = 100
		c.fanAppliedPct = 100
		if !c.readOnly && c.cfg.Fan.Enabled && c.cfg.Fan.Backend != "none" {
			if err := c.backend.SetFanSpeed(100); err != nil && c.lastErr == "" {
				c.lastErr = fmt.Sprintf("emergency fan override: %v", err)
			}
			c.fanManualActive = true
		}
		return
	}
	c.fanEmergency = false

	if !c.cfg.Fan.Enabled || c.cfg.Fan.Backend == "none" {
		c.fanTargetPct = 0
		c.fanAppliedPct = 0
		if !c.readOnly && c.fanManualActive {
			_ = c.backend.SetFanAuto()
			c.fanManualActive = false
		}
		return
	}

	// Critical zone: linearly ramp past profile fan_max_pct up to 100%.
	if effectiveTemp >= critTemp {
		basePct := clamp(evalFanCurve(prof.FanCurve, c.fanFilteredTempC), prof.FanMinPct, prof.FanMaxPct)
		if prof.FanMode == config.FanModeFixed {
			basePct = clamp(prof.FanFixedPct, prof.FanMinPct, prof.FanMaxPct)
		} else if prof.FanMode == config.FanModeAuto {
			basePct = 50.0
		}
		ratio := clamp((effectiveTemp-critTemp)/math.Max(1.0, emergTemp-critTemp), 0, 1)
		c.fanTargetPct = clamp(basePct+ratio*(100.0-basePct), 0, 100)
		c.fanAppliedPct = rampToward(c.fanAppliedPct, c.fanTargetPct, c.cfg.Fan.RampUpPctPerSec*dt, c.cfg.Fan.RampDownPctPerSec*dt)
		if !c.readOnly {
			if err := c.backend.SetFanSpeed(c.fanAppliedPct); err != nil && c.lastErr == "" {
				c.lastErr = fmt.Sprintf("critical fan control: %v", err)
			}
			c.fanManualActive = true
		}
		return
	}

	// Normal profile-driven fan control.
	switch prof.FanMode {
	case config.FanModeAuto:
		c.fanTargetPct = 0
		c.fanAppliedPct = 0
		if !c.readOnly && c.fanManualActive {
			if err := c.backend.SetFanAuto(); err != nil && c.lastErr == "" {
				c.lastErr = fmt.Sprintf("set fan auto: %v", err)
			}
			c.fanManualActive = false
		}
	case config.FanModeFixed:
		c.fanTargetPct = clamp(prof.FanFixedPct, prof.FanMinPct, prof.FanMaxPct)
		c.fanAppliedPct = rampToward(c.fanAppliedPct, c.fanTargetPct, c.cfg.Fan.RampUpPctPerSec*dt, c.cfg.Fan.RampDownPctPerSec*dt)
		if !c.readOnly {
			if err := c.backend.SetFanSpeed(c.fanAppliedPct); err != nil && c.lastErr == "" {
				c.lastErr = fmt.Sprintf("set fixed fan speed: %v", err)
			}
			c.fanManualActive = true
		}
	default: // FanModeCurve
		curvePct := evalFanCurve(prof.FanCurve, c.fanFilteredTempC)
		c.fanTargetPct = clamp(curvePct, prof.FanMinPct, prof.FanMaxPct)
		c.fanAppliedPct = rampToward(c.fanAppliedPct, c.fanTargetPct, c.cfg.Fan.RampUpPctPerSec*dt, c.cfg.Fan.RampDownPctPerSec*dt)
		if !c.readOnly {
			if err := c.backend.SetFanSpeed(c.fanAppliedPct); err != nil && c.lastErr == "" {
				c.lastErr = fmt.Sprintf("set fan curve speed: %v", err)
			}
			c.fanManualActive = true
		}
	}
}

func evalFanCurve(points []config.FanCurvePoint, tempC float64) float64 {
	if len(points) == 0 {
		return 0
	}
	if tempC <= points[0].TempC {
		return points[0].SpeedPct
	}
	last := points[len(points)-1]
	if tempC >= last.TempC {
		return last.SpeedPct
	}
	for i := 1; i < len(points); i++ {
		p0 := points[i-1]
		p1 := points[i]
		if tempC <= p1.TempC {
			if p1.TempC <= p0.TempC {
				return p1.SpeedPct
			}
			t := (tempC - p0.TempC) / (p1.TempC - p0.TempC)
			return p0.SpeedPct + t*(p1.SpeedPct-p0.SpeedPct)
		}
	}
	return last.SpeedPct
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

func (c *Controller) appendHistoryLocked(tel hardware.Telemetry) {
	var sumCur, sumCap float64
	if len(tel.Cores) > 0 {
		for _, core := range tel.Cores {
			sumCur += float64(core.CurFreqKHz) / 1000.0
			sumCap += float64(core.CapFreqKHz) / 1000.0
		}
		sumCur /= float64(len(tel.Cores))
		sumCap /= float64(len(tel.Cores))
	}
	maxRPM := -1
	maxPct := -1.0
	for _, f := range tel.Fans {
		if f.RPM > maxRPM {
			maxRPM = f.RPM
		}
		if f.SpeedPct > maxPct {
			maxPct = f.SpeedPct
		}
	}
	if maxRPM < 0 {
		maxRPM = 0
	}
	if maxPct < 0 {
		if c.fanManualActive {
			maxPct = c.fanAppliedPct
		} else {
			maxPct = 0
		}
	}

	pt := HistoryPoint{
		Timestamp:  tel.Timestamp,
		TempC:      tel.PackageTempC,
		LoadPct:    tel.TotalLoadPct,
		AvgFreqMHz: sumCur,
		CapFreqMHz: sumCap,
		PowerWatts: tel.RAPL.PowerWatts,
		FanRPM:     maxRPM,
		FanPct:     maxPct,
	}
	if len(c.history) >= maxHistoryLen {
		copy(c.history, c.history[1:])
		c.history[len(c.history)-1] = pt
	} else {
		c.history = append(c.history, pt)
	}
}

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
	return c.cfg.AutoBatterySwitch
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

// Status returns a deep-copied snapshot of the live controller state.
func (c *Controller) Status() Status {
	c.mu.RLock()
	defer c.mu.RUnlock()

	profilesCopy := make(map[string]config.Profile, len(c.cfg.Profiles))
	for k, v := range c.cfg.Profiles {
		pCopy := v
		if len(v.FanCurve) > 0 {
			pCopy.FanCurve = append([]config.FanCurvePoint(nil), v.FanCurve...)
		}
		profilesCopy[k] = pCopy
	}
	histCopy := make([]HistoryPoint, len(c.history))
	copy(histCopy, c.history)

	var sustainedMS int64
	if !c.highLoadSince.IsZero() && !c.lastTick.IsZero() {
		sustainedMS = c.lastTick.Sub(c.highLoadSince).Milliseconds()
		if sustainedMS < 0 {
			sustainedMS = 0
		}
	}

	prof := c.cfg.Profiles[c.activeProfile]

	return Status{
		Version:           c.version,
		ActiveProfile:     c.activeProfile,
		ProfileOrder:      c.cfg.ProfileNames(),
		Profiles:          profilesCopy,
		FanConfig:         c.cfg.Fan,
		Phase:             c.phase,
		Paused:            c.paused,
		AutoBatterySwitch: c.cfg.AutoBatterySwitch,
		BatteryProfile:    c.cfg.BatteryProfile,
		ACProfile:         c.cfg.ACProfile,
		PCoreCapPct:       c.pAppliedPct,
		ECoreCapPct:       c.eAppliedPct,
		ThermalPenaltyPct: c.thermalPenaltyPct,
		SustainedLoadMS:   sustainedMS,
		FanMode:           prof.FanMode,
		FanTargetPct:      c.fanTargetPct,
		FanAppliedPct:     c.fanAppliedPct,
		FanEmergency:      c.fanEmergency,
		FanPlatformActive: c.fanPlatformActive,
		Telemetry:         c.telemetry,
		History:           histCopy,
		LastError:         c.lastErr,
		ReadOnly:          c.readOnly,
		DemoMode:          c.demoMode,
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
