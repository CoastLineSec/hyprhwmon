package collect

import (
	"encoding/binary"
	"os"
	"os/user"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// Process collector. CPU%% = Δ(utime+stime)/CLK_TCK / Δwall / NumCPU × 100 (share of total
// capacity, like the shell's existing display). Delta state is keyed by (pid, starttime) so a
// recycled pid never inherits the old process's counters. memoryKB prefers PSS
// (/proc/[pid]/smaps_rollup — the honest number under shared mappings) but reading it for
// every process is too expensive, so only a candidate set (top by CPU ∪ top by RSS) pays
// that cost; the rest report RSS.

const (
	// DefaultProcTopN caps the emitted process list when no client asks for more
	// (setProcTopN; 0 = all).
	DefaultProcTopN = 100
	pssCandidates   = 150
	fullCmdMax      = 512
)

type procKey struct {
	pid   int32
	start uint64
}

type procPrev struct {
	ticks uint64
}

type ProcCollector struct {
	prev   map[procKey]procPrev
	prevAt time.Time

	clkTck  float64
	pageKB  uint64
	users   map[uint32]string
	usersMu sync.Mutex
	nCPU    int
	btime   int64
}

func NewProcCollector() *ProcCollector {
	return &ProcCollector{
		clkTck: readClkTck(),
		pageKB: uint64(os.Getpagesize() / 1024),
		users:  map[uint32]string{},
		nCPU:   runtime.NumCPU(),
		btime:  readBtime(),
	}
}

// readBtime pulls the boot timestamp from /proc/stat (constant for the machine's uptime).
func readBtime() int64 {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	s := string(b)
	i := strings.Index(s, "btime ")
	if i < 0 {
		return 0
	}
	f := strings.Fields(s[i+6:])
	if len(f) == 0 {
		return 0
	}
	v, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func (p *ProcCollector) Reset() { p.prev = nil }

// readClkTck pulls AT_CLKTCK (17) from /proc/self/auxv; falls back to the universal 100.
func readClkTck() float64 {
	b, err := os.ReadFile("/proc/self/auxv")
	if err != nil {
		return 100
	}
	// 64-bit key/value pairs
	for i := 0; i+16 <= len(b); i += 16 {
		key := binary.LittleEndian.Uint64(b[i:])
		if key == 17 {
			return float64(binary.LittleEndian.Uint64(b[i+8:]))
		}
	}
	return 100
}

// statFields holds the fields parsed from /proc/[pid]/stat.
type statFields struct {
	comm      string
	state     string
	ppid      int32
	ticks     uint64 // utime + stime
	threads   int32
	starttime uint64
}

// parseStatLine handles comms containing spaces, ')' and '(' by anchoring on the LAST ')'.
func parseStatLine(line string) (statFields, bool) {
	var out statFields
	open := strings.IndexByte(line, '(')
	close := strings.LastIndexByte(line, ')')
	if open < 0 || close < 0 || close < open {
		return out, false
	}
	out.comm = line[open+1 : close]
	rest := strings.Fields(line[close+1:])
	// rest[0] = state (field 3); ppid = field 4 → rest[1]; utime = field 14 → rest[11];
	// stime = field 15 → rest[12]; num_threads = field 20 → rest[17];
	// starttime = field 22 → rest[19]
	if len(rest) < 20 {
		return out, false
	}
	out.state = rest[0]
	ppid, err := strconv.ParseInt(rest[1], 10, 32)
	if err != nil {
		return out, false
	}
	out.ppid = int32(ppid)
	ut, err1 := strconv.ParseUint(rest[11], 10, 64)
	st, err2 := strconv.ParseUint(rest[12], 10, 64)
	start, err3 := strconv.ParseUint(rest[19], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return out, false
	}
	if th, err := strconv.ParseInt(rest[17], 10, 32); err == nil {
		out.threads = int32(th)
	}
	out.ticks = ut + st
	out.starttime = start
	return out, true
}

func (p *ProcCollector) username(pid string) string {
	b, err := os.ReadFile("/proc/" + pid + "/status")
	if err != nil {
		return ""
	}
	s := string(b)
	i := strings.Index(s, "\nUid:")
	if i < 0 {
		return ""
	}
	f := strings.Fields(s[i+5:])
	if len(f) == 0 {
		return ""
	}
	uid64, err := strconv.ParseUint(f[0], 10, 32)
	if err != nil {
		return ""
	}
	uid := uint32(uid64)
	p.usersMu.Lock()
	if name, ok := p.users[uid]; ok {
		p.usersMu.Unlock()
		return name
	}
	p.usersMu.Unlock()

	name := strconv.FormatUint(uint64(uid), 10)
	if u, err := user.LookupId(name); err == nil {
		name = u.Username
	}
	p.usersMu.Lock()
	if cached, ok := p.users[uid]; ok {
		p.usersMu.Unlock()
		return cached
	}
	p.users[uid] = name
	p.usersMu.Unlock()
	return name
}

// ProcessStartTicks returns the kernel start-time identity for pid. Unlike a rounded
// wall-clock timestamp, this value can be compared exactly before signaling a process.
func ProcessStartTicks(pid int32) (uint64, bool) {
	b, err := os.ReadFile("/proc/" + strconv.FormatInt(int64(pid), 10) + "/stat")
	if err != nil {
		return 0, false
	}
	sf, ok := parseStatLine(string(b))
	if !ok {
		return 0, false
	}
	return sf.starttime, true
}

func readPss(pid string) (uint64, bool) {
	b, err := os.ReadFile("/proc/" + pid + "/smaps_rollup")
	if err != nil {
		return 0, false
	}
	s := string(b)
	i := strings.Index(s, "\nPss:")
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(s[i+5:])
	if len(f) == 0 {
		return 0, false
	}
	v, err := strconv.ParseUint(f[0], 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// Sample collects the process table. topN caps the emitted list (0 = all).
func (p *ProcCollector) Sample(memTotalKB uint64, topN int) []state.ProcInfo {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	now := time.Now()
	dt := 0.0
	if p.prev != nil {
		dt = now.Sub(p.prevAt).Seconds()
	}

	next := make(map[procKey]procPrev, len(p.prev)+64)
	procs := make([]state.ProcInfo, 0, 256)

	for _, e := range entries {
		name := e.Name()
		if name[0] < '1' || name[0] > '9' {
			continue
		}
		pid64, err := strconv.ParseInt(name, 10, 32)
		if err != nil {
			continue
		}
		statB, err := os.ReadFile("/proc/" + name + "/stat")
		if err != nil {
			continue // vanished
		}
		sf, ok := parseStatLine(string(statB))
		if !ok {
			continue
		}
		key := procKey{pid: int32(pid64), start: sf.starttime}
		next[key] = procPrev{ticks: sf.ticks}

		cpu := 0.0
		if dt > 0 {
			if pv, ok := p.prev[key]; ok && sf.ticks >= pv.ticks {
				cpu = float64(sf.ticks-pv.ticks) / p.clkTck / dt / float64(p.nCPU) * 100
				if cpu > 100 {
					cpu = 100
				}
			}
		}

		// RSS from statm field 2 (pages)
		var rssKB uint64
		if mb, err := os.ReadFile("/proc/" + name + "/statm"); err == nil {
			f := strings.Fields(string(mb))
			if len(f) >= 2 {
				if pages, err := strconv.ParseUint(f[1], 10, 64); err == nil {
					rssKB = pages * p.pageKB
				}
			}
		}

		pi := state.ProcInfo{
			PID:          key.pid,
			PPID:         sf.ppid,
			CPU:          cpu,
			Command:      sf.comm,
			RSSKB:        rssKB,
			State:        sf.state,
			Threads:      sf.threads,
			StartedTicks: sf.starttime,
		}
		if p.btime > 0 && p.clkTck > 0 {
			pi.StartedUnix = p.btime + int64(float64(sf.starttime)/p.clkTck)
		}
		procs = append(procs, pi)
	}
	p.prev = next
	p.prevAt = now

	// Candidate set for the expensive reads (PSS, cmdline, username):
	// union of top-N by CPU and top-N by RSS.
	idx := make([]int, len(procs))
	for i := range idx {
		idx[i] = i
	}
	candidate := map[int]bool{}
	sort.Slice(idx, func(a, b int) bool { return procs[idx[a]].CPU > procs[idx[b]].CPU })
	for i := 0; i < len(idx) && i < pssCandidates; i++ {
		candidate[idx[i]] = true
	}
	sort.Slice(idx, func(a, b int) bool { return procs[idx[a]].RSSKB > procs[idx[b]].RSSKB })
	for i := 0; i < len(idx) && i < pssCandidates; i++ {
		candidate[idx[i]] = true
	}

	// enrich candidates with a small worker pool
	workers := p.nCPU
	if workers > 4 {
		workers = 4
	}
	jobs := make(chan int, len(candidate))
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				pr := &procs[i]
				pidStr := strconv.FormatInt(int64(pr.PID), 10)
				if pss, ok := readPss(pidStr); ok {
					pr.PSSKB = pss
				}
				if cb, err := os.ReadFile("/proc/" + pidStr + "/cmdline"); err == nil && len(cb) > 0 {
					cmd := strings.TrimRight(strings.ReplaceAll(string(cb), "\x00", " "), " ")
					if len(cmd) > fullCmdMax {
						cmd = cmd[:fullCmdMax]
					}
					pr.FullCommand = cmd
				}
				pr.Username = p.username(pidStr)
			}
		}()
	}
	for i := range candidate {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	// finalize memory fields + percents
	for i := range procs {
		pr := &procs[i]
		if pr.PSSKB > 0 {
			pr.MemoryKB = pr.PSSKB
		} else {
			pr.MemoryKB = pr.RSSKB
		}
		if memTotalKB > 0 {
			pr.MemoryPercent = float64(pr.MemoryKB) / float64(memTotalKB) * 100
			pr.RSSPercent = float64(pr.RSSKB) / float64(memTotalKB) * 100
			if pr.PSSKB > 0 {
				pr.PSSPercent = float64(pr.PSSKB) / float64(memTotalKB) * 100
			}
		}
	}

	// sorted by CPU (tiebreak: memory), capped at topN (0 = all)
	sort.Slice(procs, func(a, b int) bool {
		if procs[a].CPU != procs[b].CPU {
			return procs[a].CPU > procs[b].CPU
		}
		return procs[a].MemoryKB > procs[b].MemoryKB
	})
	if topN > 0 && len(procs) > topN {
		procs = procs[:topN]
	}
	return procs
}
