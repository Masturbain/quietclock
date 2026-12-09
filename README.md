# QuietClock

**Dynamic CPU frequency, EPP, turbo, Intel RAPL, and direct fan speed controller for Linux laptops — with a real-time TUI dashboard, systemd daemon, and Arch Linux package.**

Built specifically to solve the notorious fan-revving problem on **12th Gen+ Intel Core i5/i7 hybrid (Alder Lake / Raptor Lake) laptops** (and compatible with any Linux `cpufreq` laptop, Intel or AMD).

---

## Why 12th Gen Intel Laptops Get Loud — and How QuietClock Fixes It

On 12th Gen Intel laptops (`i5-1235U`, `i5-1240P`, `i5-12450H`, `i5-12500H`, etc.), default Linux power settings allow short bursts up to **4.4+ GHz** and **45–64W PL2** for even tiny 100ms tasks (opening a browser tab, Electron apps, IDE autocomplete). Those brief power spikes heat the die and spin up aggressive vendor fan curves.

QuietClock eliminates constant fan noise **without sacrificing sustained CPU performance** by combining **CPU clock/power shaping** with **direct fan speed & EC policy control**:

1. **Anti-Spike Cruise Ceiling (`CRUISE` / `ARMING`)**: Holds P-cores and E-cores at a whisper-quiet cruise ceiling during idle and brief micro-bursts (under `boost_delay_ms`), preventing brief power spikes from heating the die.
2. **Sustained-Load Smart Boost (`BOOST`)**: Tracks both overall CPU utilization and peak single-core load. When a real workload lasts longer than `boost_delay_ms` (e.g., compiling, rendering, gaming), QuietClock smoothly ramps P-core and E-core ceilings upward and dynamically enables Turbo & higher EPP so real performance stays snappy.
3. **Closed-Loop Thermal Envelope Guard (`THERMAL` / `EMERGENCY`)**: Continuously monitors CPU package temperature (`coretemp` / `x86_pkg_temp` / `k10temp`) plus dGPU temperature (on Clevo/TUXEDO dual-fan ECs) and trims frequency ceilings right before your thermal limit. Above `critical_temp_c` / `emergency_temp_c`, thermal safety automatically overrides `fan_max_pct` and ramps fans up to 100% — and always restores BIOS auto mode on pause, exit, or sensor failure.
4. **Multi-Backend Direct Fan Control & ACPI Policy Sync**:
   - **Clevo / TUXEDO / MEDION Erazer / Tongfang (`tuxedo_io`, `clevo_acpi`, `clevo_ec`)**: Native support for `tuxedo-drivers` (`/dev/tuxedo_io`), `clevo_acpi` sysfs, **and a built-in zero-DKMS `clevo_ec` backend** (`/dev/port` I/O `0x66`/`0x62` EC cmd `0x99`) with synchronized dual-fan (CPU + GPU) speed control, stall-free minimum duty shaping, and GPU thermal safety protection out of the box.
   - **`hwmon` PWM**: Direct `pwm*` / `pwm*_enable` fan duty-cycle control (including Dell `dell_smm` write-only enable quirk; excludes GPU-only drivers).
   - **ThinkPad ACPI**: Direct `/proc/acpi/ibm/fan` (`level 0..7` / `auto`) control.
   - **ACPI Cooling Devices**: `/sys/class/thermal/cooling_device*` fan step control.
   - **Direct EC Registers (NBFC-compatible)**: Opt-in direct `/sys/kernel/debug/ec/ec0/io` (`ec_sys`) or `/dev/ec` (`acpi_ec`) register control for laptops whose BIOS/EC hides standard `hwmon` sensors — with one-command `nbfc-linux` JSON import!
   - **ACPI Platform Profile Sync**: Automatically syncs `/sys/firmware/acpi/platform_profile` (and `asus-nb-wmi` / `tuxedo_io` ODM policies) with your active QuietClock profile (`low-power`, `quiet`, `balanced`, `performance`) so the EC's own fan table shifts into quiet mode even when direct PWM registers are firmware-locked.

---

## Built-in Profiles

| Profile | Target Temp | P-Core Cap (Cruise → Boost) | Turbo | RAPL PL1/PL2 | Fan Curve Max | ACPI Policy | Best For |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: | :--- |
| **`silent`** | 54°C | 38% → 56% | `off` | 10W / 14W | 25% | `low-power` | Library, night, fans off |
| **`quiet`** *(default)* | 64°C | 50% → 92% | `dynamic` | 18W / 26W | 45% | `quiet` | Daily work: silent bursts, full sustained speed |
| **`balanced`** | 74°C | 65% → 100% | `on` | 26W / 38W | 75% | `balanced` | Snappy multitasking with moderate fan |
| **`performance`** | 88°C | 100% → 100% | `on` | 45W / 64W | 100% | `performance` | Heavy builds, gaming, full clocks |
| **`battery`** | 52°C | 32% → 48% | `off` | 8W / 12W | 25% | `low-power` | Maximum unplugged battery life |

You can customize per-profile `[[profiles.<name>.fan_curve]]` points in `/etc/quietclock/config.toml` or live-tune Target Temp (`+/-`), P-Core Cruise (`[/]`), Fan Mode (`f`), and Fan Max (`/`/`./,`) directly in the TUI and persist with `s`.

---

## Hardware Probe & Unlocking Direct Fan Control on Laptops with Hidden EC Sensors

Many modern laptops hide fan sensors from standard `hwmon` by default. Run:

```bash
sudo quietclock probe
```

