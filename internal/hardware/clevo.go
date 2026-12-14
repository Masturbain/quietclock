package hardware

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	clevoWMIMethodGUID = "abbc0f6d-8ea1-11d1-00a0-c90629100000"
	clevoWMIEventGUID  = "abbc0f6b-8ea1-11d1-00a0-c90629100000"

	// Clevo EC ports & registers (verified across clevo-indicator / tuxedo-fan-control)
	ecPortSC   uint16 = 0x66
	ecPortData uint16 = 0x62
	ecBitOBF   uint8  = 0
	ecBitIBF   uint8  = 1

	ecCmdReadReg byte = 0x80
	ecCmdFanDuty byte = 0x99
	ecFanIdxCPU  byte = 0x01
	ecFanIdxGPU  byte = 0x02
	ecFanIdxAuto byte = 0xFF
	ecRegCPUTemp byte = 0x07
	ecRegGPUTemp byte = 0xCD
	ecRegFanDuty byte = 0xCE
	ecRegFan1Hi  byte = 0xD0
	ecRegFan1Lo  byte = 0xD1
	ecRegFan2Hi  byte = 0xD2
	ecRegFan2Lo  byte = 0xD3

	uniwillNativeMax = 198
)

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
