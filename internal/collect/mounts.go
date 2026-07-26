package collect

import (
	"bufio"
	"io"
	"math"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// Mounts collector: /proc/self/mounts filtered to real filesystems, sizes via Statfs.
// Each Statfs runs in its own goroutine with a deadline so one hung network mount
// cannot stall the sampling tick; hung entries are skipped for that pass.

var virtualFSTypes = map[string]bool{
	"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true, "tmpfs": true,
	"cgroup": true, "cgroup2": true, "efivarfs": true, "securityfs": true, "debugfs": true,
	"tracefs": true, "fusectl": true, "configfs": true, "ramfs": true, "autofs": true,
	"mqueue": true, "hugetlbfs": true, "binfmt_misc": true, "pstore": true, "bpf": true,
	"squashfs": true, "overlay": true, "fuse.portal": true, "fuse.gvfsd-fuse": true,
	"nsfs": true, "rpc_pipefs": true, "selinuxfs": true,
}

var skipMountPrefixes = []string{"/proc", "/sys", "/dev", "/run/credentials", "/var/lib/docker"}

var mountUnescaper = strings.NewReplacer(
	`\040`, " ",
	`\011`, "\t",
	`\012`, "\n",
	`\134`, `\`,
)

const maxBlockedStatfs = 4

var statfsSlots = make(chan struct{}, maxBlockedStatfs)

type mountEntry struct {
	device, mount, fstype string
}

func parseMounts(r io.Reader) []mountEntry {
	var out []mountEntry
	seenDev := map[string]bool{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 3 {
			continue
		}
		dev, mnt, fstype := f[0], f[1], f[2]
		if virtualFSTypes[fstype] {
			continue
		}
		skip := false
		for _, p := range skipMountPrefixes {
			if strings.HasPrefix(mnt, p) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		// dedupe by device — first mountpoint wins (bind mounts, btrfs subvols)
		if seenDev[dev] {
			continue
		}
		seenDev[dev] = true
		dev = mountUnescaper.Replace(dev)
		mnt = mountUnescaper.Replace(mnt)
		out = append(out, mountEntry{device: dev, mount: mnt, fstype: fstype})
	}
	return out
}

func statfsWithTimeout(path string, timeout time.Duration) (syscall.Statfs_t, bool) {
	type res struct {
		st syscall.Statfs_t
		ok bool
	}
	select {
	case statfsSlots <- struct{}{}:
	default:
		return syscall.Statfs_t{}, false
	}
	ch := make(chan res, 1)
	go func() {
		defer func() { <-statfsSlots }()
		var st syscall.Statfs_t
		err := syscall.Statfs(path, &st)
		ch <- res{st: st, ok: err == nil}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.st, r.ok
	case <-timer.C:
		return syscall.Statfs_t{}, false
	}
}

func SampleMounts() []state.MountInfo {
	f, err := os.Open("/proc/self/mounts")
	if err != nil {
		return nil
	}
	entries := parseMounts(f)
	f.Close()

	out := make([]state.MountInfo, 0, len(entries))
	for _, e := range entries {
		st, ok := statfsWithTimeout(e.mount, time.Second)
		if !ok || st.Blocks == 0 {
			continue
		}
		bs := uint64(st.Bsize)
		total := st.Blocks * bs
		avail := st.Bavail * bs
		free := st.Bfree * bs
		used := total - free
		// percent the way df computes it: used / (used + avail)
		pct := 0.0
		if used+avail > 0 {
			pct = math.Round(float64(used) / float64(used+avail) * 100)
		}
		out = append(out, state.MountInfo{
			Device:     e.device,
			Mount:      e.mount,
			Mountpoint: e.mount,
			FSType:     e.fstype,
			Size:       HumanBytes(total),
			Used:       HumanBytes(used),
			Avail:      HumanBytes(avail),
			Percent:    Percent(pct),
			SizeBytes:  total,
			UsedBytes:  used,
			AvailBytes: avail,
			Total:      total,
		})
	}
	return out
}
