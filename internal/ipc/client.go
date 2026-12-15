package ipc

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/controller"
)

// ControlClient is the interface used by the TUI and CLI to query and control quietclock.
type ControlClient interface {
	GetStatus() (controller.Status, error)
	// GetStatusSized is GetStatus with the history resampled to `points` columns.
	GetStatusSized(points int) (controller.Status, error)
	SetProfile(name string) (controller.Status, string, error)
	TuneProfile(tempDeltaC, cruiseDeltaPct, fanDeltaPct float64) (controller.Status, string, error)
	SetFanMode(mode config.FanMode, fixedPct *float64) (controller.Status, string, error)
	CycleFanMode() (controller.Status, string, error)
	SetFanMax(pct float64) (controller.Status, string, error)
	SetPaused(paused bool) (controller.Status, string, error)
	ToggleAutoBattery() (controller.Status, string, error)
	SetFanSettings(profile string, s config.FanSettings) (controller.Status, string, error)
	ResetFanSettings(profile string) (controller.Status, string, error)
	SaveConfig() (controller.Status, string, error)
}

// SocketClient connects to the quietclock daemon over a Unix domain socket.
type SocketClient struct {
	socketPath string
	timeout    time.Duration
}

// NewSocketClient creates a client pointing at socketPath.
func NewSocketClient(socketPath string) *SocketClient {
	return &SocketClient{
		socketPath: socketPath,
		timeout:    2 * time.Second,
	}
}

func (c *SocketClient) call(req Request) (Response, error) {
	conn, err := net.DialTimeout("unix", c.socketPath, c.timeout)
	if err != nil {
		return Response{}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(c.timeout))

	payload, err := json.Marshal(req)
	if err != nil {
		return Response{}, err
	}
	payload = append(payload, '\n')
	if _, err := conn.Write(payload); err != nil {
		return Response{}, err
	}

	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 8192), 8<<20)
	if !sc.Scan() {
		if err := sc.Err(); err != nil {
			return Response{}, err
		}
		return Response{}, errors.New("empty response from daemon")
	}

	var resp Response
	if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
		return Response{}, fmt.Errorf("decoding daemon response: %w", err)
	}
	if !resp.OK {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}

func (c *SocketClient) GetStatus() (controller.Status, error) {
	resp, err := c.call(Request{Action: "status"})
	if err != nil || resp.Status == nil {
		return controller.Status{}, err
	}
	return *resp.Status, nil
}

func (c *SocketClient) GetStatusSized(points int) (controller.Status, error) {
	resp, err := c.call(Request{Action: "status", HistoryPoints: points})
	if err != nil || resp.Status == nil {
		return controller.Status{}, err
	}
	return *resp.Status, nil
}

func (c *SocketClient) SetProfile(name string) (controller.Status, string, error) {
	resp, err := c.call(Request{Action: "set_profile", Profile: name})
	if err != nil || resp.Status == nil {
		return controller.Status{}, "", err
	}
	return *resp.Status, resp.Message, nil
}

func (c *SocketClient) TuneProfile(tempDeltaC, cruiseDeltaPct, fanDeltaPct float64) (controller.Status, string, error) {
	resp, err := c.call(Request{Action: "tune", TempDeltaC: tempDeltaC, CruiseDeltaPct: cruiseDeltaPct, FanDeltaPct: fanDeltaPct})
	if err != nil || resp.Status == nil {
		return controller.Status{}, "", err
	}
	return *resp.Status, resp.Message, nil
}

func (c *SocketClient) SetFanMode(mode config.FanMode, fixedPct *float64) (controller.Status, string, error) {
	resp, err := c.call(Request{Action: "set_fan_mode", FanMode: mode, FanFixedPct: fixedPct})
	if err != nil || resp.Status == nil {
		return controller.Status{}, "", err
	}
	return *resp.Status, resp.Message, nil
}

func (c *SocketClient) CycleFanMode() (controller.Status, string, error) {
	resp, err := c.call(Request{Action: "cycle_fan_mode"})
	if err != nil || resp.Status == nil {
		return controller.Status{}, "", err
	}
	return *resp.Status, resp.Message, nil
}

func (c *SocketClient) SetFanMax(pct float64) (controller.Status, string, error) {
	resp, err := c.call(Request{Action: "set_fan_max", FanMaxPct: &pct})
	if err != nil || resp.Status == nil {
		return controller.Status{}, "", err
	}
	return *resp.Status, resp.Message, nil
}

func (c *SocketClient) SetPaused(paused bool) (controller.Status, string, error) {
	resp, err := c.call(Request{Action: "set_paused", Paused: paused})
	if err != nil || resp.Status == nil {
		return controller.Status{}, "", err
	}
	return *resp.Status, resp.Message, nil
}

func (c *SocketClient) ToggleAutoBattery() (controller.Status, string, error) {
	resp, err := c.call(Request{Action: "toggle_auto_battery"})
	if err != nil || resp.Status == nil {
		return controller.Status{}, "", err
	}
	return *resp.Status, resp.Message, nil
}

