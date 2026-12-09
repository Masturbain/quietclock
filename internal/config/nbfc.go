package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// DefaultNBFCSearchDirs lists standard Arch/Linux locations for NBFC model configs.
var DefaultNBFCSearchDirs = []string{
	"/usr/share/nbfc/configs",
	"/usr/local/share/nbfc/configs",
	"/etc/nbfc/configs",
}

type nbfcModelConfig struct {
	NotebookModel               string                      `json:"NotebookModel"`
	ReadWriteWords              bool                        `json:"ReadWriteWords"`
	FanConfigurations           []nbfcFanConfig             `json:"FanConfigurations"`
	RegisterWriteConfigurations []nbfcRegisterWriteConfig   `json:"RegisterWriteConfigurations"`
}

type nbfcFanConfig struct {
	FanDisplayName              string              `json:"FanDisplayName"`
	ReadRegister                *int                `json:"ReadRegister"`
	WriteRegister               *int                `json:"WriteRegister"`
	ReadAcpiMethod              string              `json:"ReadAcpiMethod"`
	WriteAcpiMethod             string              `json:"WriteAcpiMethod"`
	ReadLuaCode                 json.RawMessage     `json:"ReadLuaCode"`
	WriteLuaCode                json.RawMessage     `json:"WriteLuaCode"`
	ReadWords                   *bool               `json:"ReadWords"`
	WriteWords                  *bool               `json:"WriteWords"`
	MinSpeedValue               int                 `json:"MinSpeedValue"`
	MaxSpeedValue               int                 `json:"MaxSpeedValue"`
	IndependentReadMinMaxValues bool                `json:"IndependentReadMinMaxValues"`
	MinSpeedValueRead           int                 `json:"MinSpeedValueRead"`
	MaxSpeedValueRead           int                 `json:"MaxSpeedValueRead"`
	ResetRequired               bool                `json:"ResetRequired"`
	FanSpeedResetValue          int                 `json:"FanSpeedResetValue"`
	FanSpeedPercentageOverrides []nbfcSpeedOverride `json:"FanSpeedPercentageOverrides"`
}

type nbfcSpeedOverride struct {
	FanSpeedPercentage float64 `json:"FanSpeedPercentage"`
	FanSpeedValue      int     `json:"FanSpeedValue"`
	TargetOperation    string  `json:"TargetOperation"`
}

type nbfcRegisterWriteConfig struct {
	WriteMode      string          `json:"WriteMode"`
	WriteOccasion  string          `json:"WriteOccasion"`
	Register       *int            `json:"Register"`
	Value          int             `json:"Value"`
	AcpiMethod     string          `json:"AcpiMethod"`
	LuaCode        json.RawMessage `json:"LuaCode"`
	ResetRequired  bool            `json:"ResetRequired"`
	ResetValue     int             `json:"ResetValue"`
	ResetWriteMode string          `json:"ResetWriteMode"`
}

// NBFCMatch describes a candidate NBFC model configuration file matched to DMI hardware info.
type NBFCMatch struct {
	Path          string  `json:"path"`
	NotebookModel string  `json:"notebook_model"`
	Score         float64 `json:"score"`
}

