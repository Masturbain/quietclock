package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Masturbain/quietclock/internal/powerprofiles"
	"github.com/godbus/dbus/v5"
)

const powerUsage = `Usage: quietclock power <command>   (also available as: powerprofilesctl)

  get                         Print the active desktop profile
  set <power-saver|balanced|performance>
  list                        List profiles and which quietclock profile backs them
  list-holds                  List applications holding a profile
  launch [-p profile] [-r reason] [-i app-id] -- <command...>
                              Run a command with a profile held until it exits
  version                     Print the D-Bus service version
`

// powerObject connects to whichever of the two bus names is served.
func powerObject() (dbus.BusObject, string, error) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, "", fmt.Errorf("connecting to the system bus: %w", err)
	}
	for _, e := range []struct{ name, path string }{
		{powerprofiles.UPowerName, powerprofiles.UPowerPath},
		{powerprofiles.LegacyName, powerprofiles.LegacyPath},
	} {
		var owned bool
		if conn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, e.name).Store(&owned) == nil && owned {
			return conn.Object(e.name, dbus.ObjectPath(e.path)), e.name, nil
		}
	}
	return nil, "", errors.New("no power profiles service on the bus (is quietclock running? try: sudo systemctl start quietclock)")
}

func runPower(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Print(powerUsage)
		return nil
	}
	obj, iface, err := powerObject()
	if err != nil {
		return err
	}
	prop := func(name string) (dbus.Variant, error) { return obj.GetProperty(iface + "." + name) }

	switch args[0] {
	case "get":
		v, err := prop("ActiveProfile")
		if err != nil {
			return err
		}
		fmt.Println(v.Value())
	case "set":
		if len(args) != 2 {
			return errors.New("usage: set <power-saver|balanced|performance>")
		}
		return obj.SetProperty(iface+".ActiveProfile", dbus.MakeVariant(args[1]))
	case "version":
		v, err := prop("Version")
		if err != nil {
			return err
		}
		fmt.Println(v.Value())
	case "list":
		active, err := prop("ActiveProfile")
		if err != nil {
			return err
		}
		v, err := prop("Profiles")
		if err != nil {
			return err
		}
		list, _ := v.Value().([]map[string]dbus.Variant)
		for i := len(list) - 1; i >= 0; i-- {
			name, _ := list[i]["Profile"].Value().(string)
			mark := " "
			if name == active.Value() {
				mark = "*"
			}
			fmt.Printf("%s %s:\n", mark, name)
			for _, k := range []string{"CpuDriver", "PlatformDriver", "Driver"} {
				if d, ok := list[i][k]; ok {
					fmt.Printf("    %s:\t%v\n", k, d.Value())
				}
			}
			if i > 0 {
				fmt.Println()
			}
		}
		if d, err := prop("PerformanceDegraded"); err == nil && d.Value() != "" {
			fmt.Printf("\n  Performance is degraded: %v\n", d.Value())
		}
	case "list-holds":
		v, err := prop("ActiveProfileHolds")
		if err != nil {
			return err
		}
		holds, _ := v.Value().([]map[string]dbus.Variant)
		for i, h := range holds {
			if i > 0 {
				fmt.Println()
			}
			fmt.Printf("Hold:\n  Profile:         %v\n  Application ID:  %v\n  Reason:          %v\n",
				h["Profile"].Value(), h["ApplicationId"].Value(), h["Reason"].Value())
		}
	case "launch":
		return powerLaunch(obj, iface, args[1:])
	default:
		return fmt.Errorf("unknown command %q\n\n%s", args[0], powerUsage)
	}
	return nil
}

func powerLaunch(obj dbus.BusObject, iface string, args []string) error {
	profile, reason, appID := powerprofiles.Performance, "", "quietclock power"
	var cmdline []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-p", "--profile", "-r", "--reason", "-i", "--appid":
			if i+1 >= len(args) {
				return fmt.Errorf("%s needs a value", args[i])
			}
			switch args[i] {
			case "-p", "--profile":
				profile = args[i+1]
			case "-r", "--reason":
				reason = args[i+1]
			default:
				appID = args[i+1]
			}
			i++
		case "--":
			cmdline = args[i+1:]
			i = len(args)
		default:
			cmdline = args[i:]
			i = len(args)
		}
	}
	if len(cmdline) == 0 {
		return errors.New("launch needs a command to run")
	}
	if reason == "" {
		reason = "Running " + strings.Join(cmdline, " ")
	}
	var cookie uint32
	if err := obj.Call(iface+".HoldProfile", 0, profile, reason, appID).Store(&cookie); err != nil {
		return err
	}
	defer obj.Call(iface+".ReleaseProfile", 0, cookie)

	cmd := exec.Command(cmdline[0], cmdline[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		for s := range sigs {
			_ = cmd.Process.Signal(s)
		}
	}()
	return cmd.Wait()
}
