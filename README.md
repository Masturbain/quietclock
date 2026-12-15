# QuietClock

**Keep your Linux laptop quiet without giving up performance.**

[![CI](https://github.com/Masturbain/quietclock/actions/workflows/ci.yml/badge.svg)](https://github.com/Masturbain/quietclock/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Masturbain/quietclock)](https://github.com/Masturbain/quietclock/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

QuietClock is a small daemon that shapes CPU clocks and power, and drives the fan with a calm curve that ignores short bursts. You control it from a terminal dashboard.

![Dashboard](docs/screenshots/dashboard.svg)

## Features

- **Calm fan control.** Temperature is averaged, the fan holds before slowing down, and it never flickers on and off.
- **Fan curve editor.** Drag points around in the terminal and hear the result immediately.
- **Profiles.** `silent`, `quiet`, `balanced`, `performance` and `battery`, with automatic switching on unplug.
- **Burst-aware CPU control.** Brief spikes stay cool; sustained work gets full speed.
- **Replaces power-profiles-daemon.** The GNOME and KDE power mode chooser, Settings and `powerprofilesctl` control QuietClock profiles.
- **Safety first.** Critical and emergency temperatures override every setting, and stock behaviour is restored on exit.

![Fan curve editor](docs/screenshots/fan-curve.svg)

## Install

**Arch Linux:** download the package from the [latest release](https://github.com/Masturbain/quietclock/releases/latest), then:

```bash
sudo pacman -U quietclock-*.pkg.tar.zst
```

**Any distribution** (needs Go):

```bash
git clone https://github.com/Masturbain/quietclock.git
cd quietclock
make build
sudo make install
```

Then start it at boot:

```bash
sudo systemctl enable --now quietclock
```

## Use

```bash
quietclock           # dashboard (no sudo needed)
quietclock --demo    # try it on simulated hardware
quietclock set quiet # switch profile from a script or keybinding
quietclock status    # one-line summary (--json for status bars)
```

`quietclock help` lists every command.

| Key | Dashboard | Fan curve editor |
| :-- | :-- | :-- |
| `1`–`5` | Switch profile | Choose the profile to edit |
| `tab` | Open the editor | Back to the dashboard |
| `←` `→` | Previous / next profile | Select a point |
| `↑` `↓` | | Fan speed (with `shift`: ±5%) |
| `,` `.` | Fan limit | Point temperature |
| `n` / `x` | | Add / delete a point |
| `o` | | Edit response settings |
| `r` | | Restore the default curve |
| `f` | Fan mode: curve, fixed, auto | Same |
| `+` `-` / `[` `]` | Target temperature / CPU limit | |
| `p` / `a` | Pause / auto battery switch | |
| `s` / `q` | Save / quit | Save / quit |

## Tuning the fan

The editor applies changes as you make them; press `s` to keep them.

| Setting | What it does | Turn it up if |
| :-- | :-- | :-- |
| smoothing | Seconds of temperature averaging | the fan reacts to every little thing |
| hold | Wait before slowing down | the fan speeds up and down repeatedly |
| ramp up | How fast it speeds up | heat builds before the fan catches up |
| ramp down | How fast it slows down | you want it quiet again sooner |
| max fan | Ceiling for this profile | it throttles under long loads |

The same settings live in `/etc/quietclock/config.toml` as `fan_curve`, `fan_smoothing_sec`, `fan_hold_sec`, `fan_ramp_*` and `fan_max_pct`.

## Desktop integration

QuietClock speaks the same D-Bus API as power-profiles-daemon, so it can replace it. The power mode chooser in GNOME or KDE, the Settings app, `powerprofilesctl` and apps that ask for a profile (games, video players) all work, and changes made in QuietClock show up in the desktop too.

Desktops know three profiles, so each maps to one of yours in `/etc/quietclock/config.toml`:

```toml
[power_profiles]
enabled = true
power_saver = "quiet"
balanced = "balanced"
performance = "performance"
```

Installing the Arch package replaces power-profiles-daemon. On other setups, stop it first (`sudo systemctl disable --now power-profiles-daemon`) and run `quietclock power list` to check. `quietclock power` is a drop-in for `powerprofilesctl` (`get`, `set`, `list`, `launch`, `list-holds`).

## Hardware support

CPU control works on any laptop with Linux `cpufreq`. Fan control depends on what your firmware exposes: Clevo and its rebrands (TUXEDO, XMG, MEDION Erazer and others), standard `hwmon` PWM, ThinkPad, ACPI cooling devices, and raw EC registers with [NBFC](https://github.com/nbfc-linux/nbfc-linux) configs. Laptops with none of these still follow the firmware's quiet and performance modes.

Run this to see what yours supports and how to enable it:

```bash
sudo quietclock probe
```

## License

[MIT](LICENSE)
