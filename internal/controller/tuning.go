package controller

import (
	"fmt"

	"github.com/Masturbain/quietclock/internal/config"
)

// SetFanSettings replaces a profile's fan curve and response timings. It takes
// effect on the next tick; SaveConfig persists it.
func (c *Controller) SetFanSettings(profile string, s config.FanSettings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.cfg.Profiles[profile]
	if !ok {
		return fmt.Errorf("unknown profile %q", profile)
	}
	p.ApplyFanSettings(s)
	c.cfg.Profiles[profile] = p
	return nil
}

// ResetFanSettings restores a profile's built-in fan curve and timings.
func (c *Controller) ResetFanSettings(profile string) error {
	return c.SetFanSettings(profile, config.DefaultFanSettings(profile))
}
