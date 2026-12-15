package ipc

import (
	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/controller"
)

// Request is a single line-delimited JSON command sent from TUI/CLI to the daemon.
type Request struct {
	Action         string         `json:"action"`
	Profile        string         `json:"profile,omitempty"`
	TempDeltaC     float64        `json:"temp_delta_c,omitempty"`
	CruiseDeltaPct float64        `json:"cruise_delta_pct,omitempty"`
	FanDeltaPct    float64        `json:"fan_delta_pct,omitempty"`
	FanMode        config.FanMode `json:"fan_mode,omitempty"`
	FanFixedPct    *float64       `json:"fan_fixed_pct,omitempty"`
	FanMaxPct      *float64       `json:"fan_max_pct,omitempty"`
	Paused         bool           `json:"paused,omitempty"`
	HistoryPoints  int            `json:"history_points,omitempty"` // status: graph columns wanted

	FanSettings *config.FanSettings `json:"fan_settings,omitempty"`
}

// Response is the daemon's JSON reply containing the updated live Status.
type Response struct {
	OK      bool               `json:"ok"`
	Error   string             `json:"error,omitempty"`
	Message string             `json:"message,omitempty"`
	Status  *controller.Status `json:"status,omitempty"`
}
