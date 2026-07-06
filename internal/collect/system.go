package collect

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// System collector: loadavg, process/thread counts, boot time, uptime.

func SampleSystem() *state.SystemInfo {
	info := &state.SystemInfo{}

	// /proc/loadavg: "0.52 0.48 0.46 2/1234 56789" — field 4 is running/total-threads
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		f := strings.Fields(string(b))
		if len(f) >= 3 {
			info.LoadAvg = f[0] + " " + f[1] + " " + f[2]
		}
		if len(f) >= 4 {
			if i := strings.IndexByte(f[3], '/'); i >= 0 {
				if n, err := strconv.Atoi(f[3][i+1:]); err == nil {
					info.Threads = n
				}
			}
		}
	}

	// process count: numeric entries in /proc
	if entries, err := os.ReadDir("/proc"); err == nil {
		n := 0
		for _, e := range entries {
			name := e.Name()
			if name[0] >= '1' && name[0] <= '9' {
				n++
			}
		}
		info.Processes = n
	}

	// boot time from /proc/stat btime; format is parsed by shell clients — keep it exact.
	if f, err := os.Open("/proc/stat"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "btime ") {
				if v, err := strconv.ParseInt(strings.TrimSpace(line[6:]), 10, 64); err == nil {
					info.BootTime = time.Unix(v, 0).Format("2006-01-02 15:04:05")
				}
				break
			}
		}
		f.Close()
	}

	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		f := strings.Fields(string(b))
		if len(f) >= 1 {
			if v, err := strconv.ParseFloat(f[0], 64); err == nil {
				info.UptimeSec = int64(v)
			}
		}
	}
	return info
}
