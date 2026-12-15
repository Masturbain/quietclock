package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Masturbain/quietclock/internal/controller"
)

// Server exposes a Controller over a local Unix domain socket.
type Server struct {
	socketPath  string
	socketMode  os.FileMode
	socketGroup string
	ctrl        *controller.Controller
	listener    net.Listener
}

// NewServer creates a Unix socket IPC server.
func NewServer(socketPath string, mode os.FileMode, group string, ctrl *controller.Controller) *Server {
	return &Server{
		socketPath:  socketPath,
		socketMode:  mode,
		socketGroup: group,
		ctrl:        ctrl,
	}
}

// ListenAndServe binds the Unix socket and serves requests until ctx is canceled.
func (s *Server) ListenAndServe(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(s.socketPath), 0o755); err != nil {
		return fmt.Errorf("creating socket dir: %w", err)
	}
	_ = os.Remove(s.socketPath)

	ln, err := net.Listen("unix", s.socketPath)
	if err != nil {
		return fmt.Errorf("listening on %s: %w", s.socketPath, err)
	}
	s.listener = ln

	if s.socketGroup != "" {
		if grp, err := user.LookupGroup(s.socketGroup); err == nil {
			if gid, err := strconv.Atoi(grp.Gid); err == nil {
				_ = os.Chown(s.socketPath, -1, gid)
			}
		}
	}
	if err := os.Chmod(s.socketPath, s.socketMode); err != nil {
		_ = ln.Close()
		return fmt.Errorf("chmod socket %s: %w", s.socketPath, err)
	}

	go func() {
		<-ctx.Done()
		_ = ln.Close()
		_ = os.Remove(s.socketPath)
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			continue
		}
		go s.handleConn(conn)
	}
}

func (s *Server) handleConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 4096), 64*1024)
	if !sc.Scan() {
		return
	}

	var req Request
	var resp Response
	if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
		resp = Response{OK: false, Error: "invalid json: " + err.Error()}
	} else {
		resp = s.dispatch(req)
	}

	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	data = append(data, '\n')
	_, _ = conn.Write(data)
}

// maxHistoryPoints bounds what a client can ask for (a very wide terminal needs ~1000).
const maxHistoryPoints = 1200

func (s *Server) dispatch(req Request) Response {
	var msg string
	switch req.Action {
	case "status", "":
		// Just return current status
	case "set_profile":
		if err := s.ctrl.SetProfile(req.Profile); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		msg = fmt.Sprintf("Switched to profile %q", req.Profile)
	case "tune":
		if err := s.ctrl.TuneActiveProfile(req.TempDeltaC, req.CruiseDeltaPct, req.FanDeltaPct); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		msg = "Updated live profile tuning"
	case "set_fan_mode":
		if err := s.ctrl.SetFanMode(req.FanMode, req.FanFixedPct); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		if req.FanFixedPct != nil {
			msg = fmt.Sprintf("Fan mode set to %s (%.0f%%)", req.FanMode, *req.FanFixedPct)
		} else {
			msg = fmt.Sprintf("Fan mode set to %s", req.FanMode)
		}
	case "cycle_fan_mode":
		next, err := s.ctrl.CycleFanMode()
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		msg = fmt.Sprintf("Fan mode: %s", next)
	case "set_fan_max":
		if req.FanMaxPct == nil {
			return Response{OK: false, Error: "fan_max_pct is required"}
		}
		if err := s.ctrl.SetFanMax(*req.FanMaxPct); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		msg = fmt.Sprintf("Max fan speed capped at %.0f%%", *req.FanMaxPct)
	case "set_fan_settings":
		if req.FanSettings == nil {
			return Response{OK: false, Error: "fan_settings is required"}
		}
		if err := s.ctrl.SetFanSettings(req.Profile, *req.FanSettings); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		msg = fmt.Sprintf("Applied fan curve to %q (not saved yet)", req.Profile)
	case "reset_fan_settings":
		if err := s.ctrl.ResetFanSettings(req.Profile); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		msg = fmt.Sprintf("Restored default fan curve for %q", req.Profile)
	case "set_paused":
		if err := s.ctrl.SetPaused(req.Paused); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		if req.Paused {
			msg = "Paused dynamic control (stock clocks & fans restored)"
		} else {
			msg = "Resumed dynamic control"
		}
	case "toggle_auto_battery":
		enabled := s.ctrl.ToggleAutoBattery()
		if enabled {
			msg = "Auto battery profile switch enabled"
		} else {
			msg = "Auto battery profile switch disabled"
		}
	case "save_config":
		if err := s.ctrl.SaveConfig(); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		msg = "Saved configuration to disk"
	default:
		return Response{OK: false, Error: fmt.Sprintf("unknown action %q", req.Action)}
	}

	var st controller.Status
	if req.HistoryPoints > 0 {
		st = s.ctrl.StatusWithHistory(min(req.HistoryPoints, maxHistoryPoints))
	} else {
		st = s.ctrl.Status()
	}
	return Response{OK: true, Message: msg, Status: &st}
}
