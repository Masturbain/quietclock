# QuietClock

**Dynamic CPU frequency, EPP, turbo, and Intel RAPL thermal controller for Linux laptops — with a real-time TUI dashboard, systemd daemon, and Arch Linux package.**

Built specifically to solve the notorious fan-revving problem on **12th Gen+ Intel Core i5/i7 hybrid (Alder Lake / Raptor Lake) laptops** (and compatible with any Linux `cpufreq` laptop, Intel or AMD).

---

## Why 12th Gen Intel Laptops Get Loud — and How QuietClock Fixes It

On 12th Gen Intel laptops (`i5-1235U`, `i5-1240P`, `i5-12450H`, `i5-12500H`, etc.), default Linux power settings allow short bursts up to **4.4+ GHz** and **45–64W PL2** for even tiny 100ms tasks (opening a browser tab, Electron apps, IDE autocomplete). Those brief power spikes cause instant CPU die temperature spikes, which trigger the laptop's EC fan curve to ramp loudly every few seconds.

QuietClock eliminates constant fan noise **without sacrificing sustained CPU performance** using a three-stage closed-loop controller:

1. **Anti-Spike Cruise Ceiling (`CRUISE` / `ARMING`)**: Holds P-cores and E-cores at a smooth, whisper-quiet cruise ceiling during idle and brief micro-bursts (under `boost_delay_ms`), preventing brief power spikes from heating the die.
2. **Sustained-Load Smart Boost (`BOOST`)**: Tracks both overall CPU utilization and peak single-core load. When a real workload lasts longer than `boost_delay_ms` (e.g., compiling, rendering, gaming), QuietClock smoothly ramps P-core and E-core ceilings upward and dynamically enables Turbo & higher EPP so real performance stays snappy.
3. **Closed-Loop Thermal Envelope Guard (`THERMAL`)**: Continuously monitors CPU package temperature (`coretemp` / `x86_pkg_temp` / `k10temp`) and smoothly trims the dynamic frequency ceiling right before the laptop's noisy fan-ramp threshold — keeping clocks at the **highest sustainable frequency inside your quiet thermal envelope**.
4. **Hybrid P-Core / E-Core + Intel RAPL Awareness**: Detects Alder Lake P-cores and E-cores automatically (`/sys/devices/cpu_core/cpus` & `/sys/devices/cpu_atom/cpus`), caps power-hungry P-cores tighter than E-cores, and optionally bounds Intel RAPL `PL1`/`PL2` wattage to eliminate burst heat spikes at the source.

---

## Built-in Profiles

| Profile | Target Temp | P-Core Cap (Cruise → Boost) | E-Core Cap (Cruise → Boost) | Turbo | RAPL PL1/PL2 | Best For |
| :--- | :---: | :---: | :---: | :---: | :---: | :--- |
| **`silent`** | 54°C | 38% → 56% | 55% → 72% | `off` | 10W / 14W | Library, night, fans off |
| **`quiet`** *(default)* | 64°C | 50% → 92% | 65% → 95% | `dynamic` | 18W / 26W | Daily work: silent bursts, full sustained speed |
| **`balanced`** | 74°C | 65% → 100% | 80% → 100% | `on` | 26W / 38W | Snappy multitasking with moderate fan |
| **`performance`** | 88°C | 100% → 100% | 100% → 100% | `on` | 45W / 64W | Heavy builds, gaming, full clocks |
| **`battery`** | 52°C | 32% → 48% | 50% → 65% | `off` | 8W / 12W | Maximum unplugged battery life |

You can also add custom profiles in `/etc/quietclock/config.toml` or live-tune Target Temp (`+/-`) and P-Core Cruise Ceiling (`[/]`) directly in the TUI and persist with `s`.

---

## Installation (Arch Linux)

### Option 1: Install pre-built Arch Linux package from GitHub Releases (Fastest)

Download the `.pkg.tar.zst` package from the [latest release](https://github.com/Masturbain/quietclock/releases/latest) and install with `pacman`:

```bash
curl -LO https://github.com/Masturbain/quietclock/releases/download/v1.0.0/quietclock-1.0.0-1-x86_64.pkg.tar.zst
sudo pacman -U quietclock-1.0.0-1-x86_64.pkg.tar.zst
```

### Option 2: Build locally with `makepkg`

```bash
git clone https://github.com/Masturbain/quietclock.git
cd quietclock/packaging/arch
makepkg -si
```

### Option 3: Build from source on any Linux distro

```bash
git clone https://github.com/Masturbain/quietclock.git
cd quietclock
make build
sudo make install
```

---

## Enable Auto-Start on Boot (systemd)

```bash
sudo systemctl enable --now quietclock.service
```

Check daemon status and logs:

```bash
systemctl status quietclock.service
journalctl -u quietclock.service -f
```

> **Safe Hardware Restore**: When `quietclock.service` stops (or when you press `p` to pause), QuietClock automatically restores your CPU's original `scaling_max_freq`, `energy_performance_preference`, `no_turbo`, and Intel RAPL `PL1`/`PL2` values.

---

## Usage

### Interactive TUI Dashboard (no `sudo` needed)

```bash
quietclock
```

Want to preview the TUI with a simulated 12th Gen Intel Core i5-1240P workload?

```bash
quietclock --demo
```

#### TUI Keybindings

| Key | Action |
| :--- | :--- |
| `↑` / `↓` or `j` / `k` | Navigate profile list |
| `Enter` / `Space` | Activate highlighted profile |
| `1` – `5` | Instant profile switch (`silent`, `quiet`, `balanced`, `performance`, `battery`) |
| `+` / `-` | Live-tune active profile Target Temperature (±1°C) |
| `[` / `]` | Live-tune active profile P-Core Cruise Ceiling (±3%) |
| `p` | Pause / Resume dynamic control (restores stock clocks while paused) |
| `a` | Toggle automatic AC / Battery profile switching |
| `s` | Save live-tuned settings to `/etc/quietclock/config.toml` |
| `q` / `Ctrl+C` | Quit TUI (daemon keeps running in background) |

### CLI & Status Bar Integration (Waybar / Polybar / Keybindings)

```bash
quietclock set silent       # Switch profile instantly
quietclock set quiet
quietclock set performance
quietclock status           # One-line telemetry summary
quietclock status --json    # Full JSON telemetry for Waybar/scripts
quietclock profiles         # List configured profiles
quietclock pause            # Restore stock clocks temporarily
quietclock resume           # Re-enable dynamic control
```

---

## Configuration

The daemon reads `/etc/quietclock/config.toml` and persists the last chosen profile in `/var/lib/quietclock/state.json` across reboots.

- **Socket permissions**: By default `/run/quietclock/quietclock.sock` uses mode `0666` so desktop users can control profiles via the TUI without `sudo`. To restrict access to a specific group (e.g., `wheel`), set `socket_mode = "0660"` and `socket_group = "wheel"` in `/etc/quietclock/config.toml`.
- **Intel RAPL note**: QuietClock automatically clamps configured `pl1_watts`/`pl2_watts` to your hardware's `max_power_uw` and skips RAPL gracefully if unavailable or locked by BIOS.

---

## License

MIT License — see [LICENSE](LICENSE).
