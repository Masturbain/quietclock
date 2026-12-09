package hardware

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	clevoWMIMethodGUID = "abbc0f6d-8ea1-11d1-00a0-c90629100000"
	clevoWMIEventGUID  = "abbc0f6b-8ea1-11d1-00a0-c90629100000"

	// Clevo EC ports & registers (verified across clevo-indicator / tuxedo-fan-control)
	ecPortSC   uint16 = 0x66
	ecPortData uint16 = 0x62
	ecBitOBF   uint8  = 0
	ecBitIBF   uint8  = 1

	ecCmdReadReg  byte = 0x80
	ecCmdFanDuty  byte = 0x99
	ecFanIdxCPU   byte = 0x01
	ecFanIdxGPU   byte = 0x02
	ecFanIdxAuto  byte = 0xFF
	ecRegCPUTemp  byte = 0x07
	ecRegGPUTemp  byte = 0xCD
	ecRegFanDuty  byte = 0xCE
	ecRegFan1Hi   byte = 0xD0
	ecRegFan1Lo   byte = 0xD1
	ecRegFan2Hi   byte = 0xD2
	ecRegFan2Lo   byte = 0xD3

	uniwillNativeMax = 198
)

// tuxedo_io ioctl definitions (sizes match kernel _IOR/_IOW with int32_t* pointer size).
var (
	ptrSize = unsafe.Sizeof(uintptr(0))

	ioctlRHWCheckCL     = iocEncode(2, 0xEC, 0x05, ptrSize)
	ioctlRHWCheckUW     = iocEncode(2, 0xEC, 0x06, ptrSize)
	ioctlRCLFanInfo1    = iocEncode(2, 0xED, 0x10, ptrSize)
	ioctlRCLFanInfo2    = iocEncode(2, 0xED, 0x11, ptrSize)
	ioctlRCLFanInfo3    = iocEncode(2, 0xED, 0x12, ptrSize)
	ioctlWCLFanSpeed    = iocEncode(1, 0xEE, 0x10, ptrSize)
	ioctlWCLFanAuto     = iocEncode(1, 0xEE, 0x11, ptrSize)
	ioctlWCLPerfProfile = iocEncode(1, 0xEE, 0x15, ptrSize)

	ioctlRUWFanSpeed  = iocEncode(2, 0xEF, 0x10, ptrSize)
	ioctlRUWFanSpeed2 = iocEncode(2, 0xEF, 0x11, ptrSize)
	ioctlRUWFanTemp   = iocEncode(2, 0xEF, 0x12, ptrSize)
	ioctlRUWFanTemp2  = iocEncode(2, 0xEF, 0x13, ptrSize)
	ioctlWUWFanSpeed  = iocEncode(1, 0xF0, 0x10, ptrSize)
	ioctlWUWFanSpeed2 = iocEncode(1, 0xF0, 0x11, ptrSize)
	ioctlWUWMode      = iocEncode(1, 0xF0, 0x12, ptrSize)
	ioctlWUWFanAuto   = iocEncode(0, 0xF0, 0x14, 0)
)

func iocEncode(dir, typ, nr, size uintptr) uint {
	return uint((dir << 30) | (size << 16) | (typ << 8) | nr)
}

func shapeClevoDutyPct(pct float64) float64 {
	pct = clampF(pct, 0, 100)
	if pct <= 5.0 {
		return 0
	}
	if pct < 25.0 {
		return 25.0
	}
	return pct
}

