package ipc

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/controller"
	"github.com/Masturbain/quietclock/internal/hardware"
)

func TestUnixSocketRoundTrip(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "quietclock.sock")
	cfg := config.DefaultConfig()
	cfg.StatePath = ""
	mock := hardware.NewMockBackend(false)
	mock.ManualTempC = 50

	ctrl, err := controller.New(cfg, "", mock, "test", false, true)
	if err != nil {
		t.Fatal(err)
	}
	ctrl.Step(time.Now())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv := NewServer(sock, 0o600, "", ctrl)
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe(ctx)
	}()

	// Wait briefly for socket to bind
	client := NewSocketClient(sock)
	var st controller.Status
	for i := 0; i < 20; i++ {
		st, err = client.GetStatus()
		if err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if st.ActiveProfile != "quiet" {
		t.Fatalf("expected active profile quiet, got %q", st.ActiveProfile)
	}

	st, msg, err := client.SetProfile("silent")
	if err != nil {
		t.Fatalf("SetProfile failed: %v", err)
	}
	if st.ActiveProfile != "silent" || msg == "" {
		t.Fatalf("unexpected SetProfile result: profile=%q msg=%q", st.ActiveProfile, msg)
	}

	st, _, err = client.TuneProfile(2, 5, 10)
	if err != nil {
		t.Fatalf("TuneProfile failed: %v", err)
	}
	if st.Profiles["silent"].TargetTempC != 56 || st.Profiles["silent"].FanMaxPct != 35 {
		t.Fatalf("expected tuned target temp 56 & fan max 35, got temp=%.1f fanMax=%.1f",
			st.Profiles["silent"].TargetTempC, st.Profiles["silent"].FanMaxPct)
	}

	fixed := 40.0
	st, _, err = client.SetFanMode(config.FanModeFixed, &fixed)
	if err != nil || st.FanMode != config.FanModeFixed || st.Profiles["silent"].FanFixedPct != 40 {
		t.Fatalf("SetFanMode failed: err=%v mode=%s fixed=%.1f", err, st.FanMode, st.Profiles["silent"].FanFixedPct)
	}

	st, _, err = client.CycleFanMode()
	if err != nil || st.FanMode != config.FanModeAuto {
		t.Fatalf("CycleFanMode failed: err=%v mode=%s", err, st.FanMode)
	}

	st, _, err = client.SetFanMax(55)
	if err != nil || st.Profiles["silent"].FanMaxPct != 55 {
		t.Fatalf("SetFanMax failed: err=%v max=%.1f", err, st.Profiles["silent"].FanMaxPct)
	}

	st, _, err = client.SetPaused(true)
	if err != nil || !st.Paused {
		t.Fatalf("SetPaused failed: err=%v paused=%v", err, st.Paused)
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("server returned error on cancel: %v", err)
	}
}

func TestFanSettingsRoundTripOverSocket(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.StatePath = ""
	ctrl, err := controller.New(cfg, "", hardware.NewMockBackend(false), "test", false, true)
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(t.TempDir(), "q.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = NewServer(sock, 0o600, "", ctrl).ListenAndServe(ctx) }()
	client := NewSocketClient(sock)
	for i := 0; i < 100; i++ {
		if _, err = client.GetStatus(); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	fs := config.DefaultFanSettings("balanced")
	fs.Curve[1].SpeedPct = 33
	st, _, err := client.SetFanSettings("balanced", fs)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Profiles["balanced"].FanCurve[1].SpeedPct; got != 33 {
		t.Fatalf("curve not applied, got %.0f", got)
	}
	st, _, err = client.ResetFanSettings("balanced")
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Profiles["balanced"].FanCurve[1].SpeedPct; got == 33 {
		t.Fatal("reset did not restore the default curve")
	}
	fs.Curve = nil
	if _, _, err := client.SetFanSettings("balanced", fs); err == nil {
		t.Fatal("an empty curve must be rejected")
	}
}

func TestSizedHistoryOverTheSocket(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "quietclock.sock")
	cfg := config.DefaultConfig()
	cfg.StatePath = ""
	ctrl, err := controller.New(cfg, "", hardware.NewMockBackend(false), "test", false, true)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		ctrl.Step(time.Now())
		time.Sleep(2 * time.Millisecond)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = NewServer(sock, 0o600, "", ctrl).ListenAndServe(ctx) }()

	client := NewSocketClient(sock)
	var st controller.Status
	for i := 0; i < 40; i++ {
		if st, err = client.GetStatusSized(maxHistoryPoints * 5); err == nil { // must be clamped, not fail
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	if n := len(st.History); n == 0 || n > maxHistoryPoints {
		t.Fatalf("got %d history points, want 1..%d", n, maxHistoryPoints)
	}
	if st.HistoryWindowSec != 240 {
		t.Fatalf("window = %v", st.HistoryWindowSec)
	}
}
