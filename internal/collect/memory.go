package collect

import (
	"bufio"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// Memory collector: /proc/meminfo, all values in KB. Used = MemTotal - MemAvailable.

func parseMeminfo(r io.Reader) *state.MemoryInfo {
	m := &state.MemoryInfo{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		i := strings.IndexByte(line, ':')
		if i < 0 {
			continue
		}
		key := line[:i]
		val := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line[i+1:]), "kB"))
		n, err := strconv.ParseUint(strings.TrimSpace(val), 10, 64)
		if err != nil {
			continue
		}
		switch key {
		case "MemTotal":
			m.Total = n
		case "MemFree":
			m.Free = n
		case "MemAvailable":
			m.Available = n
		case "Buffers":
			m.Buffers = n
		case "Cached":
			m.Cached = n
		case "Shmem":
			m.Shared = n
		case "SwapTotal":
			m.SwapTotal = n
		case "SwapFree":
			m.SwapFree = n
		}
	}
	if m.Total >= m.Available {
		m.Used = m.Total - m.Available
	}
	if m.Total > 0 {
		m.UsedPercent = float64(m.Used) / float64(m.Total) * 100
	}
	return m
}

func SampleMemory() *state.MemoryInfo {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return &state.MemoryInfo{}
	}
	defer f.Close()
	return parseMeminfo(f)
}