// detectClevoHardware checks sysfs WMI GUIDs, ACPI CLV0001 devices, and DMI strings.
func detectClevoHardware(sysRoot string) (confirmedWMI bool, dmiMatch bool, detail string) {
	// 1. Authoritative WMI GUID check
	wmiDir := filepath.Join(sysRoot, "bus", "wmi", "devices")
	if entries, err := os.ReadDir(wmiDir); err == nil {
		for _, e := range entries {
			lower := strings.ToLower(e.Name())
			if strings.HasPrefix(lower, clevoWMIMethodGUID) || strings.HasPrefix(lower, clevoWMIEventGUID) {
				confirmedWMI = true
				detail = "WMI " + e.Name()
				break
			}
		}
	}

	// 2. ACPI CLV0001 check
	if !confirmedWMI {
		acpiDir := filepath.Join(sysRoot, "bus", "acpi", "devices")
		if entries, err := os.ReadDir(acpiDir); err == nil {
			for _, e := range entries {
				if strings.HasPrefix(strings.ToUpper(e.Name()), "CLV0001") {
					confirmedWMI = true
					detail = "ACPI " + e.Name()
					break
				}
			}
		}
	}

	// 3. DMI chassis / OEM rebrand check (MEDION Erazer/Deputy, TUXEDO, XMG, Schenker, System76, Clevo)
	dmiDir := filepath.Join(sysRoot, "class", "dmi", "id")
	vendor := strings.ToLower(strings.TrimSpace(readStringFile(filepath.Join(dmiDir, "sys_vendor"))))
	product := strings.ToLower(strings.TrimSpace(readStringFile(filepath.Join(dmiDir, "product_name"))))
	bios := strings.ToLower(strings.TrimSpace(readStringFile(filepath.Join(dmiDir, "bios_version"))))
	combined := vendor + " " + product + " " + bios

	for _, tok := range []string{"clevo", "tuxedo", "xmg", "schenker", "system76"} {
		if strings.Contains(combined, tok) {
			dmiMatch = true
			if detail == "" {
				detail = "DMI (" + tok + ")"
			}
			return confirmedWMI, dmiMatch, detail
		}
	}
	if strings.Contains(combined, "medion") {
		for _, tok := range []string{"deputy", "crawler", "beast", "defender", "major", "erazer", "1.07."} {
			if strings.Contains(combined, tok) {
				dmiMatch = true
				if detail == "" {
					detail = "DMI MEDION Clevo chassis (" + tok + ")"
				}
				return confirmedWMI, dmiMatch, detail
			}
		}
	}

	return confirmedWMI, dmiMatch, detail
}

// ---------- tuxedo_io backend (/dev/tuxedo_io or /dev/clevo_io) ----------

type ioctlFunc func(req uint, arg *int32) error
type tuxedoOpener func(path string) (ioctlFunc, func() error, error)

type tuxedoIODriver struct {
	devPath      string
	isClevo      bool
	writable     bool
	manual       bool
	lastPct      float64
	lastProfile  string
	lastWriteAt  time.Time
	ioctl        ioctlFunc
	closeFn      func() error
}

func defaultTuxedoOpener(path string) (ioctlFunc, func() error, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, nil, err
	}
	fd := f.Fd()
	caller := func(req uint, arg *int32) error {
		var argPtr uintptr
		if arg != nil {
			argPtr = uintptr(unsafe.Pointer(arg))
		}
		_, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, uintptr(req), argPtr)
		if errno != 0 {
			return errno
		}
		return nil
	}
	return caller, f.Close, nil
}

func discoverTuxedoIOWithOpener(devPaths []string, confirmedClevo bool, opener tuxedoOpener) (*tuxedoIODriver, string) {
	for _, path := range devPaths {
		if _, err := os.Stat(path); err != nil {
			continue
		}
		caller, closeFn, err := opener(path)
		if err != nil {
			return nil, fmt.Sprintf("%s present but cannot open (%v); check permissions/root", path, err)
		}

		isClevo := false
		identified := false

		var uwFlag int32
		if err := caller(ioctlRHWCheckUW, &uwFlag); err == nil && uwFlag == 1 {
			isClevo = false
			identified = true
		}
		if !identified {
			var clFlag int32
			if err := caller(ioctlRHWCheckCL, &clFlag); err == nil && clFlag == 1 {
				isClevo = true
				identified = true
			}
		}
		if !identified && confirmedClevo {
			isClevo = true
			identified = true
		}
		if !identified {
			// Probe R_CL_FANINFO1 as last check
			var info int32
			if err := caller(ioctlRCLFanInfo1, &info); err == nil && info > 0 {
				isClevo = true
				identified = true
			}
		}
		if !identified {
			_ = closeFn()
			return nil, fmt.Sprintf("%s openable but neither Clevo nor Uniwill ioctl interface responded", path)
		}

		return &tuxedoIODriver{
			devPath:  path,
			isClevo:  isClevo,
			writable: true,
			lastPct:  -1,
			ioctl:    caller,
			closeFn:  closeFn,
		}, ""
	}
	return nil, ""
}

