package hardware

import (
	"fmt"
	"golang.org/x/sys/unix"
	"math"
	"os"
	"strings"
	"time"
	"unsafe"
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

// ---------- tuxedo_io backend (/dev/tuxedo_io or /dev/clevo_io) ----------

type ioctlFunc func(req uint, arg *int32) error

type tuxedoOpener func(path string) (ioctlFunc, func() error, error)

type tuxedoIODriver struct {
	devPath     string
	isClevo     bool
	writable    bool
	manual      bool
	lastPct     float64
	lastProfile string
	lastWriteAt time.Time
	ioctl       ioctlFunc
	closeFn     func() error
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
