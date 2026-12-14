package main

import (
	"fmt"
	"github.com/Masturbain/quietclock/internal/config"
	"github.com/Masturbain/quietclock/internal/hardware"
	"github.com/Masturbain/quietclock/internal/ipc"
	"strconv"
	"strings"
)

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
