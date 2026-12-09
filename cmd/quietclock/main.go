package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/controller"
	"github.com/Masturbain/quietclock/internal/hardware"
	"github.com/Masturbain/quietclock/internal/ipc"
	"github.com/Masturbain/quietclock/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
)

// Version is injected at build time via -ldflags "-X main.Version=...".
var Version = "v1.2.0"

func main() {
	if len(os.Args) < 2 {
		if err := runTUI(nil); err != nil {
			fmt.Fprintf(os.Stderr, "quietclock: %v\n", err)
			os.Exit(1)
		}
		return
	}

	sub := os.Args[1]
	args := os.Args[2:]

	// If first arg looks like a flag (e.g. `quietclock --demo`), treat as `tui` subcommand.
	if len(sub) > 0 && sub[0] == '-' {
		switch sub {
		case "-h", "--help":
			printUsage()
			return
		case "-v", "--version":
			fmt.Printf("quietclock %s\n", Version)
			return
		default:
			if err := runTUI(os.Args[1:]); err != nil {
				fmt.Fprintf(os.Stderr, "quietclock: %v\n", err)
				os.Exit(1)
			}
			return
		}
	}

	var err error
	switch sub {
	case "tui":
		err = runTUI(args)
	case "daemon":
		err = runDaemon(args)
	case "set":
		err = runSetProfile(args)
	case "status":
		err = runStatus(args)
	case "profiles":
		err = runProfiles(args)
	case "fan":
		err = runFan(args)
	case "probe":
		err = runProbe(args)
	case "pause":
		err = runPause(args, true)
	case "resume":
		err = runPause(args, false)
	case "version":
		fmt.Printf("quietclock %s\n", Version)
	case "help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", sub)
		printUsage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "quietclock %s: %v\n", sub, err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Printf(`quietclock %s — Dynamic CPU clock, thermal, RAPL & fan speed controller for Linux

Usage:
  quietclock [tui] [flags]               Launch interactive TUI dashboard (default)
  quietclock daemon [flags]              Run the background controller daemon (for systemd)
  quietclock set <profile>               Switch active profile via running daemon
  quietclock status [--json]             Print live status (supports JSON for Waybar/Polybar)
  quietclock profiles                    List available profiles, CPU caps, and fan curves
  quietclock fan <subcommand>            Inspect and configure direct fan speed control
  quietclock probe [--json]              Inspect hardware fan/EC/ACPI interfaces & unlock steps
  quietclock pause                       Pause dynamic control and restore stock clocks & fans
  quietclock resume                      Resume dynamic control
  quietclock version                     Show version

Fan Subcommands:
  quietclock fan status                  Show fan backend, mode, speeds, and thermal thresholds
  quietclock fan mode <curve|auto|fixed> [pct]
                                         Set fan mode (with optional fixed duty %%)
  quietclock fan max <pct>               Cap maximum fan speed %% for active profile
  quietclock fan list-nbfc               Find matching NBFC laptop EC configs for this hardware
  quietclock fan import-nbfc <file.json> Import an NBFC JSON config into config.toml

TUI Flags:
  --socket <path>                        Daemon Unix socket (default: %s)
  --config <path>                        Config file for --standalone/--demo (default: %s)
  --demo                                 Run with a simulated 12th Gen Intel i5-1240P laptop
  --standalone                           Run controller in-process without systemd daemon

Daemon Flags:
  --config <path>                        TOML config file (default: %s)
  --socket <path>                        Override Unix socket path
  --demo                                 Run daemon against simulated hardware
`, Version, config.DefaultSocketPath, config.DefaultConfigPath, config.DefaultConfigPath)
}

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	cfgPath := fs.String("config", config.DefaultConfigPath, "Path to config.toml")
	sockOverride := fs.String("socket", "", "Override Unix socket path")
	demo := fs.Bool("demo", false, "Use simulated 12th gen Intel hardware")
	_ = fs.Parse(args)

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	if *sockOverride != "" {
		cfg.SocketPath = *sockOverride
	}

	var backend hardware.Backend
	if *demo {
		backend = hardware.NewMockBackend(true)
	} else {
		backend, err = hardware.NewLinuxBackend(cfg.Fan)
		if err != nil {
			return fmt.Errorf("initializing Linux hardware backend: %w", err)
		}
	}

	ctrl, err := controller.New(cfg, *cfgPath, backend, Version, false, *demo)
	if err != nil {
		return err
	}

	sockMode, err := cfg.ParsedSocketMode()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	ctrl.Step(time.Now())
	go ctrl.Run(ctx)

	st := ctrl.Status()
	log.Printf("quietclock daemon %s started (profile=%s fan_backend=%s direct_fan=%v socket=%s poll=%dms)",
		Version, st.ActiveProfile, st.Telemetry.FanControl.Backend, st.Telemetry.FanControl.DirectControl, cfg.SocketPath, cfg.PollIntervalMS)

	srv := ipc.NewServer(cfg.SocketPath, sockMode, cfg.SocketGroup, ctrl)
	if err := srv.ListenAndServe(ctx); err != nil {
		return err
	}
	log.Printf("quietclock daemon stopped cleanly")
	return nil
}

