package main

import (
	"fmt"
	"github.com/Masturbain/quietclock/internal/config"
	"os"
	"path/filepath"
)

// Version is injected at build time via -ldflags "-X main.Version=...".
var Version = "v1.4.1"

func main() {
	// Installed as `powerprofilesctl` (symlink), quietclock stands in for the
	// tool that shipped with power-profiles-daemon.
	if filepath.Base(os.Args[0]) == "powerprofilesctl" {
		if err := runPower(os.Args[1:]); err != nil {
			fmt.Fprintf(os.Stderr, "powerprofilesctl: %v\n", err)
			os.Exit(1)
		}
		return
	}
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
	case "power", "powerprofilesctl":
		err = runPower(args)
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
  quietclock power <get|set|list|launch>  Desktop power profiles over D-Bus (powerprofilesctl compatible)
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