// ImportNBFCJSON converts an nbfc-linux JSON model config into QuietClock's ECConfig.
// Configs relying solely on ACPI/Lua methods without numeric EC registers are rejected
// with a clear error message.
func ImportNBFCJSON(path string) (ECConfig, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ECConfig{}, "", fmt.Errorf("reading NBFC config %s: %w", path, err)
	}

	var raw nbfcModelConfig
	if err := json.Unmarshal(data, &raw); err != nil {
		return ECConfig{}, "", fmt.Errorf("parsing NBFC JSON %s: %w", path, err)
	}

	ec := ECConfig{
		Enabled:        true,
		IOPath:         DefaultECIOPath,
		ReadWriteWords: raw.ReadWriteWords,
	}

	if len(raw.FanConfigurations) == 0 {
		return ECConfig{}, "", fmt.Errorf("NBFC config %s defines no FanConfigurations", path)
	}

	for i, fc := range raw.FanConfigurations {
		if fc.WriteRegister == nil {
			if fc.WriteAcpiMethod != "" || hasRawContent(fc.WriteLuaCode) {
				return ECConfig{}, "", fmt.Errorf("NBFC fan %d (%s) uses ACPI/Lua write methods without a numeric WriteRegister, which is unsupported", i, fc.FanDisplayName)
			}
			return ECConfig{}, "", fmt.Errorf("NBFC fan %d (%s) is missing WriteRegister", i, fc.FanDisplayName)
		}

		readReg := *fc.WriteRegister
		if fc.ReadRegister != nil {
			readReg = *fc.ReadRegister
		}

		readWords := raw.ReadWriteWords
		if fc.ReadWords != nil {
			readWords = *fc.ReadWords
		}
		writeWords := raw.ReadWriteWords
		if fc.WriteWords != nil {
			writeWords = *fc.WriteWords
		}

		name := strings.TrimSpace(fc.FanDisplayName)
		if name == "" {
			name = fmt.Sprintf("Fan %d", i+1)
		}

		entry := ECFanEntry{
			Name:                  name,
			ReadRegister:          readReg,
			WriteRegister:         *fc.WriteRegister,
			ReadWords:             readWords,
			WriteWords:            writeWords,
			MinSpeedValue:         fc.MinSpeedValue,
			MaxSpeedValue:         fc.MaxSpeedValue,
			IndependentReadMinMax: fc.IndependentReadMinMaxValues,
			MinSpeedValueRead:     fc.MinSpeedValueRead,
			MaxSpeedValueRead:     fc.MaxSpeedValueRead,
			ResetRequired:         fc.ResetRequired,
			FanSpeedResetValue:    fc.FanSpeedResetValue,
		}

		for _, ov := range fc.FanSpeedPercentageOverrides {
			op := "read_write"
			switch strings.ToLower(strings.TrimSpace(ov.TargetOperation)) {
			case "read":
				op = "read"
			case "write":
				op = "write"
			case "readwrite", "read_write", "":
				op = "read_write"
			}
			entry.Overrides = append(entry.Overrides, ECFanOverride{
				SpeedPct:  ov.FanSpeedPercentage,
				Value:     ov.FanSpeedValue,
				Operation: op,
			})
		}

		ec.Fans = append(ec.Fans, entry)
	}

	for _, rw := range raw.RegisterWriteConfigurations {
		occ := strings.ToLower(strings.TrimSpace(rw.WriteOccasion))
		// Suspend/resume hooks are optional lifecycle events; init & write-time hooks apply directly.
		if occ == "onsuspend" || occ == "onresume" {
			continue
		}
		occasion := "init"
		if occ == "onwritefanspeed" || occ == "write" {
			occasion = "write"
		}

		mode := normalizeNBFCWriteMode(rw.WriteMode)
		if mode == "call" || mode == "lua" {
			return ECConfig{}, "", fmt.Errorf("NBFC RegisterWriteConfiguration uses unsupported WriteMode %q (ACPI/Lua)", rw.WriteMode)
		}
		if rw.Register == nil {
			if rw.AcpiMethod != "" || hasRawContent(rw.LuaCode) {
				return ECConfig{}, "", fmt.Errorf("NBFC RegisterWriteConfiguration uses ACPI/Lua without a numeric Register")
			}
			continue
		}

		resetMode := mode
		if rw.ResetWriteMode != "" {
			resetMode = normalizeNBFCWriteMode(rw.ResetWriteMode)
			if resetMode == "call" || resetMode == "lua" {
				resetMode = "set"
			}
		}

		ec.InitWrites = append(ec.InitWrites, ECRegisterWrite{
			Mode:          mode,
			Occasion:      occasion,
			Register:      *rw.Register,
			Value:         rw.Value,
			ResetRequired: rw.ResetRequired,
			ResetValue:    rw.ResetValue,
			ResetMode:     resetMode,
		})
	}

	model := strings.TrimSpace(raw.NotebookModel)
	if model == "" {
		model = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	return ec, model, nil
}