func runTUI(args []string) error {
	fs := flag.NewFlagSet("tui", flag.ExitOnError)
	cfgPath := fs.String("config", config.DefaultConfigPath, "Path to config.toml")
	socketPath := fs.String("socket", config.DefaultSocketPath, "Path to daemon Unix socket")
	demo := fs.Bool("demo", false, "Run TUI with a simulated 12th Gen Intel i5-1240P")
	standalone := fs.Bool("standalone", false, "Run controller in-process instead of connecting to daemon")
	_ = fs.Parse(args)

	var client ipc.ControlClient
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if *demo || *standalone {
		cfg, err := config.Load(*cfgPath)
		if err != nil {
			return err
		}
		var backend hardware.Backend
		readOnly := false
		if *demo {
			backend = hardware.NewMockBackend(true)
		} else {
			backend, err = hardware.NewLinuxBackend(cfg.Fan)
			if err != nil {
				return fmt.Errorf("initializing Linux hardware backend: %w", err)
			}
			if os.Geteuid() != 0 {
				readOnly = true
			}
		}
		ctrl, err := controller.New(cfg, *cfgPath, backend, Version, readOnly, *demo)
		if err != nil {
			return err
		}
		go ctrl.Run(ctx)
		client = ipc.NewLocalClient(ctrl)
	} else {
		client = ipc.NewSocketClient(*socketPath)
	}

	p := tea.NewProgram(tui.NewModel(client), tea.WithAltScreen())
	_, err := p.Run()
	return err
}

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

func runFan(args []string) error {
	if len(args) == 0 {
		return runFanStatus(nil)
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "status":
		return runFanStatus(rest)
	case "mode":
		return runFanMode(rest)
	case "max":
		return runFanMax(rest)
	case "import-nbfc":
		return runFanImportNBFC(rest)
	case "list-nbfc":
		return runFanListNBFC()
	default:
		return fmt.Errorf("unknown fan subcommand %q (expected status, mode, max, import-nbfc, or list-nbfc)", sub)
	}
}

func runFanStatus(args []string) error {
	socketPath, _, err := extractSocketFlag(args)
	if err != nil {
		return err
	}
	client := ipc.NewSocketClient(socketPath)
	st, err := client.GetStatus()
	if err != nil {
		return fmt.Errorf("%w (is quietclock.service running?)", err)
	}

	fc := st.Telemetry.FanControl
	prof := st.Profiles[st.ActiveProfile]
	fmt.Printf("Active Profile:   %s\n", st.ActiveProfile)
	fmt.Printf("Fan Backend:      %s (direct_control=%v)\n", fc.Backend, fc.DirectControl)
	fmt.Printf("Fan Policy:       mode=%s  target=%.0f%%  applied=%.0f%%  bounds=%.0f%%..%.0f%%  fixed=%.0f%%\n",
		st.FanMode, st.FanTargetPct, st.FanAppliedPct, prof.FanMinPct, prof.FanMaxPct, prof.FanFixedPct)
	fmt.Printf("Thermal Safety:   critical=%.0f°C  emergency=%.0f°C  emergency_active=%v\n",
		st.FanConfig.CriticalTempC, st.FanConfig.EmergencyTempC, st.FanEmergency)
	if fc.PlatformProfileAvail {
		fmt.Printf("ACPI Platform:    active=%s  choices=%v\n", fc.PlatformProfile, fc.PlatformProfileChoices)
	}
	if len(st.Telemetry.Fans) > 0 {
		fmt.Println("Fans:")
		for _, f := range st.Telemetry.Fans {
			rpmStr := "n/a"
			if f.RPM >= 0 {
				rpmStr = fmt.Sprintf("%d RPM", f.RPM)
			}
			pctStr := "n/a"
			if f.SpeedPct >= 0 {
				pctStr = fmt.Sprintf("%.0f%%", f.SpeedPct)
			}
			fmt.Printf("  - %-18s [%s]  rpm=%-9s duty=%-5s controllable=%v manual=%v\n",
				f.Name, f.Source, rpmStr, pctStr, f.Controllable, f.ManualMode)
		}
	} else {
		fmt.Println("Fans:             none exposed by EC/kernel")
	}
	if fc.Hint != "" {
		fmt.Printf("Hint:             %s\n", fc.Hint)
	}
	return nil
}

