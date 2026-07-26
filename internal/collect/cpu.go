package collect

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// CPU collector: /proc/stat jiffy deltas (total + per-core), model from /proc/cpuinfo,
// frequency = max scaling_cur_freq, package temperature via hwmon.

type cpuTimes struct {
	busy, idle uint64
}

type CPUCollector struct {
	prev      map[string]cpuTimes // "cpu", "cpu0", ...
	model     string
	freqPaths []string
	temp      cpuTempSource
}

func NewCPUCollector() *CPUCollector { return &CPUCollector{} }

// Reset drops delta state so the next sample is a warm-up (usage 0).
func (c *CPUCollector) Reset() { c.prev = nil }

// parseProcStat reads "cpu*" lines: busy = user+nice+system+irq+softirq+steal,
// idle = idle+iowait.
func parseProcStat(r io.Reader) map[string]cpuTimes {
	out := map[string]cpuTimes{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "cpu") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 8 {
			continue
		}
		var v [10]uint64
		for i := 1; i < len(f) && i <= 10; i++ {
			n, err := strconv.ParseUint(f[i], 10, 64)
			if err != nil {
				break
			}
			v[i-1] = n
		}
		busy := v[0] + v[1] + v[2] + v[5] + v[6] + v[7] // user nice system irq softirq steal
		idle := v[3] + v[4]                             // idle iowait
		out[f[0]] = cpuTimes{busy: busy, idle: idle}
	}
	return out
}

func usagePct(prev, cur cpuTimes) float64 {
	db := cur.busy - prev.busy
	di := cur.idle - prev.idle
	tot := db + di
	if tot == 0 {
		return 0
	}
	p := float64(db) / float64(tot) * 100
	if p < 0 {
		p = 0
	}
	if p > 100 {
		p = 100
	}
	return p
}

func (c *CPUCollector) Sample() *state.CPUInfo {
	info := &state.CPUInfo{}

	f, err := os.Open("/proc/stat")
	if err != nil {
		return info
	}
	cur := parseProcStat(f)
	f.Close()

	// core count = cpuN entries (robust vs offline cores)
	var cores []string
	for k := range cur {
		if k != "cpu" {
			cores = append(cores, k)
		}
	}
	info.Count = len(cores)
	info.CoreUsage = make([]float64, info.Count)

	if c.prev != nil {
		if p, ok := c.prev["cpu"]; ok {
			info.Usage = usagePct(p, cur["cpu"])
		}
		for i := 0; i < info.Count; i++ {
			key := "cpu" + strconv.Itoa(i)
			if p, ok := c.prev[key]; ok {
				info.CoreUsage[i] = usagePct(p, cur[key])
			}
		}
	}
	c.prev = cur

	info.Model = c.cpuModel()
	info.Frequency = c.frequencyMHz()
	info.Temperature = c.temp.read()
	return info
}

func (c *CPUCollector) cpuModel() string {
	if c.model != "" {
		return c.model
	}
	f, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "model name") {
			if i := strings.IndexByte(line, ':'); i >= 0 {
				c.model = strings.TrimSpace(line[i+1:])
				return c.model
			}
		}
	}
	return ""
}

func (c *CPUCollector) frequencyMHz() float64 {
	if c.freqPaths == nil {
		c.freqPaths, _ = filepath.Glob("/sys/devices/system/cpu/cpu*/cpufreq/scaling_cur_freq")
		if c.freqPaths == nil {
			c.freqPaths = []string{}
		}
	}
	var maxKHz int64
	for _, p := range c.freqPaths {
		if v, ok := readInt(p); ok && v > maxKHz {
			maxKHz = v
		}
	}
	if maxKHz > 0 {
		return float64(maxKHz) / 1000.0
	}
	// fallback: /proc/cpuinfo "cpu MHz"
	f, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	var maxMHz float64
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "cpu MHz") {
			if i := strings.IndexByte(line, ':'); i >= 0 {
				if v, err := strconv.ParseFloat(strings.TrimSpace(line[i+1:]), 64); err == nil && v > maxMHz {
					maxMHz = v
				}
			}
		}
	}
	return maxMHz
}
