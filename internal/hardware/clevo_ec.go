package hardware

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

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
