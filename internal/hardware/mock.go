package hardware

import (
	"math"
	"sync"
	"time"
)

// MockBackend simulates a 12th Gen Intel Core i5-1240P laptop (4P/8T + 8E = 16 CPUs)
// with realistic thermal inertia, power draw, direct PWM fan control, and workload patterns.
type MockBackend struct {
	mu              sync.Mutex
	Model           string
	Cores           []CoreInfo
	TurboEnabled    bool
	PackageTempC    float64
	AmbientTempC    float64
	PL1Watts        float64
	PL2Watts        float64
	PowerWatts      float64
	FanRPM          int
	FanManual       bool
	FanTargetPct    float64
	PlatformProfile string
	PlatformChoices []string
	OnAC            bool
	BatteryPct      int

	// Workload simulation controls
	AutoWorkload bool
	ManualLoad   float64 // used when AutoWorkload is false (0..100)
	ManualSingle float64 // hottest core load when AutoWorkload is false (0..100)
	ManualTempC  float64 // if > 0, overrides simulated temp directly (for deterministic unit tests)
	startTime    time.Time
}

// NewMockBackend returns a realistic 12th Gen Intel Core i5-1240P simulator.
func NewMockBackend(autoWorkload bool) *MockBackend {
	cores := make([]CoreInfo, 0, 16)
	// 8 logical P-core threads (4 physical P-cores, 400 MHz - 4.4 GHz)
	for i := 0; i < 8; i++ {
		cores = append(cores, CoreInfo{
			ID:         i,
			Type:       CoreP,
			MinFreqKHz: 400000,
			MaxFreqKHz: 4400000,
			CurFreqKHz: 1800000,
			CapFreqKHz: 4400000,
			EPP:        "balance_power",
			Governor:   "powersave",
		})
	}
	// 8 E-cores (400 MHz - 3.3 GHz)
	for i := 8; i < 16; i++ {
		cores = append(cores, CoreInfo{
			ID:         i,
			Type:       CoreE,
			MinFreqKHz: 400000,
			MaxFreqKHz: 3300000,
			CurFreqKHz: 1400000,
			CapFreqKHz: 3300000,
			EPP:        "balance_power",
			Governor:   "powersave",
		})
	}
	return &MockBackend{
		Model:           "12th Gen Intel(R) Core(TM) i5-1240P (Simulated)",
		Cores:           cores,
		TurboEnabled:    true,
		PackageTempC:    44.0,
		AmbientTempC:    36.0,
		PL1Watts:        28.0,
		PL2Watts:        64.0,
		PowerWatts:      7.5,
		FanRPM:          0,
		PlatformProfile: "balanced",
		PlatformChoices: []string{"low-power", "quiet", "balanced", "performance"},
		OnAC:            true,
		BatteryPct:      82,
		AutoWorkload:    autoWorkload,
		startTime:       time.Now(),
	}
}

