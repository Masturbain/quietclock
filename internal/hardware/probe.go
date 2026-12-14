package hardware

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Masturbain/quietclock/internal/config"
)

// HwmonProbeEntry describes a single hwmon fan/PWM interface found during probing.
type HwmonProbeEntry struct {
	HwmonDir       string `json:"hwmon_dir"`
	Chip           string `json:"chip"`
	FanLabel       string `json:"fan_label"`
	HasRPM         bool   `json:"has_rpm"`
	RPM            int    `json:"rpm"`
	HasPWM         bool   `json:"has_pwm"`
	PWMWritable    bool   `json:"pwm_writable"`
	HasEnable      bool   `json:"has_enable"`
	EnableWritable bool   `json:"enable_writable"`
	IgnoredGPU     bool   `json:"ignored_gpu"`
}

// ProbeReport summarizes all hardware sensors, fan interfaces, kernel modules, and unlock steps.
type ProbeReport struct {
	Vendor           string             `json:"vendor"`
	ProductName      string             `json:"product_name"`
	ProductFamily    string             `json:"product_family"`
	BIOSVersion      string             `json:"bios_version"`
	CPUModel         string             `json:"cpu_model"`
	IsHybrid         bool               `json:"is_hybrid"`
	IsRoot           bool               `json:"is_root"`
	ClevoDetected    bool               `json:"clevo_detected"`
	ClevoDetail      string             `json:"clevo_detail,omitempty"`
	TempSource       string             `json:"temp_source"`
	TempC            float64            `json:"temp_c"`
	RAPLAvailable    bool               `json:"rapl_available"`
	RAPLWritable     bool               `json:"rapl_writable"`
	HwmonFans        []HwmonProbeEntry  `json:"hwmon_fans"`
	TuxedoIODev      string             `json:"tuxedo_io_dev,omitempty"`
	TuxedoIOWritable bool               `json:"tuxedo_io_writable"`
	ClevoACPIPresent bool               `json:"clevo_acpi_present"`
	DevPortExists    bool               `json:"dev_port_exists"`
	DevPortWritable  bool               `json:"dev_port_writable"`
	ThinkPadPresent  bool               `json:"thinkpad_present"`
	ThinkPadCmds     bool               `json:"thinkpad_cmds"`
	ThinkPadWrite    bool               `json:"thinkpad_writable"`
	ACPIFans         []string           `json:"acpi_fans"`
	PlatformProfile  string             `json:"platform_profile"`
	PlatformChoices  []string           `json:"platform_choices"`
	PlatformWrite    bool               `json:"platform_writable"`
	ECSysExists      bool               `json:"ec_sys_exists"`
	ECSysWritable    bool               `json:"ec_sys_writable"`
	ECDevExists      bool               `json:"ec_dev_exists"`
	ECDevWritable    bool               `json:"ec_dev_writable"`
	NBFCJsonExists   bool               `json:"nbfc_json_exists"`
	NBFCMatchDirs    []config.NBFCMatch `json:"nbfc_matches"`
	LoadedModules    map[string]bool    `json:"loaded_modules"`
	ActiveBackend    string             `json:"active_backend"`
	DirectControl    bool               `json:"direct_control"`
	Recommendations  []string           `json:"recommendations"`
}

// ReadDMI reads DMI sys_vendor and product_name under sysRoot.
func ReadDMI(sysRoot string) (vendor, product string) {
	dmiDir := filepath.Join(sysRoot, "class", "dmi", "id")
	vendor = strings.TrimSpace(readStringFile(filepath.Join(dmiDir, "sys_vendor")))
	product = strings.TrimSpace(readStringFile(filepath.Join(dmiDir, "product_name")))
	return vendor, product
}