func (d *tuxedoIODriver) readFans() ([]FanReading, float64) {
	if d == nil {
		return nil, 0
	}
	var fans []FanReading
	var gpuTempC float64

	if d.isClevo {
		for idx, pair := range []struct {
			name string
			req  uint
		}{
			{name: "CPU Fan", req: ioctlRCLFanInfo1},
			{name: "GPU Fan", req: ioctlRCLFanInfo2},
		} {
			var info int32
			if err := d.ioctl(pair.req, &info); err != nil {
				continue
			}
			rawDuty := int(info & 0xFF)
			pct := clampF(float64(rawDuty)/255.0*100.0, 0, 100)
			temp2 := int8((info >> 16) & 0xFF)
			if idx == 1 && temp2 >= 10 && temp2 <= 115 {
				gpuTempC = float64(temp2)
			}
			if idx == 1 && info == 0 {
				continue
			}
			fans = append(fans, FanReading{
				Name:         pair.name,
				Source:       "tuxedo_io",
				RPM:          -1,
				SpeedPct:     pct,
				Controllable: d.writable,
				ManualMode:   d.manual,
			})
		}
		return fans, gpuTempC
	}

	// Uniwill interface
	for idx, pair := range []struct {
		name string
		req  uint
	}{
		{name: "CPU Fan", req: ioctlRUWFanSpeed},
		{name: "GPU Fan", req: ioctlRUWFanSpeed2},
	} {
		var raw int32
		if err := d.ioctl(pair.req, &raw); err != nil {
			continue
		}
		pct := clampF(float64(raw&0xFF)/float64(uniwillNativeMax)*100.0, 0, 100)
		fans = append(fans, FanReading{
			Name:         pair.name,
			Source:       "tuxedo_io",
			RPM:          -1,
			SpeedPct:     pct,
			Controllable: d.writable,
			ManualMode:   d.manual,
		})
		if idx == 1 {
			var t2 int32
			if err := d.ioctl(ioctlRUWFanTemp2, &t2); err == nil {
				g := int(t2 & 0xFF)
				if g >= 10 && g <= 115 {
					gpuTempC = float64(g)
				}
			}
		}
	}
	return fans, gpuTempC
}

func (d *tuxedoIODriver) setSpeed(pct float64, now time.Time) error {
	if d == nil || !d.writable {
		return nil
	}
	pct = clampF(pct, 0, 100)
	if d.isClevo {
		shaped := shapeClevoDutyPct(pct)
		if d.manual && math.Abs(d.lastPct-shaped) < 0.5 && now.Sub(d.lastWriteAt) < 1500*time.Millisecond {
			return nil
		}
		raw := int32(math.Round(shaped / 100.0 * 255.0))
		if raw < 0 {
			raw = 0
		}
		if raw > 255 {
			raw = 255
		}
		arg := (raw & 0xFF) | ((raw & 0xFF) << 8) | ((raw & 0xFF) << 16)
		if err := d.ioctl(ioctlWCLFanSpeed, &arg); err != nil {
			return err
		}
		d.manual = true
		d.lastPct = shaped
		d.lastWriteAt = now
		return nil
	}

	// Uniwill
	if d.manual && math.Abs(d.lastPct-pct) < 0.5 && now.Sub(d.lastWriteAt) < 1500*time.Millisecond {
		return nil
	}
	if !d.manual {
		mode := int32(0x40)
		if err := d.ioctl(ioctlWUWMode, &mode); err != nil {
			return err
		}
	}
	raw := int32(math.Round(pct / 100.0 * float64(uniwillNativeMax)))
	if raw < 0 {
		raw = 0
	}
	if raw > uniwillNativeMax {
		raw = uniwillNativeMax
	}
	if err := d.ioctl(ioctlWUWFanSpeed, &raw); err != nil {
		return err
	}
	_ = d.ioctl(ioctlWUWFanSpeed2, &raw)
	d.manual = true
	d.lastPct = pct
	d.lastWriteAt = now
	return nil
}

