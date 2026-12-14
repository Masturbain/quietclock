package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/controller"
	"github.com/Masturbain/quietclock/internal/hardware"
	"github.com/Masturbain/quietclock/internal/ipc"
	"os"
	"strings"
)

func extractSocketFlag(args []string) (string, []string, error) {
	socketPath := config.DefaultSocketPath
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--socket" || a == "-socket" {
			if i+1 >= len(args) {
				return "", nil, fmt.Errorf("--socket requires a path")
			}
			socketPath = args[i+1]
			i++
		} else if strings.HasPrefix(a, "--socket=") {
			socketPath = strings.TrimPrefix(a, "--socket=")
		} else {
			positional = append(positional, a)
		}
	}
	return socketPath, positional, nil
}

func runSetProfile(args []string) error {
	socketPath, positional, err := extractSocketFlag(args)
	if err != nil {
		return err
	}
	if len(positional) < 1 {
		return fmt.Errorf("usage: quietclock set <profile> [--socket <path>]")
	}
	profile := positional[0]

	client := ipc.NewSocketClient(socketPath)
	st, msg, err := client.SetProfile(profile)
	if err != nil {
		return fmt.Errorf("%w (is quietclock.service running?)", err)
	}
	p := st.Profiles[st.ActiveProfile]
	fmt.Printf("%s (target %.0f°C, P-cap %.0f%%, fan %s max %.0f%%)\n",
		msg, p.TargetTempC, st.PCoreCapPct, p.FanMode, p.FanMaxPct)
	return nil
}

func runPause(args []string, paused bool) error {
	fs := flag.NewFlagSet("pause", flag.ExitOnError)
	socketPath := fs.String("socket", config.DefaultSocketPath, "Path to daemon Unix socket")
	_ = fs.Parse(args)

	client := ipc.NewSocketClient(*socketPath)
	_, msg, err := client.SetPaused(paused)
	if err != nil {
		return fmt.Errorf("%w (is quietclock.service running?)", err)
	}
	fmt.Println(msg)
	return nil
}

func runStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	socketPath := fs.String("socket", config.DefaultSocketPath, "Path to daemon Unix socket")
	asJSON := fs.Bool("json", false, "Output raw JSON status")
	_ = fs.Parse(args)

	client := ipc.NewSocketClient(*socketPath)
	st, err := client.GetStatus()
	if err != nil {
		return fmt.Errorf("%w (is quietclock.service running?)", err)
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(st)
	}

	prof := st.Profiles[st.ActiveProfile]
	fanStr := formatFanSummary(st)
	pwrStr := "n/a"
	if st.Telemetry.RAPL.Available {
		pwrStr = fmt.Sprintf("%.1fW", st.Telemetry.RAPL.PowerWatts)
	}
	fmt.Printf("Profile: %-11s Phase: %-9s Temp: %.1f°C/%.0f°C  Load: %.0f%%  P-Cap: %.0f%%  Power: %s  Fan: %s\n",
		st.ActiveProfile, st.Phase, st.Telemetry.PackageTempC, prof.TargetTempC,
		st.Telemetry.TotalLoadPct, st.PCoreCapPct, pwrStr, fanStr)
	return nil
}

func formatFanSummary(st controller.Status) string {
	fc := st.Telemetry.FanControl
	if len(st.Telemetry.Fans) > 0 {
		f := st.Telemetry.Fans[0]
		switch {
		case f.RPM >= 0 && f.SpeedPct >= 0:
			return fmt.Sprintf("%d RPM (%.0f%% %s/%s)", f.RPM, f.SpeedPct, st.FanMode, fc.Backend)
		case f.RPM >= 0:
			return fmt.Sprintf("%d RPM (%s)", f.RPM, f.Source)
		case f.SpeedPct >= 0:
			return fmt.Sprintf("%.0f%% (%s/%s)", f.SpeedPct, st.FanMode, fc.Backend)
		}
	}
	if fc.DirectControl {
		return fmt.Sprintf("%.0f%% (%s/%s)", st.FanAppliedPct, st.FanMode, fc.Backend)
	}
	if fc.PlatformProfileAvail && fc.PlatformProfile != "" {
		return fmt.Sprintf("EC:%s", fc.PlatformProfile)
	}
	return "EC hidden (run probe)"
}

func runProfiles(args []string) error {
	fs := flag.NewFlagSet("profiles", flag.ExitOnError)
	cfgPath := fs.String("config", config.DefaultConfigPath, "Path to config.toml")
	_ = fs.Parse(args)

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	fmt.Printf("%-12s %-7s %-14s %-9s %-10s %-14s %-12s %s\n",
		"PROFILE", "TARGET", "P-CORE CAP", "TURBO", "PL1/PL2", "FAN MODE/MAX", "ACPI", "DESCRIPTION")
	for _, name := range cfg.ProfileNames() {
		p := cfg.Profiles[name]
		rapl := "stock"
		if p.PL1Watts > 0 || p.PL2Watts > 0 {
			rapl = fmt.Sprintf("%.0f/%.0fW", p.PL1Watts, p.PL2Watts)
		}
		fanCol := fmt.Sprintf("%s/%.0f%%", p.FanMode, p.FanMaxPct)
		acpiCol := p.PlatformProfile
		if acpiCol == "" {
			acpiCol = "-"
		}
		fmt.Printf("%-12s %4.0f°C  %3.0f%% -> %3.0f%%   %-9s %-10s %-14s %-12s %s\n",
			name, p.TargetTempC, p.PCoreCruisePct, p.PCoreBoostPct,
			p.TurboMode, rapl, fanCol, acpiCol, p.Description)
	}
	return nil
}

func runProbe(args []string) error {
	fs := flag.NewFlagSet("probe", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "Output raw JSON probe report")
	_ = fs.Parse(args)

	rep := hardware.ProbeSystem("/sys", "/proc")
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	fmt.Print(hardware.FormatProbeReport(rep))
	return nil
}
