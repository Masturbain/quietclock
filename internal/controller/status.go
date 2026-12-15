package controller

import (
	"encoding/json"
	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/hardware"
	"os"
	"path/filepath"
	"time"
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
	FanTempC          float64                   `json:"fan_temp_c"` // smoothed temperature driving the curve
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

	if n := len(c.history); n > 0 && tel.Timestamp.Sub(c.history[n-1].Timestamp) < historyInterval-50*time.Millisecond {
		return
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

// PowerState is the small slice of state the desktop power-profile service needs.
type PowerState struct {
	Active      string
	AutoBattery bool
	Throttled   bool // thermally limited right now
	Profiles    config.PowerProfilesConfig
}

// PowerState returns it without copying history like Status does.
func (c *Controller) PowerState() PowerState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return PowerState{
		Active:      c.activeProfile,
		AutoBattery: c.cfg.AutoBatterySwitch,
		Throttled:   c.thermalPenaltyPct > 0 || c.fanEmergency,
		Profiles:    c.cfg.PowerProfiles,
	}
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
		FanTempC:          c.fan.smoothC,
		FanEmergency:      c.fanEmergency,
		FanPlatformActive: c.fanPlatformActive,
		Telemetry:         c.telemetry,
		History:           histCopy,
		LastError:         c.lastErr,
		ReadOnly:          c.readOnly,
		DemoMode:          c.demoMode,
	}
}
