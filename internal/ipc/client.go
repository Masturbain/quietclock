package ipc

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/Masturbain/quietclock/internal/controller"
)

// ControlClient is the interface used by the TUI and CLI to query and control quietclock.
type ControlClient interface {
	GetStatus() (controller.Status, error)
	SetProfile(name string) (controller.Status, string, error)
	TuneProfile(tempDeltaC, cruiseDeltaPct float64) (controller.Status, string, error)
	SetPaused(paused bool) (controller.Status, string, error)
	ToggleAutoBattery() (controller.Status, string, error)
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
	sc.Buffer(make([]byte, 8192), 512*1024)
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

func (c *SocketClient) SetProfile(name string) (controller.Status, string, error) {
	resp, err := c.call(Request{Action: "set_profile", Profile: name})
	if err != nil || resp.Status == nil {
		return controller.Status{}, "", err
	}
	return *resp.Status, resp.Message, nil
}

func (c *SocketClient) TuneProfile(tempDeltaC, cruiseDeltaPct float64) (controller.Status, string, error) {
	resp, err := c.call(Request{Action: "tune", TempDeltaC: tempDeltaC, CruiseDeltaPct: cruiseDeltaPct})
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

func (l *LocalClient) SetProfile(name string) (controller.Status, string, error) {
	if err := l.ctrl.SetProfile(name); err != nil {
		return controller.Status{}, "", err
	}
	return l.ctrl.Status(), fmt.Sprintf("Switched to profile %q", name), nil
}

func (l *LocalClient) TuneProfile(tempDeltaC, cruiseDeltaPct float64) (controller.Status, string, error) {
	if err := l.ctrl.TuneActiveProfile(tempDeltaC, cruiseDeltaPct); err != nil {
		return controller.Status{}, "", err
	}
	return l.ctrl.Status(), "Updated live profile tuning", nil
}

func (l *LocalClient) SetPaused(paused bool) (controller.Status, string, error) {
	if err := l.ctrl.SetPaused(paused); err != nil {
		return controller.Status{}, "", err
	}
	msg := "Resumed dynamic control"
	if paused {
		msg = "Paused dynamic control (stock clocks restored)"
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
