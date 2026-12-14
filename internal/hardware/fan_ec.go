package hardware

import (
	"encoding/binary"
	"fmt"
	"github.com/Masturbain/quietclock/internal/config"
	"math"
	"os"
	"time"
)

type ecFanRuntime struct {
	cfg      config.ECConfig
	ioPath   string
	readable bool
	writable bool
	initDone bool
	manual   bool
	lastVals []int
	lastAt   time.Time
}

func (b *LinuxBackend) discoverECFans(m *fanManager) {
	if !b.fanCfg.Enabled {
		return
	}
	wantEC := b.fanCfg.Backend == "ec" ||
		(b.fanCfg.Backend == "auto" && (b.fanCfg.EC.Enabled || b.fanCfg.NBFCConfig != ""))
	if !wantEC {
		return
	}

	ecCfg := b.fanCfg.EC
	if b.fanCfg.NBFCConfig != "" {
		imported, _, err := config.ImportNBFCJSON(b.fanCfg.NBFCConfig)
		if err != nil {
			m.hint = fmt.Sprintf("EC/NBFC config error: %v", err)
			return
		}
		if ecCfg.IOPath != "" && ecCfg.IOPath != config.DefaultECIOPath {
			imported.IOPath = ecCfg.IOPath
		}
		ecCfg = imported
	}

	if len(ecCfg.Fans) == 0 {
		m.hint = "EC backend enabled but no fans configured; run 'quietclock fan import-nbfc <file.json>'"
		return
	}

	ioPath := ecCfg.IOPath
	if ioPath == "" {
		ioPath = config.DefaultECIOPath
	}
	if _, err := os.Stat(ioPath); err != nil {
		if ioPath == config.DefaultECIOPath {
			if _, errAlt := os.Stat("/dev/ec"); errAlt == nil {
				ioPath = "/dev/ec"
			} else {
				m.hint = fmt.Sprintf("EC IO path %s unavailable; load 'sudo modprobe ec_sys write_support=1'", ioPath)
				return
			}
		} else {
			m.hint = fmt.Sprintf("EC IO path %s unavailable: %v", ioPath, err)
			return
		}
	}

	readable := false
	if f, err := os.OpenFile(ioPath, os.O_RDONLY, 0); err == nil {
		readable = true
		_ = f.Close()
	}
	writable := isWritable(ioPath)

	m.ec = &ecFanRuntime{
		cfg:      ecCfg,
		ioPath:   ioPath,
		readable: readable,
		writable: writable,
		lastVals: make([]int, len(ecCfg.Fans)),
	}
	for i := range m.ec.lastVals {
		m.ec.lastVals[i] = -1
	}
}

func (b *LinuxBackend) setECFanSpeedLocked(ec *ecFanRuntime, pct float64, now time.Time) error {
	if ec == nil || !ec.writable {
		return nil
	}
	if !ec.initDone {
		for _, rw := range ec.cfg.InitWrites {
			if rw.Occasion == "" || rw.Occasion == "init" {
				if err := ecApplyRegWrite(ec.ioPath, rw, false); err != nil {
					return err
				}
			}
		}
		ec.initDone = true
	}

	needWrite := !ec.manual || now.Sub(ec.lastAt) >= fanRefreshInterval
	for i, f := range ec.cfg.Fans {
		val := ecPctToVal(f, pct)
		if i < len(ec.lastVals) && ec.lastVals[i] == val && !needWrite {
			continue
		}
		for _, rw := range ec.cfg.InitWrites {
			if rw.Occasion == "write" {
				if err := ecApplyRegWrite(ec.ioPath, rw, false); err != nil {
					return err
				}
			}
		}
		words := f.WriteWords || ec.cfg.ReadWriteWords
		if err := ecWriteVal(ec.ioPath, f.WriteRegister, val, words); err != nil {
			return err
		}
		if i < len(ec.lastVals) {
			ec.lastVals[i] = val
		}
		ec.manual = true
		ec.lastAt = now
	}
	return nil
}

