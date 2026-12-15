// Package powerprofiles implements the power-profiles-daemon D-Bus API on top
// of quietclock, so GNOME, KDE, powerprofilesctl and every app that already
// talks to power-profiles-daemon drive quietclock profiles instead.
//
// Desktops know three profiles (power-saver, balanced, performance); each is
// mapped to one quietclock profile in the [power_profiles] config section.
package powerprofiles

import (
	"context"
	"fmt"
	"log"
	"reflect"
	"sort"
	"sync"
	"time"

	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/controller"
	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

// Profile names exposed on the bus.
const (
	PowerSaver  = "power-saver"
	Balanced    = "balanced"
	Performance = "performance"
)

// Both bus names are served: the legacy one and the UPower one newer desktops use.
const (
	LegacyName = "net.hadess.PowerProfiles"
	LegacyPath = "/net/hadess/PowerProfiles"
	UPowerName = "org.freedesktop.UPower.PowerProfiles"
	UPowerPath = "/org/freedesktop/UPower/PowerProfiles"

	degradedHot = "high-operating-temperature"
)

// pollEvery only drives thermal-state reporting; profile changes arrive through Source.Changed.
var pollEvery = 2 * time.Second

// Source is what the service needs from the quietclock controller.
type Source interface {
	PowerState() controller.PowerState
	SetProfile(name string) error
	SetAutoBattery(on bool)
	Changed() <-chan struct{}
}

type hold struct {
	cookie  uint32
	profile string // power-saver or performance
	reason  string
	appID   string
	sender  string
}

// Service is the D-Bus facade. Create it with Serve.
type Service struct {
	conn    *dbus.Conn
	src     Source
	version string

	mu      sync.Mutex
	holds   map[uint32]*hold
	cookie  uint32
	base    string // quietclock profile to return to when the last hold ends
	applied string // quietclock profile we last saw or set
	eps     []*endpoint
}

type endpoint struct {
	svc   *Service
	name  string
	path  dbus.ObjectPath
	iface string
	upwr  bool // has the newer UPower-only members
	props *prop.Properties
}

// classify maps a quietclock profile to the desktop profile that represents it.
func classify(m config.PowerProfilesConfig, name string) string {
	switch name {
	case m.Performance:
		return Performance
	case m.Balanced:
		return Balanced
	case m.PowerSaver:
		return PowerSaver
	}
	switch name {
	case "silent", "quiet", "battery":
		return PowerSaver
	case "performance":
		return Performance
	}
	return Balanced
}

func target(m config.PowerProfilesConfig, desktop string) string {
	switch desktop {
	case PowerSaver:
		return m.PowerSaver
	case Performance:
		return m.Performance
	}
	return m.Balanced
}

func invalid(format string, a ...any) *dbus.Error {
	return dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", []any{fmt.Sprintf(format, a...)})
}

// Serve exports the API on conn and blocks until ctx ends or the bus goes away.
func Serve(ctx context.Context, conn *dbus.Conn, src Source, version string) error {
	s := &Service{conn: conn, src: src, version: version, holds: map[uint32]*hold{}}
	st := src.PowerState()
	s.applied = st.Active

	for _, e := range []struct {
		name string
		path dbus.ObjectPath
		upwr bool
	}{{LegacyName, LegacyPath, false}, {UPowerName, UPowerPath, true}} {
		ep := &endpoint{svc: s, name: e.name, path: e.path, iface: e.name, upwr: e.upwr}
		if err := ep.export(st); err != nil {
			return err
		}
		s.eps = append(s.eps, ep)
	}
	for _, ep := range s.eps {
		reply, err := conn.RequestName(ep.name, dbus.NameFlagDoNotQueue)
		if err != nil {
			return fmt.Errorf("requesting %s: %w", ep.name, err)
		}
		if reply != dbus.RequestNameReplyPrimaryOwner {
			return fmt.Errorf("%s is already owned (is power-profiles-daemon still running?)", ep.name)
		}
	}

	signals := make(chan *dbus.Signal, 16)
	conn.Signal(signals)
	defer conn.RemoveSignal(signals)
	_ = conn.AddMatchSignal(
		dbus.WithMatchObjectPath("/org/freedesktop/DBus"),
		dbus.WithMatchInterface("org.freedesktop.DBus"),
		dbus.WithMatchMember("NameOwnerChanged"))

	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			for _, ep := range s.eps {
				_, _ = conn.ReleaseName(ep.name)
			}
			return nil
		case <-conn.Context().Done():
			return fmt.Errorf("lost the system bus")
		case sig := <-signals:
			if sig != nil && sig.Name == "org.freedesktop.DBus.NameOwnerChanged" && len(sig.Body) == 3 {
				if old, _ := sig.Body[1].(string); old != "" {
					if now, _ := sig.Body[2].(string); now == "" {
						s.clientGone(old)
					}
				}
			}
		case <-s.src.Changed():
			s.sync()
		case <-tick.C:
			s.sync()
		}
	}
}

