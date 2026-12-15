package controller

import (
	"math"
	"testing"
	"time"

	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/hardware"
)

// sim drives a controller with a scripted temperature, one 300 ms tick at a time.
type sim struct {
	t    *testing.T
	ctrl *Controller
	mock *hardware.MockBackend
	now  time.Time
	duty []float64
}

func newSim(t *testing.T, profile string, startTemp float64) *sim {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.DefaultProfile = profile
	cfg.StatePath = ""
	mock := hardware.NewMockBackend(false)
	mock.ManualTempC = startTemp
	ctrl, err := New(cfg, "", mock, "test", false, true)
	if err != nil {
		t.Fatal(err)
	}
	return &sim{t: t, ctrl: ctrl, mock: mock, now: time.Now()}
}

func (s *sim) run(temp, seconds float64) {
	s.mock.ManualTempC = temp
	for i := 0; i < int(seconds/0.3+0.5); i++ {
		s.now = s.now.Add(300 * time.Millisecond)
		s.ctrl.Step(s.now)
		s.duty = append(s.duty, s.ctrl.Status().FanAppliedPct)
	}
}

func span(v []float64) (lo, hi float64) {
	lo, hi = math.Inf(1), math.Inf(-1)
	for _, x := range v {
		lo, hi = math.Min(lo, x), math.Max(hi, x)
	}
	return lo, hi
}

// The reported bug: short CPU bursts made the fan surge and drop every few seconds.
func TestShortBurstsDoNotPumpTheFan(t *testing.T) {
	for _, profile := range []string{"balanced", "performance"} {
		t.Run(profile, func(t *testing.T) {
			s := newSim(t, profile, 62)
			s.run(62, 60)
			start := s.duty[len(s.duty)-1]
			burst := func() {
				s.run(78, 3)
				s.run(61, 7)
			}
			s.duty = nil
			burst()
			if _, hi := span(s.duty); hi-start > 15 {
				t.Fatalf("one 3s burst moved the fan from %.0f%% to %.0f%%", start, hi)
			}
			// Once it has responded, further bursts must not move it up and down.
			s.duty = nil
			for i := 0; i < 5; i++ {
				burst()
			}
			if lo, hi := span(s.duty); hi-lo > 5 {
				t.Fatalf("fan pumped between %.0f%% and %.0f%% over repeated bursts", lo, hi)
			}
		})
	}
}

func TestSustainedHeatStillRaisesFanThenHoldsBeforeSlowingDown(t *testing.T) {
	s := newSim(t, "balanced", 55)
	s.run(55, 30)
	quiet := s.duty[len(s.duty)-1]
	s.run(80, 45)
	hot := s.duty[len(s.duty)-1]
	if hot < quiet+25 {
		t.Fatalf("sustained 80C should raise the fan well above %.0f%%, got %.0f%%", quiet, hot)
	}
	s.duty = nil
	s.run(55, 8)
	if lo, _ := span(s.duty); lo < hot-1 {
		t.Fatalf("fan should hold %.0f%% for a while after load ends, dropped to %.0f%%", hot, lo)
	}
	s.run(52, 90)
	if got := s.duty[len(s.duty)-1]; got > quiet+8 {
		t.Fatalf("fan should eventually settle back near %.0f%%, still %.0f%%", quiet, got)
	}
}

func TestOneHotSampleDoesNotTriggerEmergency(t *testing.T) {
	s := newSim(t, "balanced", 65)
	s.run(65, 20)
	s.run(93, 0.3)
	s.run(65, 3)
	if _, hi := span(s.duty); hi >= 90 {
		t.Fatalf("a single 93C sample drove the fan to %.0f%%", hi)
	}
}

func TestFanDoesNotFlapOnAndOffAroundTheStartTemperature(t *testing.T) {
	s := newSim(t, "quiet", 50)
	s.run(50, 30)
	s.duty = nil
	for i := 0; i < 20; i++ {
		s.run(63, 3)
		s.run(56, 3)
	}
	flips := 0
	for i := 1; i < len(s.duty); i++ {
		if (s.duty[i] > 0) != (s.duty[i-1] > 0) {
			flips++
		}
	}
	if flips > 1 {
		t.Fatalf("fan switched on/off %d times around its start temperature", flips)
	}
	for _, d := range s.duty {
		if d > 0 && d < 25 {
			t.Fatalf("duty %.0f%% is below the stall floor; hardware would round it", d)
		}
	}
}

func TestFanDoesNotStopJustAsABurstArrives(t *testing.T) {
	g := &fanGovernor{}
	r := fanResponse{smoothingSec: 6, holdSec: 5, rampUp: 6, rampDown: 2, minSpin: 25}
	now := time.Now()
	g.observe(45, 0.3, r.smoothingSec)
	g.force(25, r, now)
	step := func(temp, target float64) float64 {
		now = now.Add(300 * time.Millisecond)
		g.observe(temp, 0.3, r.smoothingSec)
		return g.follow(target, r, now, 0.3)
	}
	for i := 0; i < 65; i++ { // 19.5s idle: just short of the stop delay
		step(45, 0)
	}
	for i := 0; i < 5; i++ {
		if step(70, 0) == 0 {
			t.Fatal("fan stopped while the temperature was climbing")
		}
	}
	for i := 0; i < 100; i++ {
		step(45, 0)
	}
	if g.applied != 0 {
		t.Fatalf("fan should stop once idle again, still %.0f%%", g.applied)
	}
}

func TestHistoryResamplesToRequestedPoints(t *testing.T) {
	end := time.Now()
	var raw []HistoryPoint
	for i := 0; i < 800; i++ { // 240 s at the 300 ms poll
		raw = append(raw, HistoryPoint{Timestamp: end.Add(-time.Duration(799-i) * 300 * time.Millisecond), TempC: float64(i), FanPct: 50})
	}
	for _, points := range []int{100, 460, 800} {
		got := resampleHistory(raw, points)
		if len(got) == 0 || len(got) > points {
			t.Fatalf("%d points requested, got %d", points, len(got))
		}
		if points <= 460 && len(got) < points*9/10 {
			t.Fatalf("%d points requested but only %d returned: columns would stay empty", points, len(got))
		}
		for i := 1; i < len(got); i++ {
			if !got[i].Timestamp.After(got[i-1].Timestamp) {
				t.Fatalf("points out of order at %d", i)
			}
		}
		if got[len(got)-1].TempC < 780 {
			t.Fatalf("the newest point should be the latest reading, got %.0f", got[len(got)-1].TempC)
		}
	}
	sparse := []HistoryPoint{{Timestamp: end.Add(-2 * time.Second)}, {Timestamp: end.Add(-time.Second)}, {Timestamp: end}}
	if len(resampleHistory(sparse, 460)) != 3 {
		t.Fatal("samples further apart than a column should each stay their own point")
	}
}
