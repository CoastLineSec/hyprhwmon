package collect

import (
	"bufio"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// Disk I/O collector: /proc/diskstats sector counters (×512 → bytes) → per-second rates.
// Whole disks only — counting partitions or dm layers on top would double the real I/O.

var wholeDiskRe = regexp.MustCompile(`^(sd[a-z]+|vd[a-z]+|xvd[a-z]+|nvme\d+n\d+|mmcblk\d+)$`)

type diskCounters struct {
	readSectors, writeSectors uint64
}

type DiskIOCollector struct {
	prev   map[string]diskCounters
	prevAt time.Time
}

func NewDiskIOCollector() *DiskIOCollector { return &DiskIOCollector{} }

func (d *DiskIOCollector) Reset() { d.prev = nil }

func parseDiskstats(r io.Reader) map[string]diskCounters {
	out := map[string]diskCounters{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 10 {
			continue
		}
		name := f[2]
		if !wholeDiskRe.MatchString(name) {
			continue
		}
		rd, err1 := strconv.ParseUint(f[5], 10, 64)
		wr, err2 := strconv.ParseUint(f[9], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		out[name] = diskCounters{readSectors: rd, writeSectors: wr}
	}
	return out
}

func (d *DiskIOCollector) Sample() *state.DiskIOInfo {
	info := &state.DiskIOInfo{Devices: []state.DiskDev{}}
	f, err := os.Open("/proc/diskstats")
	if err != nil {
		return info
	}
	cur := parseDiskstats(f)
	f.Close()
	now := time.Now()

	dt := 0.0
	if d.prev != nil {
		dt = now.Sub(d.prevAt).Seconds()
	}

	for name, c := range cur {
		// require the device to exist as a block device (filters stale entries)
		if _, err := os.Stat("/sys/block/" + name); err != nil {
			continue
		}
		dev := state.DiskDev{Name: name, ReadBytes: c.readSectors * 512, WriteBytes: c.writeSectors * 512}
		if dt > 0 {
			if p, ok := d.prev[name]; ok && c.readSectors >= p.readSectors && c.writeSectors >= p.writeSectors {
				dev.ReadRate = float64(c.readSectors-p.readSectors) * 512 / dt
				dev.WriteRate = float64(c.writeSectors-p.writeSectors) * 512 / dt
			}
		}
		info.TotalReadRate += dev.ReadRate
		info.TotalWriteRate += dev.WriteRate
		info.Devices = append(info.Devices, dev)
	}
	d.prev = cur
	d.prevAt = now
	return info
}