func runFanMode(args []string) error {
	socketPath, positional, err := extractSocketFlag(args)
	if err != nil {
		return err
	}
	if len(positional) < 1 {
		return fmt.Errorf("usage: quietclock fan mode <curve|auto|fixed> [pct] [--socket <path>]")
	}
	mode := config.FanMode(strings.ToLower(positional[0]))
	var fixedPct *float64
	if len(positional) >= 2 {
		v, err := strconv.ParseFloat(positional[1], 64)
		if err != nil {
			return fmt.Errorf("invalid percentage %q: %w", positional[1], err)
		}
		fixedPct = &v
	}

	client := ipc.NewSocketClient(socketPath)
	_, msg, err := client.SetFanMode(mode, fixedPct)
	if err != nil {
		return fmt.Errorf("%w (is quietclock.service running?)", err)
	}
	fmt.Println(msg)
	return nil
}

func runFanMax(args []string) error {
	socketPath, positional, err := extractSocketFlag(args)
	if err != nil {
		return err
	}
	if len(positional) < 1 {
		return fmt.Errorf("usage: quietclock fan max <pct> [--socket <path>]")
	}
	pct, err := strconv.ParseFloat(positional[0], 64)
	if err != nil {
		return fmt.Errorf("invalid percentage %q: %w", positional[0], err)
	}
	client := ipc.NewSocketClient(socketPath)
	_, msg, err := client.SetFanMax(pct)
	if err != nil {
		return fmt.Errorf("%w (is quietclock.service running?)", err)
	}
	fmt.Println(msg)
	return nil
}

func runFanImportNBFC(args []string) error {
	cfgPath := config.DefaultConfigPath
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--config" || a == "-config" {
			if i+1 >= len(args) {
				return fmt.Errorf("--config requires a path")
			}
			cfgPath = args[i+1]
			i++
		} else if strings.HasPrefix(a, "--config=") {
			cfgPath = strings.TrimPrefix(a, "--config=")
		} else {
			positional = append(positional, a)
		}
	}
	if len(positional) < 1 {
		return fmt.Errorf("usage: quietclock fan import-nbfc <model-config.json> [--config <path>]")
	}
	jsonPath := positional[0]

	ecCfg, modelName, err := config.ImportNBFCJSON(jsonPath)
	if err != nil {
		return err
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	cfg.Fan.Enabled = true
	cfg.Fan.Backend = "ec"
	cfg.Fan.NBFCConfig = ""
	cfg.Fan.EC = ecCfg

	if err := cfg.Save(cfgPath); err != nil {
		return err
	}

	fmt.Printf("Imported NBFC model %q (%d fan(s), %d init writes) into %s\n",
		modelName, len(ecCfg.Fans), len(ecCfg.InitWrites), cfgPath)
	fmt.Println("Next steps:")
	fmt.Println("  1. Ensure EC write access is loaded: sudo modprobe ec_sys write_support=1")
	fmt.Println("  2. Restart the daemon:               sudo systemctl restart quietclock.service")
	return nil
}

func runFanListNBFC() error {
	vendor, product := hardware.ReadDMI("/sys")
	fmt.Printf("Hardware DMI: %s %s\n", vendor, product)
	matches := config.FindMatchingNBFCConfigs(vendor, product, nil)
	if len(matches) == 0 {
		fmt.Println("No matching NBFC configs found in /usr/share/nbfc/configs.")
		fmt.Println("Install 'nbfc-linux' from the AUR to populate /usr/share/nbfc/configs, or pass any NBFC JSON path directly to:")
		fmt.Println("  sudo quietclock fan import-nbfc <path-to-config.json>")
		return nil
	}
	fmt.Println("Top matching NBFC configs:")
	for _, m := range matches {
		fmt.Printf("  - %-40s (%s)\n", m.NotebookModel, m.Path)
	}
	fmt.Printf("\nImport with:\n  sudo quietclock fan import-nbfc %q\n", matches[0].Path)
	return nil
}
