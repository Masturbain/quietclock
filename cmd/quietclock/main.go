package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/controller"
	"github.com/Masturbain/quietclock/internal/hardware"
	"github.com/Masturbain/quietclock/internal/ipc"
	"github.com/Masturbain/quietclock/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
)

// Version is injected at build time via -ldflags "-X main.Version=...".
var Version = "v1.0.0"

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
	fmt.Printf(`quietclock %s — Dynamic CPU frequency, thermal & RAPL quietness controller for Linux

Usage:
  quietclock [tui] [flags]      Launch interactive TUI dashboard (default)
  quietclock daemon [flags]     Run the background controller daemon (for systemd)
  quietclock set <profile>      Switch active profile via running daemon
  quietclock status [--json]    Print live status (supports JSON for Waybar/Polybar)
  quietclock profiles           List available profiles and limits
  quietclock pause              Pause dynamic control and restore stock clocks
  quietclock resume             Resume dynamic control
  quietclock version            Show version

TUI Flags:
  --socket <path>               Daemon Unix socket (default: %s)
  --config <path>               Config file for --standalone/--demo (default: %s)
  --demo                        Run with a simulated 12th Gen Intel i5-1240P laptop
  --standalone                  Run controller in-process without systemd daemon

Daemon Flags:
  --config <path>               TOML config file (default: %s)
  --socket <path>               Override Unix socket path
  --demo                        Run daemon against simulated hardware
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
		backend, err = hardware.NewLinuxBackend()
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

	go ctrl.Run(ctx)

	log.Printf("quietclock daemon %s started (profile=%s socket=%s poll=%dms)",
		Version, ctrl.Status().ActiveProfile, cfg.SocketPath, cfg.PollIntervalMS)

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
			backend, err = hardware.NewLinuxBackend()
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

func runSetProfile(args []string) error {
	socketPath := config.DefaultSocketPath
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--socket" || a == "-socket" {
			if i+1 >= len(args) {
				return fmt.Errorf("--socket requires a path")
			}
			socketPath = args[i+1]
			i++
		} else if len(a) > 9 && a[:9] == "--socket=" {
			socketPath = a[9:]
		} else {
			positional = append(positional, a)
		}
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
	fmt.Printf("%s (target %.0f°C, P-cap %.0f%%)\n",
		msg, st.Profiles[st.ActiveProfile].TargetTempC, st.PCoreCapPct)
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
	fanStr := "n/a"
	if len(st.Telemetry.Fans) > 0 {
		fanStr = fmt.Sprintf("%d RPM", st.Telemetry.Fans[0].RPM)
	}
	pwrStr := "n/a"
	if st.Telemetry.RAPL.Available {
		pwrStr = fmt.Sprintf("%.1fW", st.Telemetry.RAPL.PowerWatts)
	}
	fmt.Printf("Profile: %-11s Phase: %-8s Temp: %.1f°C/%.0f°C  Load: %.0f%%  P-Cap: %.0f%%  Power: %s  Fan: %s\n",
		st.ActiveProfile, st.Phase, st.Telemetry.PackageTempC, prof.TargetTempC,
		st.Telemetry.TotalLoadPct, st.PCoreCapPct, pwrStr, fanStr)
	return nil
}

func runProfiles(args []string) error {
	fs := flag.NewFlagSet("profiles", flag.ExitOnError)
	cfgPath := fs.String("config", config.DefaultConfigPath, "Path to config.toml")
	_ = fs.Parse(args)

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	fmt.Printf("%-12s %-8s %-14s %-14s %-9s %-10s %s\n",
		"PROFILE", "TARGET", "P-CORE CAP", "E-CORE CAP", "TURBO", "PL1/PL2", "DESCRIPTION")
	for _, name := range cfg.ProfileNames() {
		p := cfg.Profiles[name]
		rapl := "stock"
		if p.PL1Watts > 0 || p.PL2Watts > 0 {
			rapl = fmt.Sprintf("%.0f/%.0fW", p.PL1Watts, p.PL2Watts)
		}
		fmt.Printf("%-12s %4.0f°C   %3.0f%% -> %3.0f%%   %3.0f%% -> %3.0f%%   %-9s %-10s %s\n",
			name, p.TargetTempC, p.PCoreCruisePct, p.PCoreBoostPct,
			p.ECoreCruisePct, p.ECoreBoostPct, p.TurboMode, rapl, p.Description)
	}
	return nil
}
