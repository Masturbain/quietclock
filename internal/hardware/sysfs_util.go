package hardware

import (
	"os"
	"strconv"
	"strings"
)

// parseCPUListFile parses Linux cpulist syntax like "0-3,8,10-11".
func parseCPUListFile(path string) map[int]bool {
	raw := strings.TrimSpace(readStringFile(path))
	if raw == "" {
		return nil
	}
	res := make(map[int]bool)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.Contains(part, "-") {
			bounds := strings.SplitN(part, "-", 2)
			lo, err1 := strconv.Atoi(bounds[0])
			hi, err2 := strconv.Atoi(bounds[1])
			if err1 == nil && err2 == nil && lo <= hi {
				for i := lo; i <= hi; i++ {
					res[i] = true
				}
			}
		} else if id, err := strconv.Atoi(part); err == nil {
			res[id] = true
		}
	}
	return res
}

func readStringFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

func readInt64File(path string) (int64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
}

func readUint64File(path string) (uint64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
}

func isWritable(path string) bool {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}