// ProbeSystem inspects Linux sysfs/procfs/EC/NBFC interfaces and produces a diagnostic report.
func ProbeSystem(sysRoot, procRoot string) ProbeReport {
	r := ProbeReport{
		IsRoot:        os.Geteuid() == 0,
		LoadedModules: make(map[string]bool),
		ActiveBackend: "none",
	}

	dmiDir := filepath.Join(sysRoot, "class", "dmi", "id")
	r.Vendor = strings.TrimSpace(readStringFile(filepath.Join(dmiDir, "sys_vendor")))
	r.ProductName = strings.TrimSpace(readStringFile(filepath.Join(dmiDir, "product_name")))
	r.ProductFamily = strings.TrimSpace(readStringFile(filepath.Join(dmiDir, "product_family")))
	r.BIOSVersion = strings.TrimSpace(readStringFile(filepath.Join(dmiDir, "bios_version")))

	// Loaded modules
	if modData := readStringFile(filepath.Join(procRoot, "modules")); modData != "" {
		for _, line := range strings.Split(modData, "\n") {
			fields := strings.Fields(line)
			if len(fields) > 0 {
				r.LoadedModules[fields[0]] = true
			}
		}
	}

	// Backend discovery with default fan config
	defCfg := config.DefaultConfig()
	if b, err := NewLinuxBackendWithRoots(sysRoot, procRoot, defCfg.Fan); err == nil {
		r.CPUModel = b.cpuModel
		r.IsHybrid = b.isHybrid
		r.TempSource = b.tempSource
		r.RAPLAvailable = b.raplDir != ""
		r.RAPLWritable = b.raplWritable
		if b.tempPath != "" {
			if milli, err := readInt64File(b.tempPath); err == nil {
				r.TempC = float64(milli) / 1000.0
			}
		}
		if b.fanMgr != nil {
			r.ActiveBackend = b.fanMgr.activeBackend
			r.DirectControl = b.fanMgr.directControl
			r.PlatformChoices = append([]string(nil), b.fanMgr.platformChoices...)
			if b.fanMgr.tuxedoIO != nil {
				r.TuxedoIODev = b.fanMgr.tuxedoIO.devPath
				r.TuxedoIOWritable = b.fanMgr.tuxedoIO.writable
			}
			if b.fanMgr.clevoACPI != nil {
				r.ClevoACPIPresent = true
			}
			if b.fanMgr.platformPath != "" {
				r.PlatformProfile = strings.TrimSpace(readStringFile(b.fanMgr.platformPath))
				r.PlatformWrite = b.fanMgr.platformWritable
			} else if b.fanMgr.asusPolicyPath != "" {
				r.PlatformProfile = "asus-nb-wmi (" + strings.TrimSpace(readStringFile(b.fanMgr.asusPolicyPath)) + ")"
				r.PlatformWrite = b.fanMgr.asusPolicyWritable
			}
			if b.fanMgr.thinkpad != nil {
				r.ThinkPadPresent = true
				r.ThinkPadCmds = b.fanMgr.thinkpad.hasCommands
				r.ThinkPadWrite = b.fanMgr.thinkpad.writable
			}
			for _, a := range b.fanMgr.acpiFans {
				r.ACPIFans = append(r.ACPIFans, fmt.Sprintf("%s [writable=%v, max_state=%d]", a.name, a.writable, a.maxState))
			}
		}
	}

	// Scan all hwmon nodes directly (including GPU and non-writable entries for visibility)
	hwmonBase := filepath.Join(sysRoot, "class", "hwmon")
	if entries, err := os.ReadDir(hwmonBase); err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			dir := filepath.Join(hwmonBase, e.Name())
			chip := strings.TrimSpace(readStringFile(filepath.Join(dir, "name")))
			isGPU := gpuHwmonDrivers[strings.ToLower(chip)]
			idxSet := make(map[int]bool)
			for _, p := range globSafe(filepath.Join(dir, "fan*_input")) {
				num := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), "fan"), "_input")
				if id, err := strconv.Atoi(num); err == nil {
					idxSet[id] = true
				}
			}
			for _, p := range globSafe(filepath.Join(dir, "pwm*")) {
				num := strings.TrimPrefix(filepath.Base(p), "pwm")
				if id, err := strconv.Atoi(num); err == nil {
					idxSet[id] = true
				}
			}
			var ids []int
			for id := range idxSet {
				ids = append(ids, id)
			}
			sort.Ints(ids)
			for _, id := range ids {
				rpmPath := filepath.Join(dir, fmt.Sprintf("fan%d_input", id))
				pwmPath := filepath.Join(dir, fmt.Sprintf("pwm%d", id))
				enPath := filepath.Join(dir, fmt.Sprintf("pwm%d_enable", id))
				label := strings.TrimSpace(readStringFile(filepath.Join(dir, fmt.Sprintf("fan%d_label", id))))
				if label == "" {
					label = fmt.Sprintf("fan%d", id)
				}
				entry := HwmonProbeEntry{
					HwmonDir:   e.Name(),
					Chip:       chip,
					FanLabel:   label,
					IgnoredGPU: isGPU,
					RPM:        -1,
				}
				if _, err := os.Stat(rpmPath); err == nil {
					entry.HasRPM = true
					if v, err := readInt64File(rpmPath); err == nil {
						entry.RPM = int(v)
					}
				}
				if _, err := os.Stat(pwmPath); err == nil {
					entry.HasPWM = true
					entry.PWMWritable = isWritable(pwmPath)
				}
				if _, err := os.Stat(enPath); err == nil {
					entry.HasEnable = true
					entry.EnableWritable = isWritable(enPath)
				}
				r.HwmonFans = append(r.HwmonFans, entry)
			}
		}
	}

	// Clevo / Tongfang / TUXEDO / MEDION Erazer detection & devices
	clevoWMI, clevoDMI, clevoDetail := detectClevoHardware(sysRoot)
	r.ClevoDetected = clevoWMI || clevoDMI
	r.ClevoDetail = clevoDetail
	if r.TuxedoIODev == "" {
		for _, devPath := range []string{"/dev/tuxedo_io", "/dev/clevo_io"} {
			if _, err := os.Stat(devPath); err == nil {
				r.TuxedoIODev = devPath
				r.TuxedoIOWritable = isWritable(devPath)
				break
			}
		}
	}
	if !r.ClevoACPIPresent && discoverClevoACPI(sysRoot) != nil {
		r.ClevoACPIPresent = true
	}
	if _, err := os.Stat("/dev/port"); err == nil {
		r.DevPortExists = true
		r.DevPortWritable = isWritable("/dev/port")
	}

	// EC paths
	ecSysPath := filepath.Join(sysRoot, "kernel", "debug", "ec", "ec0", "io")
	if _, err := os.Stat(ecSysPath); err == nil {
		r.ECSysExists = true
		r.ECSysWritable = isWritable(ecSysPath)
	}
	if _, err := os.Stat("/dev/ec"); err == nil {
		r.ECDevExists = true
		r.ECDevWritable = isWritable("/dev/ec")
	}
	if _, err := os.Stat("/etc/nbfc/nbfc.json"); err == nil {
		r.NBFCJsonExists = true
	}

	r.NBFCMatchDirs = config.FindMatchingNBFCConfigs(r.Vendor, r.ProductName, nil)
	r.Recommendations = buildProbeRecommendations(&r)
	return r
}