func (ep *endpoint) export(st controller.PowerState) error {
	s := ep.svc
	conn := s.conn
	if err := conn.Export(ep, ep.path, ep.iface); err != nil {
		return err
	}
	spec := map[string]*prop.Prop{
		"ActiveProfile": {Value: classify(st.Profiles, st.Active), Writable: true, Emit: prop.EmitTrue,
			Callback: func(c *prop.Change) *dbus.Error {
				name, _ := c.Value.(string)
				return s.setActive(name)
			}},
		"PerformanceDegraded":  {Value: "", Emit: prop.EmitTrue},
		"PerformanceInhibited": {Value: "", Emit: prop.EmitTrue},
		"Profiles":             {Value: s.profileList(), Emit: prop.EmitTrue},
		"Actions":              {Value: []string{}, Emit: prop.EmitTrue},
		"ActiveProfileHolds":   {Value: []map[string]dbus.Variant{}, Emit: prop.EmitTrue},
		"Version":              {Value: s.version, Emit: prop.EmitTrue},
	}
	if ep.upwr {
		spec["ActionsInfo"] = &prop.Prop{Value: []map[string]dbus.Variant{}, Emit: prop.EmitTrue}
		spec["BatteryAware"] = &prop.Prop{Value: st.AutoBattery, Writable: true, Emit: prop.EmitTrue,
			Callback: func(c *prop.Change) *dbus.Error {
				on, ok := c.Value.(bool)
				if !ok {
					return invalid("BatteryAware must be a boolean")
				}
				s.src.SetAutoBattery(on)
				return nil
			}}
	}
	props, err := prop.Export(conn, ep.path, map[string]map[string]*prop.Prop{ep.iface: spec})
	if err != nil {
		return err
	}
	ep.props = props
	node := &introspect.Node{
		Name: string(ep.path),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			prop.IntrospectData,
			{
				Name:       ep.iface,
				Methods:    introspect.Methods(ep),
				Properties: props.Introspection(ep.iface),
				Signals:    []introspect.Signal{{Name: "ProfileReleased", Args: []introspect.Arg{{Name: "cookie", Type: "u", Direction: "out"}}}},
			},
		},
	}
	return conn.Export(introspect.NewIntrospectable(node), ep.path, "org.freedesktop.DBus.Introspectable")
}

func (s *Service) profileList() []map[string]dbus.Variant {
	var out []map[string]dbus.Variant
	for _, name := range []string{PowerSaver, Balanced, Performance} {
		out = append(out, map[string]dbus.Variant{
			"Profile":   dbus.MakeVariant(name),
			"Driver":    dbus.MakeVariant("quietclock"),
			"CpuDriver": dbus.MakeVariant("quietclock"),
		})
	}
	return out
}