func (d *tuxedoIODriver) setAuto() error {
	if d == nil || !d.writable {
		return nil
	}
	var err error
	if d.isClevo {
		arg := int32(0x0F)
		err = d.ioctl(ioctlWCLFanAuto, &arg)
	} else {
		err = d.ioctl(ioctlWUWFanAuto, nil)
	}
	d.manual = false
	d.lastPct = -1
	return err
}

func (d *tuxedoIODriver) setPerfProfile(preferred string) (string, error) {
	if d == nil || !d.writable || !d.isClevo || preferred == "" {
		return "", nil
	}
	var code int32
	var label string
	switch strings.ToLower(strings.TrimSpace(preferred)) {
	case "low-power", "battery":
		code = 0x01 // power_saving
		label = "power_saving"
	case "quiet":
		code = 0x00 // quiet
		label = "quiet"
	case "performance":
		code = 0x02 // performance
		label = "performance"
	default:
		code = 0x03 // entertainment / balanced
		label = "entertainment"
	}
	if d.lastProfile == label {
		return label, nil
	}
	if err := d.ioctl(ioctlWCLPerfProfile, &code); err != nil {
		return "", err
	}
	d.lastProfile = label
	return label, nil
}

func (d *tuxedoIODriver) close() {
	if d != nil && d.closeFn != nil {
		_ = d.closeFn()
		d.closeFn = nil
	}
}

// ---------- clevo_acpi sysfs backend ----------

type clevoACPIDriver struct {
	baseDir      string
	fanPaths     []string
	releasePath  string
	watchdogPath string
	writable     bool
	manual       bool
	lastPct      int
	lastWriteAt  time.Time
}

func discoverClevoACPI(sysRoot string) *clevoACPIDriver {
	base := filepath.Join(sysRoot, "class", "leds", "clevo-acpi::kbd_backlight", "device")
	if _, err := os.Stat(base); err != nil {
		return nil
	}
	var fans []string
	for _, n := range []int{1, 2, 3} {
		p := filepath.Join(base, fmt.Sprintf("fan%d_manual_duty", n))
		if _, err := os.Stat(p); err == nil {
			fans = append(fans, p)
		}
	}
	if len(fans) == 0 {
		return nil
	}
	rel := filepath.Join(base, "fan_release")
	wd := filepath.Join(base, "fan_watchdog_timeout_ms")
	return &clevoACPIDriver{
		baseDir:      base,
		fanPaths:     fans,
		releasePath:  rel,
		watchdogPath: wd,
		writable:     isWritable(fans[0]),
		lastPct:      -1,
	}
}

func (d *clevoACPIDriver) readFans() []FanReading {
	if d == nil {
		return nil
	}
	out := make([]FanReading, 0, len(d.fanPaths))
	for i, p := range d.fanPaths {
		name := fmt.Sprintf("Fan %d", i+1)
		if i == 0 {
			name = "CPU Fan"
		} else if i == 1 {
			name = "GPU Fan"
		}
		pct := -1.0
		if v, err := readInt64File(p); err == nil && v >= 0 && v <= 100 {
			pct = float64(v)
		} else if d.manual && d.lastPct >= 0 {
			pct = float64(d.lastPct)
		}
		out = append(out, FanReading{
			Name:         name,
			Source:       "clevo_acpi",
			RPM:          -1,
			SpeedPct:     pct,
			Controllable: d.writable,
			ManualMode:   d.manual,
		})
	}
	return out
}