func globSafe(pattern string) []string {
	m, _ := filepath.Glob(pattern)
	return m
}

func buildProbeRecommendations(r *ProbeReport) []string {
	var recs []string
	if r.DirectControl {
		recs = append(recs, fmt.Sprintf("Direct fan control is READY via '%s' backend.", r.ActiveBackend))
		return recs
	}

	vendorLower := strings.ToLower(r.Vendor + " " + r.ProductName)
	isRoot := r.IsRoot || os.Geteuid() == 0

	if !isRoot {
		if r.ClevoDetected {
			recs = append(recs, "Run 'sudo quietclock probe' to verify root access to /dev/port (Clevo EC) and Intel RAPL (systemd runs quietclock as root automatically).")
		} else {
			recs = append(recs, "Run 'sudo quietclock probe' to check root write permissions on sysfs/debugfs fan paths.")
		}
	}

	if r.ClevoDetected {
		recs = append(recs,
			"Clevo / Tongfang / MEDION Erazer chassis detected: EC hides standard hwmon sensors and ignores NBFC register configs.",
		)
		if !isRoot {
			recs = append(recs,
				"QuietClock includes a zero-DKMS 'clevo_ec' backend (/dev/port I/O 0x66/0x62 EC cmd 0x99) that activates automatically when running as root:",
				"  1) Test immediately with root:  sudo quietclock probe",
				"  2) Or start the root service:   sudo systemctl enable --now quietclock",
			)
		} else if !r.DevPortWritable {
			recs = append(recs,
				"/dev/port is blocked even as root (likely Secure Boot / kernel lockdown is active).",
				"QuietClock cannot probe EC ports directly under kernel lockdown.",
			)
		} else {
			recs = append(recs,
				"/dev/port is writable, but EC port probe did not validate register 0x07 against package temp.",
				"Force Clevo EC backend manually in /etc/quietclock/config.toml ([fan] backend = \"clevo_ec\"), or install tuxedo-drivers-dkms below.",
			)
		}
		recs = append(recs,
			"Optional kernel driver (recommended if Secure Boot blocks /dev/port or to unlock WMI profile sync):",
			"  Arch Linux AUR: yay -S tuxedo-drivers-dkms linux-headers && sudo modprobe tuxedo_io",
		)
		if r.PlatformProfile != "" {
			recs = append(recs, fmt.Sprintf("ACPI platform_profile is available (%s, choices: %s) and will sync automatically with your QuietClock profile.",
				r.PlatformProfile, strings.Join(r.PlatformChoices, ", ")))
		}
		return recs
	}

	switch {
	case strings.Contains(vendorLower, "lenovo") && strings.Contains(vendorLower, "thinkpad"):
		if r.ThinkPadPresent && !r.ThinkPadCmds {
			recs = append(recs,
				"ThinkPad EC detected but fan write control is disabled in kernel.",
				"Unlock direct 0-7 fan control:",
				"  echo 'options thinkpad_acpi fan_control=1' | sudo tee /etc/modprobe.d/thinkpad_acpi.conf",
				"  sudo modprobe -r thinkpad_acpi && sudo modprobe thinkpad_acpi",
			)
		}
	case strings.Contains(vendorLower, "dell"):
		if !r.LoadedModules["dell_smm_hwmon"] {
			recs = append(recs,
				"Load Dell SMM hwmon fan driver:",
				"  sudo modprobe dell-smm-hwmon",
			)
		} else {
			recs = append(recs,
				"dell_smm_hwmon is loaded; if pwm1/pwm1_enable is missing, BIOS disables manual SMM fan override on this model.",
				"Try 'sudo modprobe dell-smm-hwmon ignore_dmi=1' or use NBFC EC register control below.",
			)
		}
	case strings.Contains(vendorLower, "asus"):
		recs = append(recs,
			"For ASUS laptops: ensure 'asus_nb_wmi' or 'asus_ec_sensors' is loaded, or install 'asusctl' / use NBFC EC control below.",
		)
	}

	if r.PlatformProfile != "" {
		recs = append(recs, fmt.Sprintf("ACPI platform_profile is available (%s, choices: %s) and will sync automatically with your QuietClock profile.",
			r.PlatformProfile, strings.Join(r.PlatformChoices, ", ")))
	}

	// Universal EC / NBFC guidance for locked laptops (HP, Acer, Lenovo IdeaPad, MSI, Dell, etc.)
	if !r.ECSysExists && !r.ECDevExists {
		recs = append(recs,
			"To unlock direct Embedded Controller (EC) fan control on laptops that hide hwmon sensors:",
			"  1) Load ec_sys with write support (requires Secure Boot off or kernel parameter):",
			"       sudo modprobe ec_sys write_support=1",
			"     (Persist across boots: echo 'options ec_sys write_support=1' | sudo tee /etc/modprobe.d/ec_sys.conf && echo ec_sys | sudo tee /etc/modules-load.d/ec_sys.conf)",
			"     (Or install 'acpi_ec-dkms' from the AUR if ec_sys is unavailable on your kernel.)",
		)
	} else if !r.ECSysWritable && !r.ECDevWritable && isRoot {
		recs = append(recs,
			"EC device exists at /sys/kernel/debug/ec/ec0/io but is read-only.",
			"Reload ec_sys with write support: sudo modprobe -r ec_sys && sudo modprobe ec_sys write_support=1",
		)
	}

	if len(r.NBFCMatchDirs) > 0 {
		recs = append(recs,
			fmt.Sprintf("Found matching NBFC fan config for your laptop: %s", r.NBFCMatchDirs[0].NotebookModel),
			fmt.Sprintf("Import it directly into QuietClock: sudo quietclock fan import-nbfc %q", r.NBFCMatchDirs[0].Path),
		)
	} else {
		recs = append(recs,
			"  2) Install 'nbfc-linux' from AUR (for the community laptop EC register database) and import your model:",
			"       quietclock fan list-nbfc",
			"       sudo quietclock fan import-nbfc /usr/share/nbfc/configs/<YourModel>.json",
		)
	}

	return recs
}