// setActive handles a desktop writing ActiveProfile: it overrides any holds.
func (s *Service) setActive(name string) *dbus.Error {
	if name != PowerSaver && name != Balanced && name != Performance {
		return invalid("Invalid profile name %q", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropHoldsLocked()
	return s.applyLocked(name)
}

// applyLocked switches quietclock to the profile behind a desktop profile,
// unless it already is in that class (so "silent" survives a "power-saver" write).
func (s *Service) applyLocked(desktop string) *dbus.Error {
	st := s.src.PowerState()
	if classify(st.Profiles, st.Active) == desktop {
		return nil
	}
	to := target(st.Profiles, desktop)
	if err := s.src.SetProfile(to); err != nil {
		return dbus.MakeFailedError(err)
	}
	s.applied = to
	return nil
}

func (s *Service) dropHoldsLocked() {
	for cookie := range s.holds {
		_ = s.conn.Emit(LegacyPath, LegacyName+".ProfileReleased", cookie)
		_ = s.conn.Emit(UPowerPath, UPowerName+".ProfileReleased", cookie)
		delete(s.holds, cookie)
	}
	s.base = ""
}

// HoldProfile temporarily forces power-saver or performance until released
// or until the calling application leaves the bus.
func (ep *endpoint) HoldProfile(sender dbus.Sender, profile, reason, appID string) (uint32, *dbus.Error) {
	s := ep.svc
	if profile != PowerSaver && profile != Performance {
		return 0, invalid("Only %q and %q can be held, not %q", PowerSaver, Performance, profile)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.holds) == 0 {
		s.base = s.src.PowerState().Active
	}
	s.cookie++
	s.holds[s.cookie] = &hold{cookie: s.cookie, profile: profile, reason: reason, appID: appID, sender: string(sender)}
	if err := s.applyLocked(s.heldProfileLocked()); err != nil {
		delete(s.holds, s.cookie)
		return 0, err
	}
	return s.cookie, nil
}

// ReleaseProfile ends a hold made by the same caller.
func (ep *endpoint) ReleaseProfile(sender dbus.Sender, cookie uint32) *dbus.Error {
	s := ep.svc
	s.mu.Lock()
	defer s.mu.Unlock()
	h, ok := s.holds[cookie]
	if !ok || h.sender != string(sender) {
		return invalid("No hold with cookie %d for this caller", cookie)
	}
	delete(s.holds, cookie)
	s.afterReleaseLocked()
	return nil
}

// SetActionEnabled exists for API compatibility; quietclock has no extra actions.
func (ep *endpoint) SetActionEnabled(action string, enabled bool) *dbus.Error {
	return invalid("Action %q does not exist", action)
}

func (s *Service) clientGone(sender string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for cookie, h := range s.holds {
		if h.sender == sender {
			delete(s.holds, cookie)
		}
	}
	s.afterReleaseLocked()
}

// heldProfileLocked: power-saver holds win over performance ones.
func (s *Service) heldProfileLocked() string {
	desktop := Performance
	for _, h := range s.holds {
		if h.profile == PowerSaver {
			return PowerSaver
		}
	}
	return desktop
}

func (s *Service) afterReleaseLocked() {
	if len(s.holds) > 0 {
		_ = s.applyLocked(s.heldProfileLocked())
		return
	}
	if s.base == "" {
		return
	}
	base := s.base
	s.base = ""
	if st := s.src.PowerState(); st.Active != base {
		if err := s.src.SetProfile(base); err == nil {
			s.applied = base
		}
	}
}

// sync notices changes made elsewhere (TUI, CLI, AC unplug) and publishes
// property changes to the desktop.
func (s *Service) sync() {
	// Property writes from the bus run our callbacks while holding the
	// property lock and then take s.mu. So never touch properties while
	// holding s.mu: compute under the lock, publish after releasing it.
	s.mu.Lock()
	st := s.src.PowerState()
	if st.Active != s.applied {
		// Someone else switched profile: a hold no longer describes reality.
		if len(s.holds) > 0 {
			s.dropHoldsLocked()
		}
		s.applied = st.Active
	}
	active := classify(st.Profiles, st.Active)
	degraded := ""
	if active == Performance && st.Throttled {
		degraded = degradedHot
	}
	holds := make([]map[string]dbus.Variant, 0, len(s.holds))
	cookies := make([]int, 0, len(s.holds))
	for c := range s.holds {
		cookies = append(cookies, int(c))
	}
	sort.Ints(cookies)
	for _, c := range cookies {
		h := s.holds[uint32(c)]
		holds = append(holds, map[string]dbus.Variant{
			"ApplicationId": dbus.MakeVariant(h.appID),
			"Profile":       dbus.MakeVariant(h.profile),
			"Reason":        dbus.MakeVariant(h.reason),
		})
	}
	s.mu.Unlock()
	for _, ep := range s.eps {
		ep.publish("ActiveProfile", active)
		ep.publish("PerformanceDegraded", degraded)
		ep.publish("ActiveProfileHolds", holds)
		if ep.upwr {
			ep.publish("BatteryAware", st.AutoBattery)
		}
	}
}

// publish updates a property and emits PropertiesChanged only when it differs.
func (ep *endpoint) publish(name string, v any) {
	cur, err := ep.props.Get(ep.iface, name)
	if err == nil && reflect.DeepEqual(cur.Value(), v) {
		return
	}
	// SetMust skips the write callback (which is for bus clients) and emits PropertiesChanged.
	ep.props.SetMust(ep.iface, name, v)
}

// Run keeps the service alive: it connects to the system bus, serves, and
// retries if the bus or the name is not available yet (for example while
// power-profiles-daemon is still shutting down).
func Run(ctx context.Context, src Source, version string) {
	var lastErr string
	for ctx.Err() == nil {
		conn, err := dbus.ConnectSystemBus()
		if err == nil {
			err = Serve(ctx, conn, src, version)
			_ = conn.Close()
			if err == nil {
				return
			}
		}
		if msg := err.Error(); msg != lastErr {
			log.Printf("power-profiles D-Bus service: %v (retrying)", err)
			lastErr = msg
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}