func (d *clevoACPIDriver) setSpeed(pct float64, now time.Time) error {
	if d == nil || !d.writable {
		return nil
	}
	shaped := int(math.Round(shapeClevoDutyPct(pct)))
	if d.manual && d.lastPct == shaped && now.Sub(d.lastWriteAt) < 2*time.Second {
		return nil
	}
	if !d.manual {
		if _, err := os.Stat(d.watchdogPath); err == nil {
			_ = os.WriteFile(d.watchdogPath, []byte("15000"), 0o644)
		}
	}
	val := strconv.Itoa(shaped)
	var firstErr error
	for _, p := range d.fanPaths {
		if err := os.WriteFile(p, []byte(val), 0o644); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		d.manual = true
		d.lastPct = shaped
		d.lastWriteAt = now
	}
	return firstErr
}

func (d *clevoACPIDriver) setAuto() error {
	if d == nil || !d.writable {
		return nil
	}
	var err error
	if _, statErr := os.Stat(d.releasePath); statErr == nil {
		err = os.WriteFile(d.releasePath, []byte("1"), 0o644)
	}
	d.manual = false
	d.lastPct = -1
	return err
}

// ---------- Zero-DKMS Clevo EC backend (/dev/port 0x66/0x62 + optional ec0/io read) ----------

type portIO interface {
	inb(port uint16) (byte, error)
	outb(port uint16, val byte) error
	close() error
}

type devPortIO struct {
	f *os.File
}

func openDevPort(path string) (portIO, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	return &devPortIO{f: f}, nil
}

func (p *devPortIO) inb(port uint16) (byte, error) {
	var buf [1]byte
	_, err := p.f.ReadAt(buf[:], int64(port))
	return buf[0], err
}

func (p *devPortIO) outb(port uint16, val byte) error {
	buf := [1]byte{val}
	_, err := p.f.WriteAt(buf[:], int64(port))
	return err
}

func (p *devPortIO) close() error {
	if p.f != nil {
		return p.f.Close()
	}
	return nil
}

type clevoECDriver struct {
	ports         portIO
	ecSysPath     string
	writable      bool
	manual        bool
	lastRaw       int
	lastWriteAt   time.Time
	lastReadAt    time.Time
	cachedFans    []FanReading
	cachedGPUTemp float64
}

func discoverClevoECWithPorts(sysRoot string, coretempC float64, confirmedWMI, forced bool, portOpener func() (portIO, error)) (*clevoECDriver, string) {
	if !confirmedWMI && !forced {
		return nil, ""
	}
	ecSysPath := filepath.Join(sysRoot, "kernel", "debug", "ec", "ec0", "io")
	if _, err := os.Stat(ecSysPath); err != nil {
		ecSysPath = ""
	}

	ports, err := portOpener()
	if err != nil {
		var msg string
		if errors.Is(err, os.ErrPermission) || strings.Contains(strings.ToLower(err.Error()), "operation not permitted") || strings.Contains(strings.ToLower(err.Error()), "permission denied") {
			if os.Geteuid() != 0 {
				msg = "Clevo chassis detected; run as root (systemd) or 'sudo quietclock probe' for direct EC fan control"
			} else {
				msg = "Clevo EC port I/O (/dev/port) blocked by kernel lockdown/Secure Boot; install 'tuxedo-drivers-dkms' from AUR"
			}
		} else {
			msg = fmt.Sprintf("Clevo EC port I/O unavailable (%v); install 'tuxedo-drivers-dkms' from AUR", err)
		}
		return nil, msg
	}

	drv := &clevoECDriver{
		ports:     ports,
		ecSysPath: ecSysPath,
		writable:  true,
		lastRaw:   -1,
	}

	// Non-destructive sanity probe: verify EC reg 0x07 returns plausible CPU temperature matching coretemp.
	cpuByte, err := drv.ecReadReg(ecRegCPUTemp)
	if err != nil {
		_ = ports.close()
		return nil, fmt.Sprintf("Clevo EC sanity probe failed (%v); install 'tuxedo-drivers-dkms' from AUR", err)
	}
	ecTemp := int(cpuByte)
	if ecTemp < 15 || ecTemp > 110 || (coretempC > 0 && math.Abs(float64(ecTemp)-coretempC) > 30) {
		_ = ports.close()
		return nil, fmt.Sprintf("Clevo EC reg 0x07 (%d°C) mismatched coretemp (%.1f°C); disabling raw EC writes for safety (install 'tuxedo-drivers-dkms')", ecTemp, coretempC)
	}

	return drv, ""
}

