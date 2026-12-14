package hardware

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func (b *LinuxBackend) discoverPlatformProfile(m *fanManager) {
	// 1. Legacy/standard ACPI aggregate interface
	legacyProfile := filepath.Join(b.sysRoot, "firmware", "acpi", "platform_profile")
	legacyChoices := filepath.Join(b.sysRoot, "firmware", "acpi", "platform_profile_choices")
	if _, err := os.Stat(legacyProfile); err == nil {
		m.platformPath = legacyProfile
		m.platformChoicesPath = legacyChoices
		m.platformChoices = strings.Fields(readStringFile(legacyChoices))
		m.platformWritable = isWritable(legacyProfile)
		m.lastPlatformProfile = strings.TrimSpace(readStringFile(legacyProfile))
		return
	}

	// 2. Linux 6.13+ class interface: /sys/class/platform-profile/platform-profile-*/profile
	classMatches, _ := filepath.Glob(filepath.Join(b.sysRoot, "class", "platform-profile", "platform-profile-*"))
	sort.Strings(classMatches)
	for _, dir := range classMatches {
		profPath := filepath.Join(dir, "profile")
		choicesPath := filepath.Join(dir, "choices")
		if _, err := os.Stat(profPath); err == nil {
			m.platformPath = profPath
			m.platformChoicesPath = choicesPath
			m.platformChoices = strings.Fields(readStringFile(choicesPath))
			m.platformWritable = isWritable(profPath)
			m.lastPlatformProfile = strings.TrimSpace(readStringFile(profPath))
			return
		}
	}

	// 3. ASUS WMI throttle_thermal_policy fallback (0=normal, 1=overboost, 2=silent)
	asusPath := filepath.Join(b.sysRoot, "devices", "platform", "asus-nb-wmi", "throttle_thermal_policy")
	if _, err := os.Stat(asusPath); err == nil {
		m.asusPolicyPath = asusPath
		m.asusPolicyWritable = isWritable(asusPath)
		m.lastAsusPolicy = strings.TrimSpace(readStringFile(asusPath))
		m.platformChoices = []string{"quiet", "balanced", "performance"}
	}
}

// SetPlatformProfile sets /sys/firmware/acpi/platform_profile (or ASUS/Clevo WMI policy)
// to the closest matching choice for preferred ("low-power", "quiet", "balanced", "performance").
func (b *LinuxBackend) SetPlatformProfile(preferred string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	m := b.fanMgr
	if m == nil || preferred == "" {
		return "", nil
	}

	if m.platformPath != "" && m.platformWritable {
		chosen := matchPlatformChoice(preferred, m.platformChoices)
		if chosen == "" {
			return m.lastPlatformProfile, nil
		}
		if m.lastPlatformProfile == chosen {
			return chosen, nil
		}
		if err := os.WriteFile(m.platformPath, []byte(chosen), 0o644); err != nil {
			return m.lastPlatformProfile, err
		}
		m.lastPlatformProfile = chosen
		return chosen, nil
	}

	if m.asusPolicyPath != "" && m.asusPolicyWritable {
		val := "0"
		label := "balanced"
		switch strings.ToLower(preferred) {
		case "low-power", "quiet", "cool":
			val = "2"
			label = "quiet"
		case "performance", "balanced-performance":
			val = "1"
			label = "performance"
		default:
			val = "0"
			label = "balanced"
		}
		if m.lastAsusPolicy == val {
			return label, nil
		}
		if err := os.WriteFile(m.asusPolicyPath, []byte(val), 0o644); err != nil {
			return "", err
		}
		m.lastAsusPolicy = val
		return label, nil
	}

	if m.tuxedoIO != nil && m.tuxedoIO.writable && m.tuxedoIO.isClevo {
		return m.tuxedoIO.setPerfProfile(preferred)
	}

	return "", nil
}

func matchPlatformChoice(preferred string, choices []string) string {
	if len(choices) == 0 {
		return ""
	}
	avail := make(map[string]bool, len(choices))
	for _, c := range choices {
		avail[strings.ToLower(c)] = true
	}

	var candidates []string
	pref := strings.ToLower(strings.TrimSpace(preferred))
	candidates = append(candidates, pref)
	switch pref {
	case "low-power":
		candidates = append(candidates, "quiet", "cool", "balanced")
	case "quiet":
		candidates = append(candidates, "low-power", "cool", "balanced")
	case "balanced":
		candidates = append(candidates, "balanced-performance", "quiet")
	case "performance":
		candidates = append(candidates, "balanced-performance", "balanced")
	}

	for _, cand := range candidates {
		if avail[cand] {
			for _, orig := range choices {
				if strings.EqualFold(orig, cand) {
					return orig
				}
			}
		}
	}
	return ""
}