func (b *LinuxBackend) resetECFansLocked(ec *ecFanRuntime) error {
	if ec == nil || !ec.writable {
		return nil
	}
	var firstErr error
	for _, f := range ec.cfg.Fans {
		if f.ResetRequired {
			words := f.WriteWords || ec.cfg.ReadWriteWords
			if err := ecWriteVal(ec.ioPath, f.WriteRegister, f.FanSpeedResetValue, words); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	for _, rw := range ec.cfg.InitWrites {
		if rw.ResetRequired {
			if err := ecApplyRegWrite(ec.ioPath, rw, true); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	ec.initDone = false
	ec.manual = false
	for i := range ec.lastVals {
		ec.lastVals[i] = -1
	}
	return firstErr
}

func ecPctToVal(f config.ECFanEntry, pct float64) int {
	pct = clampF(pct, 0, 100)
	for _, ov := range f.Overrides {
		if (ov.Operation == "" || ov.Operation == "write" || ov.Operation == "read_write") && math.Abs(ov.SpeedPct-pct) < 0.5 {
			return ov.Value
		}
	}
	span := float64(f.MaxSpeedValue - f.MinSpeedValue)
	val := int(math.Round(float64(f.MinSpeedValue) + (pct/100.0)*span))
	lo, hi := f.MinSpeedValue, f.MaxSpeedValue
	if lo > hi {
		lo, hi = hi, lo
	}
	if val < lo {
		val = lo
	}
	if val > hi {
		val = hi
	}
	return val
}

func ecValToPct(f config.ECFanEntry, rawVal int) float64 {
	for _, ov := range f.Overrides {
		if (ov.Operation == "" || ov.Operation == "read" || ov.Operation == "read_write") && ov.Value == rawVal {
			return clampF(ov.SpeedPct, 0, 100)
		}
	}
	minR, maxR := f.MinSpeedValue, f.MaxSpeedValue
	if f.IndependentReadMinMax {
		minR, maxR = f.MinSpeedValueRead, f.MaxSpeedValueRead
	}
	if maxR == minR {
		return -1
	}
	pct := (float64(rawVal-minR) / float64(maxR-minR)) * 100.0
	return clampF(pct, 0, 100)
}

func ecReadVal(ioPath string, reg int, words bool) (int, error) {
	if reg < 0 || reg > 255 || (words && reg > 254) {
		return 0, fmt.Errorf("EC read register %d out of bounds", reg)
	}
	f, err := os.OpenFile(ioPath, os.O_RDONLY, 0)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	if words {
		var buf [2]byte
		if _, err := f.ReadAt(buf[:], int64(reg)); err != nil {
			return 0, err
		}
		return int(binary.LittleEndian.Uint16(buf[:])), nil
	}
	var buf [1]byte
	if _, err := f.ReadAt(buf[:], int64(reg)); err != nil {
		return 0, err
	}
	return int(buf[0]), nil
}

func ecWriteVal(ioPath string, reg int, val int, words bool) error {
	if reg < 0 || reg > 255 || (words && reg > 254) {
		return fmt.Errorf("EC write register %d out of bounds", reg)
	}
	f, err := os.OpenFile(ioPath, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	if words {
		var buf [2]byte
		binary.LittleEndian.PutUint16(buf[:], uint16(val))
		_, err := f.WriteAt(buf[:], int64(reg))
		return err
	}
	buf := [1]byte{byte(val)}
	_, err = f.WriteAt(buf[:], int64(reg))
	return err
}

func ecApplyRegWrite(ioPath string, rw config.ECRegisterWrite, undo bool) error {
	mode := rw.Mode
	val := rw.Value
	if undo {
		mode = rw.ResetMode
		if mode == "" {
			mode = "set"
		}
		val = rw.ResetValue
	}
	if rw.Register < 0 || rw.Register > 255 {
		return fmt.Errorf("EC register %d out of bounds", rw.Register)
	}
	f, err := os.OpenFile(ioPath, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	var outByte byte
	switch mode {
	case "and":
		var cur [1]byte
		if _, err := f.ReadAt(cur[:], int64(rw.Register)); err != nil {
			return err
		}
		outByte = cur[0] & byte(val)
	case "or":
		var cur [1]byte
		if _, err := f.ReadAt(cur[:], int64(rw.Register)); err != nil {
			return err
		}
		outByte = cur[0] | byte(val)
	default:
		outByte = byte(val)
	}
	_, err = f.WriteAt([]byte{outByte}, int64(rw.Register))
	return err
}