func (m *MockBackend) ReadTelemetry() (Telemetry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now()
	totalLoad := m.ManualLoad
	maxSingle := m.ManualSingle

	if m.AutoWorkload {
		elapsed := now.Sub(m.startTime).Seconds()
		// Realistic laptop cycle:
		// 0..10s: idle + tiny 300ms browser spikes
		// 10..22s: sustained compile/build workload (65-80% load)
		// 22..32s: cooldown & light browsing
		phase := math.Mod(elapsed, 32.0)
		switch {
		case phase < 10.0:
			totalLoad = 9.0 + 4.0*math.Sin(elapsed*1.7)
			maxSingle = 20.0
			// Periodic brief 0.4s micro-spikes (browser tab / electron redraw)
			if math.Mod(phase, 3.0) < 0.45 {
				totalLoad = 48.0
				maxSingle = 85.0
			}
		case phase < 22.0:
			totalLoad = 68.0 + 10.0*math.Sin(elapsed*2.3)
			maxSingle = 94.0
		default:
			totalLoad = 12.0 + 5.0*math.Cos(elapsed*1.3)
			maxSingle = 26.0
		}
	}

	// Update per-core frequencies and loads respecting CapFreqKHz & TurboEnabled.
	var freqRatioSum float64
	for i := range m.Cores {
		c := &m.Cores[i]
		if i == 0 && maxSingle > totalLoad {
			c.LoadPct = maxSingle
		} else if c.Type == CoreP {
			c.LoadPct = clampF(totalLoad*(0.9+0.25*math.Sin(float64(i)+float64(now.UnixMilli())/900.0)), 1, 100)
		} else {
			c.LoadPct = clampF(totalLoad*(0.75+0.25*math.Cos(float64(i)+float64(now.UnixMilli())/1100.0)), 1, 100)
		}

		effectiveCap := c.CapFreqKHz
		if !m.TurboEnabled {
			noTurboMax := int64(float64(c.MaxFreqKHz) * 0.45)
			if effectiveCap > noTurboMax {
				effectiveCap = noTurboMax
			}
		}

		demand := c.MinFreqKHz + int64(float64(c.MaxFreqKHz-c.MinFreqKHz)*math.Pow(c.LoadPct/100.0, 0.7))
		if demand > effectiveCap {
			demand = effectiveCap
		}
		if demand < c.MinFreqKHz {
			demand = c.MinFreqKHz
		}
		c.CurFreqKHz = demand
		freqRatioSum += float64(c.CurFreqKHz) / float64(c.MaxFreqKHz)
	}

	avgFreqRatio := freqRatioSum / float64(len(m.Cores))
	rawWatts := 4.5 + (totalLoad/100.0)*52.0*math.Pow(avgFreqRatio, 1.85)
	if m.PL1Watts > 0 && rawWatts > m.PL1Watts*1.15 {
		rawWatts = m.PL1Watts*1.05 + (rawWatts-m.PL1Watts)*0.15
	}
	m.PowerWatts = m.PowerWatts*0.6 + rawWatts*0.4

	if m.ManualTempC > 0 {
		m.PackageTempC = m.ManualTempC
	} else {
		coolingFactor := 1.0 + float64(m.FanRPM)/5500.0
		eqTemp := m.AmbientTempC + (m.PowerWatts*1.65)/coolingFactor
		m.PackageTempC += (eqTemp - m.PackageTempC) * 0.18
	}

	targetRPM := 0
	if m.FanManual {
		if m.FanTargetPct > 0.5 {
			targetRPM = int(1200 + (m.FanTargetPct/100.0)*4200.0)
		}
	} else {
		// Laptop EC fan curve: silent below 56C, audible ramp 58-70C, loud 75C+
		switch {
		case m.PackageTempC < 56:
			targetRPM = 0
		case m.PackageTempC < 65:
			targetRPM = int(1400 + (m.PackageTempC-56)*140)
		case m.PackageTempC < 78:
			targetRPM = int(2660 + (m.PackageTempC-65)*160)
		default:
			targetRPM = int(math.Min(5400, 4740+(m.PackageTempC-78)*100))
		}
	}
	m.FanRPM = int(float64(m.FanRPM)*0.65 + float64(targetRPM)*0.35)
	if m.FanRPM < 300 {
		m.FanRPM = 0
	}

	fanPct := clampF(float64(m.FanRPM)/5400.0*100.0, 0, 100)
	if m.FanManual {
		fanPct = m.FanTargetPct
	}

	coresCopy := make([]CoreInfo, len(m.Cores))
	copy(coresCopy, m.Cores)

	status := "Charging"
	if !m.OnAC {
		status = "Discharging"
	}

	return Telemetry{
		Timestamp:    now,
		CPUModel:     m.Model,
		IsHybrid:     true,
		PackageTempC: m.PackageTempC,
		TempSource:   "coretemp (Package id 0)",
		TotalLoadPct: totalLoad,
		MaxCoreLoad:  maxSingle,
		TurboEnabled: m.TurboEnabled,
		TurboControl: true,
		Cores:        coresCopy,
		Fans: []FanReading{{
			Name:         "CPU Fan",
			Source:       "hwmon",
			RPM:          m.FanRPM,
			SpeedPct:     fanPct,
			Controllable: true,
			ManualMode:   m.FanManual,
		}},
		FanControl: FanControlInfo{
			Backend:                "hwmon",
			DirectControl:          true,
			FanCount:               1,
			PlatformProfileAvail:   true,
			PlatformProfile:        m.PlatformProfile,
			PlatformProfileChoices: append([]string(nil), m.PlatformChoices...),
		},
		Power: PowerInfo{
			OnAC:          m.OnAC,
			HasBattery:    true,
			BatteryPct:    m.BatteryPct,
			BatteryStatus: status,
		},
		RAPL: RAPLInfo{
			Available:  true,
			Writable:   true,
			PowerWatts: m.PowerWatts,
			PL1Watts:   m.PL1Watts,
			PL2Watts:   m.PL2Watts,
			MaxPL1W:    45,
			MaxPL2W:    64,
		},
	}, nil
}

