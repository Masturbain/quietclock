package powerprofiles

import (
	"bufio"
	"context"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/controller"
	"github.com/godbus/dbus/v5"
)

type fakeSource struct {
	mu     sync.Mutex
	active string
	auto   bool
	hot    bool
	ping   chan struct{}
}

func (f *fakeSource) Changed() <-chan struct{} { return f.ping }
func (f *fakeSource) notify() {
	select {
	case f.ping <- struct{}{}:
	default:
	}
}

func (f *fakeSource) PowerState() controller.PowerState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return controller.PowerState{Active: f.active, AutoBattery: f.auto, Throttled: f.hot, Profiles: config.DefaultPowerProfiles()}
}
func (f *fakeSource) SetProfile(n string) error {
	f.mu.Lock()
	f.active = n
	f.mu.Unlock()
	f.notify()
	return nil
}
func (f *fakeSource) SetAutoBattery(on bool) { f.mu.Lock(); f.auto = on; f.mu.Unlock() }
func (f *fakeSource) get() string            { f.mu.Lock(); defer f.mu.Unlock(); return f.active }

// privateBus starts a throwaway session bus so the test never touches the real one.
func privateBus(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon not installed")
	}
	cmd := exec.Command(path, "--session", "--nofork", "--print-address=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(addr)
}

func dial(t *testing.T, addr string) *dbus.Conn {
	t.Helper()
	c, err := dbus.Dial(addr)
	if err == nil {
		err = c.Auth(nil)
	}
	if err == nil {
		err = c.Hello()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 60; i++ {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestPowerProfilesAPI(t *testing.T) {
	addr := privateBus(t)
	src := &fakeSource{active: "balanced", auto: true, ping: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srvConn := dial(t, addr)
	go func() { _ = Serve(ctx, srvConn, src, "test") }()

	client := dial(t, addr)
	obj := client.Object(UPowerName, UPowerPath)
	legacy := client.Object(LegacyName, LegacyPath)
	eventually(t, "service on the bus", func() bool {
		var v dbus.Variant
		return obj.Call("org.freedesktop.DBus.Properties.Get", 0, UPowerName, "ActiveProfile").Store(&v) == nil
	})

	get := func(o dbus.BusObject, iface, name string) any {
		v, err := o.GetProperty(iface + "." + name)
		if err != nil {
			t.Fatalf("get %s: %v", name, err)
		}
		return v.Value()
	}
	if got := get(obj, UPowerName, "ActiveProfile"); got != "balanced" {
		t.Fatalf("active = %v", got)
	}
	if got := get(legacy, LegacyName, "ActiveProfile"); got != "balanced" {
		t.Fatalf("legacy active = %v", got)
	}
	if n := len(get(obj, UPowerName, "Profiles").([]map[string]dbus.Variant)); n != 3 {
		t.Fatalf("want 3 profiles, got %d", n)
	}

	// Desktop picks performance / power-saver -> mapped quietclock profiles.
	if err := obj.SetProperty(UPowerName+".ActiveProfile", dbus.MakeVariant("performance")); err != nil {
		t.Fatal(err)
	}
	if src.get() != "performance" {
		t.Fatalf("quietclock profile = %q", src.get())
	}
	if err := obj.SetProperty(UPowerName+".ActiveProfile", dbus.MakeVariant("power-saver")); err != nil {
		t.Fatal(err)
	}
	if src.get() != "quiet" {
		t.Fatalf("quietclock profile = %q", src.get())
	}
	if err := obj.SetProperty(UPowerName+".ActiveProfile", dbus.MakeVariant("turbo")); err == nil {
		t.Fatal("unknown profile must be rejected")
	}

	// A power-saver class profile chosen elsewhere is kept when the desktop re-selects power-saver.
	_ = src.SetProfile("silent")
	eventually(t, "silent reported as power-saver", func() bool { return get(obj, UPowerName, "ActiveProfile") == "power-saver" })
	_ = obj.SetProperty(UPowerName+".ActiveProfile", dbus.MakeVariant("power-saver"))
	if src.get() != "silent" {
		t.Fatalf("silent should be kept, got %q", src.get())
	}

	// External changes (TUI, AC unplug) reach the desktop.
	_ = src.SetProfile("performance")
	eventually(t, "external change published", func() bool { return get(obj, UPowerName, "ActiveProfile") == "performance" })

	// Holds override the profile and restore it afterwards.
	_ = src.SetProfile("balanced")
	eventually(t, "balanced", func() bool { return get(obj, UPowerName, "ActiveProfile") == "balanced" })
	var cookie uint32
	if err := obj.Call(UPowerName+".HoldProfile", 0, "performance", "game", "test-app").Store(&cookie); err != nil {
		t.Fatal(err)
	}
	if src.get() != "performance" {
		t.Fatalf("hold should apply performance, got %q", src.get())
	}
	eventually(t, "hold listed", func() bool {
		return len(get(obj, UPowerName, "ActiveProfileHolds").([]map[string]dbus.Variant)) == 1
	})
	if err := obj.Call(UPowerName+".HoldProfile", 0, "balanced", "x", "y").Err; err == nil {
		t.Fatal("balanced cannot be held")
	}
	if err := obj.Call(UPowerName+".ReleaseProfile", 0, cookie).Err; err != nil {
		t.Fatal(err)
	}
	if src.get() != "balanced" {
		t.Fatalf("release should restore balanced, got %q", src.get())
	}

	// A holder that disappears releases its hold.
	holder := dial(t, addr)
	if err := holder.Object(UPowerName, UPowerPath).Call(UPowerName+".HoldProfile", 0, "power-saver", "movie", "p").Err; err != nil {
		t.Fatal(err)
	}
	if src.get() != "quiet" {
		t.Fatalf("hold should apply power-saver, got %q", src.get())
	}
	_ = holder.Close()
	eventually(t, "hold dropped when the app exits", func() bool { return src.get() == "balanced" })

	// Thermal limiting is reported like power-profiles-daemon's performance-degraded.
	_ = src.SetProfile("performance")
	src.mu.Lock()
	src.hot = true
	src.mu.Unlock()
	eventually(t, "performance degraded", func() bool { return get(obj, UPowerName, "PerformanceDegraded") == "high-operating-temperature" })

	// BatteryAware maps to auto battery switching.
	if err := obj.SetProperty(UPowerName+".BatteryAware", dbus.MakeVariant(false)); err != nil {
		t.Fatal(err)
	}
	if src.PowerState().AutoBattery {
		t.Fatal("BatteryAware=false should disable auto battery switching")
	}
}

// Desktops write ActiveProfile while the service publishes changes; this
// used to deadlock on lock ordering.
func TestConcurrentWritesDoNotDeadlock(t *testing.T) {
	old := pollEvery
	pollEvery = time.Millisecond
	t.Cleanup(func() { pollEvery = old })
	addr := privateBus(t)
	src := &fakeSource{active: "balanced", ping: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = Serve(ctx, dial(t, addr), src, "test") }()
	obj := dial(t, addr).Object(UPowerName, UPowerPath)
	eventually(t, "service on the bus", func() bool {
		_, err := obj.GetProperty(UPowerName + ".ActiveProfile")
		return err == nil
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		names := []string{"performance", "balanced", "power-saver"}
		for i := 0; i < 300; i++ {
			_ = obj.SetProperty(UPowerName+".ActiveProfile", dbus.MakeVariant(names[i%3]))
			if i%7 == 0 {
				_ = src.SetProfile("silent") // external change racing the poll tick
			}
			time.Sleep(time.Duration(i%3) * time.Millisecond)
		}
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("deadlock: property writes stopped completing")
	}
}