func (d *clevoECDriver) ecWait(bit uint8, want byte) error {
	for i := 0; i < 100; i++ {
		data, err := d.ports.inb(ecPortSC)
		if err != nil {
			return err
		}
		if ((data >> bit) & 0x1) == want {
			return nil
		}
		time.Sleep(500 * time.Microsecond)
	}
	return fmt.Errorf("EC timeout waiting for port 0x%x bit %d == %d", ecPortSC, bit, want)
}

func (d *clevoECDriver) ecReadReg(reg byte) (byte, error) {
	if err := d.ecWait(ecBitIBF, 0); err != nil {
		return 0, err
	}
	if err := d.ports.outb(ecPortSC, ecCmdReadReg); err != nil {
		return 0, err
	}
	if err := d.ecWait(ecBitIBF, 0); err != nil {
		return 0, err
	}
	if err := d.ports.outb(ecPortData, reg); err != nil {
		return 0, err
	}
	if err := d.ecWait(ecBitOBF, 1); err != nil {
		return 0, err
	}
	return d.ports.inb(ecPortData)
}

func (d *clevoECDriver) ecDoCmd(cmd, arg1, arg2 byte) error {
	if err := d.ecWait(ecBitIBF, 0); err != nil {
		return err
	}
	if err := d.ports.outb(ecPortSC, cmd); err != nil {
		return err
	}
	if err := d.ecWait(ecBitIBF, 0); err != nil {
		return err
	}
	if err := d.ports.outb(ecPortData, arg1); err != nil {
		return err
	}
	if err := d.ecWait(ecBitIBF, 0); err != nil {
		return err
	}
	if err := d.ports.outb(ecPortData, arg2); err != nil {
		return err
	}
	return d.ecWait(ecBitIBF, 0)
}

func calcClevoRPM(hi, lo byte) int {
	raw := (int(hi) << 8) | int(lo)
	if raw <= 0 {
		return 0
	}
	rpm := 2156220 / raw
	if rpm > 12000 {
		return 0
	}
	return rpm
}

