package controller

import (
	"math"
	"time"
)

const (
	fanDeadbandPct     = 3.0              // ignore target changes smaller than this
	fanStartPct        = 15.0             // a stopped fan starts once the curve asks for this much
	fanStopPct         = 8.0              // and stops only once the curve asks for less than this
	fanStopDelay       = 20 * time.Second // ... for this long
	fanHeatingC        = 4.0              // short average this far above the slow one means heating
	fanFastRampPerSec  = 25.0             // used for safety overrides and fixed mode
	fanFastTempTauSec  = 1.0
	emergencyConfirm   = 2 * time.Second
	emergencyInstantC  = 5.0 // this far above the emergency temp, do not wait
	emergencyExitBelow = 5.0
)

// fanResponse is how quickly a profile's fan reacts.
type fanResponse struct {
	smoothingSec, holdSec, rampUp, rampDown, minSpin float64
}

// fanGovernor turns a jumpy temperature reading into a calm fan duty. CPU
// package temperature moves 10-20°C within a second on every short burst, so
// feeding it straight into a fan curve makes the fan surge and drop endlessly.
type fanGovernor struct {
	seeded    bool
	smoothC   float64 // slow average that drives the curve
	fastC     float64 // short average that drives the critical ramp
	applied   float64
	spinning  bool
	rising    bool
	falling   bool
	holdUntil time.Time
	idleSince time.Time
	hotSince  time.Time
}

// observe feeds one temperature sample into the filters.
func (g *fanGovernor) observe(tempC, dt, smoothingSec float64) {
	if !g.seeded {
		g.smoothC, g.fastC, g.seeded = tempC, tempC, true
		return
	}
	g.smoothC += (tempC - g.smoothC) * (1 - math.Exp(-dt/math.Max(smoothingSec, 0.1)))
	g.fastC += (tempC - g.fastC) * (1 - math.Exp(-dt/fanFastTempTauSec))
}

// emergency reports whether the heat is real enough to force the fan to 100%.
func (g *fanGovernor) emergency(tempC, limitC float64, active bool, now time.Time) bool {
	if active {
		return tempC > limitC-emergencyExitBelow
	}
	if tempC < limitC {
		g.hotSince = time.Time{}
		return false
	}
	if g.hotSince.IsZero() {
		g.hotSince = now
	}
	return tempC >= limitC+emergencyInstantC || now.Sub(g.hotSince) >= emergencyConfirm
}

// force sets the duty directly (safety overrides) and arms the spin-down hold.
func (g *fanGovernor) force(pct float64, r fanResponse, now time.Time) {
	g.applied = pct
	g.spinning = pct > 0
	g.rising, g.falling = false, false
	g.idleSince = time.Time{}
	g.holdUntil = now.Add(seconds(r.holdSec))
}

// follow moves the applied duty toward the curve target and returns it.
func (g *fanGovernor) follow(target float64, r fanResponse, now time.Time, dt float64) float64 {
	if !g.spinning {
		if target < math.Min(fanStartPct, r.minSpin) || target <= 0 {
			g.applied = 0
			return 0
		}
		// Jump straight to the stall floor: fans cannot spin slower anyway.
		g.spinning = true
		g.applied = math.Min(target, r.minSpin)
		g.holdUntil = now.Add(seconds(r.holdSec))
	}

	if target < fanStopPct {
		if g.idleSince.IsZero() {
			g.idleSince = now
		}
		// Do not stop just as the next burst arrives, only to restart seconds later.
		heating := g.fastC > g.smoothC+fanHeatingC
		if !heating && now.Sub(g.idleSince) >= fanStopDelay && g.applied <= r.minSpin+fanDeadbandPct {
			g.force(0, r, now)
			return 0
		}
	} else {
		g.idleSince = time.Time{}
	}

	want := math.Max(target, r.minSpin)
	if want >= g.applied-fanDeadbandPct {
		g.holdUntil = now.Add(seconds(r.holdSec))
		g.falling = false
	}
	switch {
	case want > g.applied+fanDeadbandPct:
		g.rising = true
	case want < g.applied-fanDeadbandPct && !now.Before(g.holdUntil):
		g.falling = true
	}

	if g.rising {
		g.applied = math.Min(want, g.applied+r.rampUp*dt)
		g.rising = g.applied < want
	} else if g.falling {
		g.applied = math.Max(want, g.applied-r.rampDown*dt)
		g.falling = g.applied > want
	}
	return g.applied
}

func seconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }
