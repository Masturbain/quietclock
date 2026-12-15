package main

import (
	"context"
	"flag"
	"fmt"
	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/controller"
	"github.com/Masturbain/quietclock/internal/hardware"
	"github.com/Masturbain/quietclock/internal/ipc"
	"github.com/Masturbain/quietclock/internal/powerprofiles"
	"github.com/Masturbain/quietclock/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"
)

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

	if cfg.PowerProfiles.Enabled && !*demo {
		go powerprofiles.Run(ctx, ctrl, Version)
	}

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
