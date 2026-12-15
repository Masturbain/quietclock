package hardware

import (
	"github.com/Masturbain/quietclock/internal/config"
	"sync"
	"time"
)

const (
	CoreP        CoreType = "P"
	CoreE        CoreType = "E"
	CoreStandard CoreType = "S"
)

// LinuxBackend implements Backend against Linux /sys and /proc filesystems.
type LinuxBackend struct {
	sysRoot  string
	procRoot string
	fanCfg   config.FanConfig

	mu             sync.Mutex
	cpuModel       string
	isHybrid       bool
	coreTypes      map[int]CoreType
	coreMinKHz     map[int]int64
	coreMaxKHz     map[int]int64
	coreAvailEPP   map[int]map[string]bool
	coreIDs        []int
	lastSetFreq    map[int]int64
	lastSetEPP     map[int]string
	turboPath      string
	turboInverted  bool // true for intel_pstate/no_turbo (1 = off), false for cpufreq/boost (1 = on)
	lastTurbo      *bool
	tempPath       string
	tempSource     string
	raplDir        string
	raplEnergyPath string
	raplMaxRangeUJ uint64
	raplPL1        *raplConstraint
	raplPL2        *raplConstraint
	raplWritable   bool
	lastEnergyUJ   uint64
	lastEnergyTime time.Time
	hasLastEnergy  bool
	lastCPUStats   map[string]cpuStatSample
	lastPL1UW      int64
	lastPL2UW      int64

	fanMgr *fanManager
}

// NewLinuxBackend discovers hardware interfaces on the running Linux host.
func NewLinuxBackend(fanCfg config.FanConfig) (*LinuxBackend, error) {
	return NewLinuxBackendWithRoots("/sys", "/proc", fanCfg)
}

// NewLinuxBackendWithRoots creates a LinuxBackend rooted at custom /sys and /proc paths (for testing).
func NewLinuxBackendWithRoots(sysRoot, procRoot string, fanCfg config.FanConfig) (*LinuxBackend, error) {
	b := &LinuxBackend{
		sysRoot:      sysRoot,
		procRoot:     procRoot,
		fanCfg:       fanCfg,
		coreTypes:    make(map[int]CoreType),
		coreMinKHz:   make(map[int]int64),
		coreMaxKHz:   make(map[int]int64),
		coreAvailEPP: make(map[int]map[string]bool),
		lastSetFreq:  make(map[int]int64),
		lastSetEPP:   make(map[int]string),
		lastCPUStats: make(map[string]cpuStatSample),
	}
	if err := b.discover(); err != nil {
		return nil, err
	}
	return b, nil
}