`quietclock probe` inspects your DMI laptop model, Clevo/Tongfang WMI UUIDs, `tuxedo_io`, `clevo_acpi`, `hwmon` PWM nodes, `/proc/acpi/ibm/fan`, ACPI cooling devices, `/sys/firmware/acpi/platform_profile`, and `ec_sys` / `/dev/ec`, and prints exact commands for your laptop:

- **MEDION Erazer / Clevo / TUXEDO / Tongfang** (e.g., MEDION Deputy P60, XMG, Schenker, PC Specialist):
  - **Zero-DKMS out of the box**: When `quietclock.service` runs as root (or under `sudo quietclock probe`), QuietClock automatically detects the Clevo WMI hardware signature and enables the built-in `clevo_ec` backend (`/dev/port` EC cmd `0x99`) for simultaneous CPU + GPU fan speed control and GPU temperature monitoring.
  - **Optional kernel driver** (if Secure Boot / kernel lockdown blocks `/dev/port` or you prefer kernel-mediated ioctl control + WMI ODM profiles):
    ```bash
    yay -S tuxedo-drivers-dkms linux-headers
    sudo modprobe tuxedo_io
    ```
- **ThinkPad**:
  ```bash
  echo 'options thinkpad_acpi fan_control=1' | sudo tee /etc/modprobe.d/thinkpad_acpi.conf
  sudo modprobe -r thinkpad_acpi && sudo modprobe thinkpad_acpi
  ```
- **Dell**:
  ```bash
  sudo modprobe dell-smm-hwmon   # or with ignore_dmi=1 if not whitelisted
  ```
- **ASUS**: Ensure `asus_nb_wmi` or `asus_ec_sensors` is loaded (QuietClock syncs `throttle_thermal_policy` / `platform_profile` automatically).
- **HP, Acer, Lenovo IdeaPad, MSI, Gigabyte, etc. (via EC registers / NBFC)**:
  1. Load `ec_sys` with write support (or install `acpi_ec-dkms` from AUR):
     ```bash
     sudo modprobe ec_sys write_support=1
     ```
  2. Install `nbfc-linux` from the AUR (for its community laptop EC register database) and find/import your laptop model:
     ```bash
     quietclock fan list-nbfc
     sudo quietclock fan import-nbfc "/usr/share/nbfc/configs/<YourModel>.json"
     sudo systemctl restart quietclock.service
     ```

---

## Installation (Arch Linux)

### Option 1: Install pre-built Arch Linux package from GitHub Releases (Fastest)

Download the `.pkg.tar.zst` package from the [latest release](https://github.com/Masturbain/quietclock/releases/latest) and install with `pacman`:

```bash
curl -LO https://github.com/Masturbain/quietclock/releases/download/v1.2.0/quietclock-1.2.0-1-x86_64.pkg.tar.zst
sudo pacman -U quietclock-1.2.0-1-x86_64.pkg.tar.zst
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

> **Safe Hardware Restore**: When `quietclock.service` stops (or when you press `p` to pause), QuietClock automatically restores your CPU's original `scaling_max_freq`, `energy_performance_preference`, `no_turbo`, Intel RAPL `PL1`/`PL2`, ACPI `platform_profile`, and returns fan control to BIOS automatic mode.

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
| `f` | Cycle active profile Fan Mode (`curve` → `fixed` → `auto`) |
| `,` / `.` (or `<` / `>`) | Live-tune Fan Max % (or Fixed Fan %) by ±5% |
| `p` | Pause / Resume dynamic control (restores stock clocks & BIOS auto fan while paused) |
| `a` | Toggle automatic AC / Battery profile switching |
| `s` | Save live-tuned settings to `/etc/quietclock/config.toml` |
| `q` / `Ctrl+C` | Quit TUI (daemon keeps running in background) |

### CLI & Status Bar Integration (Waybar / Polybar / Keybindings)

```bash
quietclock set silent             # Switch profile instantly
quietclock set quiet
quietclock set performance
quietclock fan status             # Inspect fan backend, duty %, curves, & safety thresholds
quietclock fan mode fixed 35      # Lock fan at 35% duty (subject to thermal safety limits)
quietclock fan mode curve         # Return to profile temperature->fan curve
quietclock fan mode auto          # Hand fan control back to BIOS
quietclock fan max 40             # Cap active profile fan speed at 40%
quietclock probe                  # Diagnose fan/EC/ACPI hardware interfaces
quietclock status                 # One-line telemetry summary
quietclock status --json          # Full JSON telemetry for Waybar/scripts
quietclock profiles               # List configured profiles & fan policies
quietclock pause                  # Restore stock clocks & BIOS fan temporarily
quietclock resume                 # Re-enable dynamic control
```

---

## Configuration

The daemon reads `/etc/quietclock/config.toml` and persists the last chosen profile in `/var/lib/quietclock/state.json` across reboots. Existing v1.0.0 configs upgrade seamlessly with default `[fan]` and per-profile fan curve settings applied automatically.

- **Socket permissions**: By default `/run/quietclock/quietclock.sock` uses mode `0666` so desktop users can control profiles via the TUI without `sudo`. To restrict access to a specific group (e.g., `wheel`), set `socket_mode = "0660"` and `socket_group = "wheel"` in `/etc/quietclock/config.toml`.
- **Intel RAPL note**: QuietClock automatically clamps configured `pl1_watts`/`pl2_watts` to your hardware's `max_power_uw` and skips RAPL gracefully if unavailable or locked by BIOS.

---

## License

MIT License — see [LICENSE](LICENSE).