// FormatProbeReport formats a ProbeReport into a human-readable diagnostic output.
func FormatProbeReport(r ProbeReport) string {
	var sb strings.Builder
	sb.WriteString("QuietClock Hardware & Fan Control Probe\n")
	sb.WriteString("=======================================\n")
	sb.WriteString(fmt.Sprintf("System:       %s %s (%s)\n", r.Vendor, r.ProductName, r.BIOSVersion))
	if r.ClevoDetected {
		detail := r.ClevoDetail
		if detail == "" {
			detail = "Clevo WMI/DMI"
		}
		sb.WriteString(fmt.Sprintf("Chassis:      Clevo / Tongfang compatible (%s)\n", detail))
	}
	arch := "Standard"
	if r.IsHybrid {
		arch = "Intel Hybrid P+E"
	}
	sb.WriteString(fmt.Sprintf("CPU:          %s [%s]\n", r.CPUModel, arch))
	if r.TempSource != "" {
		sb.WriteString(fmt.Sprintf("Package Temp: %.1f°C (%s)\n", r.TempC, r.TempSource))
	} else {
		sb.WriteString("Package Temp: not detected\n")
	}
	if r.IsRoot {
		sb.WriteString("Running as:   root\n")
	} else {
		sb.WriteString("Running as:   non-root (run 'sudo quietclock probe' for accurate EC/RAPL/port permissions)\n")
	}
	sb.WriteString(fmt.Sprintf("Intel RAPL:   available=%v writable=%v\n", r.RAPLAvailable, r.RAPLWritable))
	sb.WriteString(fmt.Sprintf("Fan Backend:  %s (direct_control=%v)\n\n", r.ActiveBackend, r.DirectControl))

	sb.WriteString("Detected Fan / Thermal Interfaces:\n")
	if len(r.HwmonFans) == 0 {
		sb.WriteString("  - hwmon fans/PWM: none exposed by EC/kernel\n")
	} else {
		for _, h := range r.HwmonFans {
			tag := ""
			if h.IgnoredGPU {
				tag = " [GPU - ignored]"
			}
			sb.WriteString(fmt.Sprintf("  - %s (%s/%s): rpm=%d pwm=%v(write=%v) enable=%v(write=%v)%s\n",
				h.HwmonDir, h.Chip, h.FanLabel, h.RPM, h.HasPWM, h.PWMWritable, h.HasEnable, h.EnableWritable, tag))
		}
	}

	if r.TuxedoIODev != "" {
		sb.WriteString(fmt.Sprintf("  - tuxedo_io (%s): present=true writable=%v\n", r.TuxedoIODev, r.TuxedoIOWritable))
	} else if r.ClevoDetected {
		sb.WriteString("  - tuxedo_io (/dev/tuxedo_io): not present\n")
	}
	if r.ClevoACPIPresent || r.ClevoDetected {
		sb.WriteString(fmt.Sprintf("  - clevo_acpi (sysfs): present=%v\n", r.ClevoACPIPresent))
	}
	if r.DevPortExists || r.ClevoDetected {
		sb.WriteString(fmt.Sprintf("  - Clevo EC I/O (/dev/port 0x66/0x62): exists=%v writable=%v\n", r.DevPortExists, r.DevPortWritable))
	}
	if r.ThinkPadPresent {
		sb.WriteString(fmt.Sprintf("  - /proc/acpi/ibm/fan: present (commands=%v, writable=%v)\n", r.ThinkPadCmds, r.ThinkPadWrite))
	}
	if len(r.ACPIFans) > 0 {
		for _, af := range r.ACPIFans {
			sb.WriteString(fmt.Sprintf("  - ACPI cooling_device: %s\n", af))
		}
	}
	if r.PlatformProfile != "" {
		sb.WriteString(fmt.Sprintf("  - ACPI platform_profile: %s (choices=%v, writable=%v)\n",
			r.PlatformProfile, r.PlatformChoices, r.PlatformWrite))
	} else {
		sb.WriteString("  - ACPI platform_profile: not available\n")
	}
	sb.WriteString(fmt.Sprintf("  - EC debugfs (/sys/kernel/debug/ec/ec0/io): exists=%v writable=%v\n", r.ECSysExists, r.ECSysWritable))
	sb.WriteString(fmt.Sprintf("  - acpi_ec (/dev/ec): exists=%v writable=%v\n", r.ECDevExists, r.ECDevWritable))

	if len(r.NBFCMatchDirs) > 0 {
		sb.WriteString("\nMatching NBFC Model Configs:\n")
		for i, m := range r.NBFCMatchDirs {
			if i >= 5 {
				break
			}
			sb.WriteString(fmt.Sprintf("  - %s (%s)\n", m.NotebookModel, m.Path))
		}
	}

	if len(r.Recommendations) > 0 {
		sb.WriteString("\nRecommendations:\n")
		for _, rec := range r.Recommendations {
			sb.WriteString("  " + rec + "\n")
		}
	}
	return sb.String()
}