func (m *MockBackend) Snapshot() (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	snap := Snapshot{
		CoreMaxFreqKHz: make(map[int]int64, len(m.Cores)),
		CoreEPP:        make(map[int]string, len(m.Cores)),
		HasTurbo:       true,
		TurboEnabled:   m.TurboEnabled,
		HasPL1:         true,
		PL1UW:          int64(m.PL1Watts * 1e6),
		HasPL2:         true,
		PL2UW:          int64(m.PL2Watts * 1e6),
		Fan: FanSnapshot{
			HasPlatformProfile: true,
			PlatformProfile:    m.PlatformProfile,
		},
	}
	for _, c := range m.Cores {
		snap.CoreMaxFreqKHz[c.ID] = c.CapFreqKHz
		snap.CoreEPP[c.ID] = c.EPP
	}
	return snap, nil
}

func (m *MockBackend) Restore(snap Snapshot) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.Cores {
		id := m.Cores[i].ID
		if f, ok := snap.CoreMaxFreqKHz[id]; ok {
			m.Cores[i].CapFreqKHz = f
		}
		if e, ok := snap.CoreEPP[id]; ok {
			m.Cores[i].EPP = e
		}
	}
	if snap.HasTurbo {
		m.TurboEnabled = snap.TurboEnabled
	}
	if snap.HasPL1 {
		m.PL1Watts = float64(snap.PL1UW) / 1e6
	}
	if snap.HasPL2 {
		m.PL2Watts = float64(snap.PL2UW) / 1e6
	}
	m.FanManual = false
	m.FanTargetPct = 0
	if snap.Fan.HasPlatformProfile && snap.Fan.PlatformProfile != "" {
		m.PlatformProfile = snap.Fan.PlatformProfile
	}
	return nil
}

func (m *MockBackend) SetCoreMaxFreq(coreID int, freqKHz int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.Cores {
		if m.Cores[i].ID == coreID {
			if freqKHz < m.Cores[i].MinFreqKHz {
				freqKHz = m.Cores[i].MinFreqKHz
			}
			if freqKHz > m.Cores[i].MaxFreqKHz {
				freqKHz = m.Cores[i].MaxFreqKHz
			}
			m.Cores[i].CapFreqKHz = freqKHz
			return nil
		}
	}
	return nil
}

func (m *MockBackend) SetCoreEPP(coreID int, epp string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.Cores {
		if m.Cores[i].ID == coreID {
			m.Cores[i].EPP = epp
			return nil
		}
	}
	return nil
}

func (m *MockBackend) SetTurbo(enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.TurboEnabled = enabled
	return nil
}

func (m *MockBackend) SetRAPLLimits(pl1Watts, pl2Watts float64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if pl1Watts > 0 {
		m.PL1Watts = pl1Watts
	}
	if pl2Watts > 0 {
		m.PL2Watts = pl2Watts
	}
	return nil
}

func (m *MockBackend) SetFanSpeed(pct float64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.FanManual = true
	m.FanTargetPct = clampF(pct, 0, 100)
	return nil
}

func (m *MockBackend) SetFanAuto() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.FanManual = false
	m.FanTargetPct = 0
	return nil
}

func (m *MockBackend) SetPlatformProfile(preferred string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if preferred == "" {
		return m.PlatformProfile, nil
	}
	chosen := matchPlatformChoice(preferred, m.PlatformChoices)
	if chosen != "" {
		m.PlatformProfile = chosen
	}
	return m.PlatformProfile, nil
}

func clampF(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