func (d *clevoECDriver) readFans(now time.Time) ([]FanReading, float64) {
	if d == nil {
		return nil, 0
	}
	if !d.lastReadAt.IsZero() && now.Sub(d.lastReadAt) < time.Second && len(d.cachedFans) > 0 {
		out := make([]FanReading, len(d.cachedFans))
		copy(out, d.cachedFans)
		return out, d.cachedGPUTemp
	}

	var gpuByte, dutyByte, f1Hi, f1Lo, f2Hi, f2Lo byte
	var readOK bool

	// Prefer zero-port snapshot read via ec_sys if readable
	if d.ecSysPath != "" {
		if f, err := os.OpenFile(d.ecSysPath, os.O_RDONLY, 0); err == nil {
			var buf [256]byte
			n, rerr := f.ReadAt(buf[:], 0)
			_ = f.Close()
			if rerr == nil && n >= 256 {
				gpuByte = buf[ecRegGPUTemp]
				dutyByte = buf[ecRegFanDuty]
				f1Hi = buf[ecRegFan1Hi]
				f1Lo = buf[ecRegFan1Lo]
				f2Hi = buf[ecRegFan2Hi]
				f2Lo = buf[ecRegFan2Lo]
				readOK = true
			}
		}
	}

	if !readOK && d.ports != nil {
		var err error
		if gpuByte, err = d.ecReadReg(ecRegGPUTemp); err != nil {
			return d.cachedFans, d.cachedGPUTemp
		}
		if dutyByte, err = d.ecReadReg(ecRegFanDuty); err != nil {
			return d.cachedFans, d.cachedGPUTemp
		}
		if f1Hi, err = d.ecReadReg(ecRegFan1Hi); err != nil {
			return d.cachedFans, d.cachedGPUTemp
		}
		if f1Lo, err = d.ecReadReg(ecRegFan1Lo); err != nil {
			return d.cachedFans, d.cachedGPUTemp
		}
		f2Hi, _ = d.ecReadReg(ecRegFan2Hi)
		f2Lo, _ = d.ecReadReg(ecRegFan2Lo)
		readOK = true
	}

	if !readOK {
		return nil, 0
	}

	dutyPct := clampF(float64(dutyByte)/255.0*100.0, 0, 100)
	fan1RPM := calcClevoRPM(f1Hi, f1Lo)
	fan2RPM := calcClevoRPM(f2Hi, f2Lo)

	var gpuTempC float64
	if int(gpuByte) >= 10 && int(gpuByte) <= 115 {
		gpuTempC = float64(gpuByte)
	}

	fans := []FanReading{
		{
			Name:         "CPU Fan",
			Source:       "clevo_ec",
			RPM:          fan1RPM,
			SpeedPct:     dutyPct,
			Controllable: d.writable,
			ManualMode:   d.manual,
		},
	}
	if fan2RPM > 0 || gpuTempC >= 15 {
		fans = append(fans, FanReading{
			Name:         "GPU Fan",
			Source:       "clevo_ec",
			RPM:          fan2RPM,
			SpeedPct:     dutyPct,
			Controllable: d.writable,
			ManualMode:   d.manual,
		})
	}

	d.cachedFans = fans
	d.cachedGPUTemp = gpuTempC
	d.lastReadAt = now

	out := make([]FanReading, len(fans))
	copy(out, fans)
	return out, gpuTempC
}

func (d *clevoECDriver) setSpeed(pct float64, now time.Time) error {
	if d == nil || !d.writable || d.ports == nil {
		return nil
	}
	shaped := shapeClevoDutyPct(pct)
	raw := int(math.Round(shaped / 100.0 * 255.0))
	if raw < 0 {
		raw = 0
	}
	if raw > 255 {
		raw = 255
	}
	if d.manual && d.lastRaw == raw && now.Sub(d.lastWriteAt) < fanRefreshInterval {
		return nil
	}

	if err := d.ecDoCmd(ecCmdFanDuty, ecFanIdxCPU, byte(raw)); err != nil {
		return err
	}
	_ = d.ecDoCmd(ecCmdFanDuty, ecFanIdxGPU, byte(raw))

	d.manual = true
	d.lastRaw = raw
	d.lastWriteAt = now
	// Invalidate read cache so UI shows updated state promptly on next second
	d.lastReadAt = time.Time{}
	return nil
}

func (d *clevoECDriver) setAuto() error {
	if d == nil || !d.writable || d.ports == nil {
		return nil
	}
	err1 := d.ecDoCmd(ecCmdFanDuty, ecFanIdxAuto, ecFanIdxCPU)
	err2 := d.ecDoCmd(ecCmdFanDuty, ecFanIdxAuto, ecFanIdxGPU)
	d.manual = false
	d.lastRaw = -1
	d.lastReadAt = time.Time{}
	if err1 != nil {
		return err1
	}
	return err2
}

func (d *clevoECDriver) close() {
	if d != nil && d.ports != nil {
		_ = d.ports.close()
		d.ports = nil
	}
}