func (c *SocketClient) SaveConfig() (controller.Status, string, error) {
	resp, err := c.call(Request{Action: "save_config"})
	if err != nil || resp.Status == nil {
		return controller.Status{}, "", err
	}
	return *resp.Status, resp.Message, nil
}

func (c *SocketClient) SetFanSettings(profile string, fs config.FanSettings) (controller.Status, string, error) {
	resp, err := c.call(Request{Action: "set_fan_settings", Profile: profile, FanSettings: &fs})
	if err != nil || resp.Status == nil {
		return controller.Status{}, "", err
	}
	return *resp.Status, resp.Message, nil
}

func (c *SocketClient) ResetFanSettings(profile string) (controller.Status, string, error) {
	resp, err := c.call(Request{Action: "reset_fan_settings", Profile: profile})
	if err != nil || resp.Status == nil {
		return controller.Status{}, "", err
	}
	return *resp.Status, resp.Message, nil
}

// LocalClient wraps an in-process Controller directly (used in --demo and standalone mode).
type LocalClient struct {
	ctrl *controller.Controller
}

func NewLocalClient(ctrl *controller.Controller) *LocalClient {
	return &LocalClient{ctrl: ctrl}
}

func (l *LocalClient) GetStatus() (controller.Status, error) {
	return l.ctrl.Status(), nil
}

func (l *LocalClient) GetStatusSized(points int) (controller.Status, error) {
	return l.ctrl.StatusWithHistory(points), nil
}

func (l *LocalClient) SetProfile(name string) (controller.Status, string, error) {
	if err := l.ctrl.SetProfile(name); err != nil {
		return controller.Status{}, "", err
	}
	return l.ctrl.Status(), fmt.Sprintf("Switched to profile %q", name), nil
}

func (l *LocalClient) TuneProfile(tempDeltaC, cruiseDeltaPct, fanDeltaPct float64) (controller.Status, string, error) {
	if err := l.ctrl.TuneActiveProfile(tempDeltaC, cruiseDeltaPct, fanDeltaPct); err != nil {
		return controller.Status{}, "", err
	}
	return l.ctrl.Status(), "Updated live profile tuning", nil
}

func (l *LocalClient) SetFanMode(mode config.FanMode, fixedPct *float64) (controller.Status, string, error) {
	if err := l.ctrl.SetFanMode(mode, fixedPct); err != nil {
		return controller.Status{}, "", err
	}
	msg := fmt.Sprintf("Fan mode set to %s", mode)
	if fixedPct != nil {
		msg = fmt.Sprintf("Fan mode set to %s (%.0f%%)", mode, *fixedPct)
	}
	return l.ctrl.Status(), msg, nil
}

func (l *LocalClient) CycleFanMode() (controller.Status, string, error) {
	next, err := l.ctrl.CycleFanMode()
	if err != nil {
		return controller.Status{}, "", err
	}
	return l.ctrl.Status(), fmt.Sprintf("Fan mode: %s", next), nil
}

func (l *LocalClient) SetFanMax(pct float64) (controller.Status, string, error) {
	if err := l.ctrl.SetFanMax(pct); err != nil {
		return controller.Status{}, "", err
	}
	return l.ctrl.Status(), fmt.Sprintf("Max fan speed capped at %.0f%%", pct), nil
}

func (l *LocalClient) SetPaused(paused bool) (controller.Status, string, error) {
	if err := l.ctrl.SetPaused(paused); err != nil {
		return controller.Status{}, "", err
	}
	msg := "Resumed dynamic control"
	if paused {
		msg = "Paused dynamic control (stock clocks & fans restored)"
	}
	return l.ctrl.Status(), msg, nil
}

func (l *LocalClient) ToggleAutoBattery() (controller.Status, string, error) {
	on := l.ctrl.ToggleAutoBattery()
	msg := "Auto battery profile switch disabled"
	if on {
		msg = "Auto battery profile switch enabled"
	}
	return l.ctrl.Status(), msg, nil
}

func (l *LocalClient) SaveConfig() (controller.Status, string, error) {
	if err := l.ctrl.SaveConfig(); err != nil {
		return controller.Status{}, "", err
	}
	return l.ctrl.Status(), "Saved configuration to disk", nil
}

func (l *LocalClient) SetFanSettings(profile string, fs config.FanSettings) (controller.Status, string, error) {
	if err := l.ctrl.SetFanSettings(profile, fs); err != nil {
		return controller.Status{}, "", err
	}
	return l.ctrl.Status(), fmt.Sprintf("Applied fan curve to %q (not saved yet)", profile), nil
}

func (l *LocalClient) ResetFanSettings(profile string) (controller.Status, string, error) {
	if err := l.ctrl.ResetFanSettings(profile); err != nil {
		return controller.Status{}, "", err
	}
	return l.ctrl.Status(), fmt.Sprintf("Restored default fan curve for %q", profile), nil
}