func normalizeNBFCWriteMode(m string) string {
	switch strings.ToLower(strings.TrimSpace(m)) {
	case "", "set":
		return "set"
	case "and":
		return "and"
	case "or":
		return "or"
	case "call":
		return "call"
	case "lua":
		return "lua"
	default:
		return "set"
	}
}

func hasRawContent(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null" && s != `""` && s != "{}"
}

// FindMatchingNBFCConfigs searches NBFC config directories and returns top matches
// ranked by token similarity with DMI vendor and product names.
func FindMatchingNBFCConfigs(vendor, product string, searchDirs []string) []NBFCMatch {
	if len(searchDirs) == 0 {
		searchDirs = DefaultNBFCSearchDirs
	}

	queryTokens := tokenizeModel(vendor + " " + product)
	productTokens := tokenizeModel(product)
	if len(queryTokens) == 0 {
		return nil
	}

	seenPaths := make(map[string]bool)
	var matches []NBFCMatch

	for _, dir := range searchDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
				continue
			}
			fullPath := filepath.Join(dir, e.Name())
			if seenPaths[fullPath] {
				continue
			}
			seenPaths[fullPath] = true

			baseName := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
			modelName := baseName

			// Quickly extract NotebookModel if readable
			if data, err := os.ReadFile(fullPath); err == nil {
				var header struct {
					NotebookModel string `json:"NotebookModel"`
				}
				if json.Unmarshal(data, &header) == nil && strings.TrimSpace(header.NotebookModel) != "" {
					modelName = strings.TrimSpace(header.NotebookModel)
				}
			}

			candTokens := tokenizeModel(baseName + " " + modelName)
			score := scoreTokenMatch(queryTokens, productTokens, candTokens, strings.ToLower(product), strings.ToLower(modelName))
			if score > 0 {
				matches = append(matches, NBFCMatch{
					Path:          fullPath,
					NotebookModel: modelName,
					Score:         score,
				})
			}
		}
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Score != matches[j].Score {
			return matches[i].Score > matches[j].Score
		}
		return matches[i].Path < matches[j].Path
	})

	if len(matches) > 10 {
		matches = matches[:10]
	}
	return matches
}

func tokenizeModel(s string) []string {
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tok := cur.String()
			// Skip generic filler tokens
			switch tok {
			case "inc", "corp", "corporation", "co", "ltd", "limited", "computer", "system", "laptop", "notebook", "pc":
			default:
				tokens = append(tokens, tok)
			}
			cur.Reset()
		}
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

func scoreTokenMatch(queryTokens, productTokens, candTokens []string, productLower, modelLower string) float64 {
	if len(candTokens) == 0 {
		return 0
	}
	candSet := make(map[string]bool, len(candTokens))
	for _, t := range candTokens {
		candSet[t] = true
	}

	var score float64
	productHits := 0
	for _, t := range productTokens {
		if candSet[t] {
			productHits++
			score += 3.0
		} else {
			// Prefix match (e.g. "x13" vs "x13g3" or "an515" vs "an515-58")
			for ct := range candSet {
				if len(t) >= 3 && len(ct) >= 3 && (strings.HasPrefix(ct, t) || strings.HasPrefix(t, ct)) {
					productHits++
					score += 1.5
					break
				}
			}
		}
	}

	vendorHits := 0
	for _, t := range queryTokens {
		if candSet[t] {
			vendorHits++
			score += 1.0
		}
	}

	if productHits == 0 && vendorHits < 2 {
		return 0
	}
	if productLower != "" && strings.Contains(modelLower, productLower) {
		score += 8.0
	}
	return score
}
