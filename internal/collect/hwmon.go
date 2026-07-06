package collect

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// hwmon helpers shared by the CPU-temp lookup, the GPU collectors and the sensors report.

const hwmonRoot = "/sys/class/hwmon"

func readTrimmed(path string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(b)), true
}

func readInt(path string) (int64, bool) {
	s, ok := readTrimmed(path)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// milli reads a value expressed in thousandths (m°C, mV) as a float unit value.
func readMilli(path string) (float64, bool) {
	v, ok := readInt(path)
	if !ok {
		return 0, false
	}
	return float64(v) / 1000.0, true
}

// hwmonChips lists hwmon dirs with their chip names.
func hwmonChips() []struct{ Dir, Name string } {
	var out []struct{ Dir, Name string }
	entries, err := os.ReadDir(hwmonRoot)
	if err != nil {
		return out
	}
	for _, e := range entries {
		dir := filepath.Join(hwmonRoot, e.Name())
		name, _ := readTrimmed(filepath.Join(dir, "name"))
		out = append(out, struct{ Dir, Name string }{dir, name})
	}
	return out
}

// cpuTempPath finds (and caches) the best CPU package temperature input.
type cpuTempSource struct {
	path string
}

var cpuChipNames = map[string]bool{
	"coretemp": true, "k10temp": true, "k8temp": true, "zenpower": true, "cpu_thermal": true,
}

var cpuLabelPref = []string{"Package id 0", "Tctl", "Tdie"}

func (c *cpuTempSource) read() float64 {
	if c.path != "" {
		if t, ok := readMilli(c.path); ok {
			return t
		}
		c.path = "" // stale (module reload etc.) — rediscover
	}
	for _, chip := range hwmonChips() {
		if !cpuChipNames[chip.Name] {
			continue
		}
		inputs, _ := filepath.Glob(filepath.Join(chip.Dir, "temp*_input"))
		if len(inputs) == 0 {
			continue
		}
		// prefer the package/whole-die channel by label
		for _, want := range cpuLabelPref {
			for _, in := range inputs {
				label, _ := readTrimmed(strings.TrimSuffix(in, "_input") + "_label")
				if label == want {
					if t, ok := readMilli(in); ok {
						c.path = in
						return t
					}
				}
			}
		}
		// else the max of all inputs (per-core chips)
		best, bestPath := -1.0, ""
		for _, in := range inputs {
			if t, ok := readMilli(in); ok && t > best {
				best, bestPath = t, in
			}
		}
		if bestPath != "" {
			c.path = bestPath
			return best
		}
	}
	// fallback: thermal zones
	zones, _ := filepath.Glob("/sys/class/thermal/thermal_zone*/type")
	for _, z := range zones {
		typ, _ := readTrimmed(z)
		if typ == "x86_pkg_temp" || strings.Contains(typ, "cpu") {
			if t, ok := readMilli(strings.TrimSuffix(z, "type") + "temp"); ok {
				return t
			}
		}
	}
	return 0
}
