package collect

import (
	"strings"
	"testing"
	"time"
)

func TestParseProcStat(t *testing.T) {
	in := `cpu  100 5 50 1000 20 3 7 2 0 0
cpu0 50 2 25 500 10 1 3 1 0 0
cpu1 50 3 25 500 10 2 4 1 0 0
intr 12345
`
	got := parseProcStat(strings.NewReader(in))
	if len(got) != 3 {
		t.Fatalf("want 3 entries, got %d", len(got))
	}
	// busy = 100+5+50+3+7+2 = 167; idle = 1000+20 = 1020
	if got["cpu"].busy != 167 || got["cpu"].idle != 1020 {
		t.Errorf("cpu totals wrong: %+v", got["cpu"])
	}
}

func TestUsagePct(t *testing.T) {
	prev := cpuTimes{busy: 100, idle: 900}
	cur := cpuTimes{busy: 150, idle: 950}
	// Δbusy=50 Δidle=50 → 50%
	if p := usagePct(prev, cur); p < 49.9 || p > 50.1 {
		t.Errorf("want 50%%, got %f", p)
	}
	if p := usagePct(cur, cur); p != 0 {
		t.Errorf("no delta should be 0, got %f", p)
	}
}

func TestParseMeminfo(t *testing.T) {
	in := `MemTotal:       32000000 kB
MemFree:         8000000 kB
MemAvailable:   16000000 kB
Buffers:          500000 kB
Cached:          6000000 kB
Shmem:            300000 kB
SwapTotal:       8000000 kB
SwapFree:        7000000 kB
`
	m := parseMeminfo(strings.NewReader(in))
	if m.Total != 32000000 || m.Available != 16000000 {
		t.Fatalf("parse wrong: %+v", m)
	}
	if m.Used != 16000000 {
		t.Errorf("Used = Total-Available: want 16000000, got %d", m.Used)
	}
	if m.UsedPercent < 49.9 || m.UsedPercent > 50.1 {
		t.Errorf("usedPercent want 50, got %f", m.UsedPercent)
	}
}

func TestParseNetDev(t *testing.T) {
	in := `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 1000       10    0    0    0     0          0         0     1000      10    0    0    0     0       0          0
  wlan0: 5000000  4000    0    0    0     0          0         0   300000    2000    0    0    0     0       0          0
`
	got := parseNetDev(strings.NewReader(in))
	if got["wlan0"].rx != 5000000 || got["wlan0"].tx != 300000 {
		t.Errorf("wlan0 wrong: %+v", got["wlan0"])
	}
	if _, ok := got["lo"]; !ok {
		t.Error("parser should return lo (filtering happens later)")
	}
}

func TestNetIfaceWanted(t *testing.T) {
	for _, bad := range []string{"lo", "veth1234", "docker0", "br-abc", "virbr0", "tun0", "wg0", "tailscale0"} {
		if netIfaceWanted(bad) {
			t.Errorf("%s should be excluded", bad)
		}
	}
}

func TestParseDiskstats(t *testing.T) {
	in := `   8       0 sda 1000 0 2048000 500 2000 0 4096000 800 0 400 1300
   8       1 sda1 900 0 2000000 480 1900 0 4000000 780 0 380 1260
 259       0 nvme0n1 5000 0 10000000 900 6000 0 12000000 1100 0 700 2000
 253       0 dm-0 100 0 200000 50 100 0 200000 50 0 20 100
`
	got := parseDiskstats(strings.NewReader(in))
	if len(got) != 2 {
		t.Fatalf("want sda + nvme0n1 only, got %v", got)
	}
	if got["sda"].readSectors != 2048000 || got["sda"].writeSectors != 4096000 {
		t.Errorf("sda sectors wrong: %+v", got["sda"])
	}
	if _, ok := got["sda1"]; ok {
		t.Error("partitions must be excluded")
	}
}

func TestParseMounts(t *testing.T) {
	in := `/dev/nvme0n1p2 / ext4 rw,relatime 0 0
/dev/nvme0n1p2 /home ext4 rw,relatime 0 0
proc /proc proc rw 0 0
tmpfs /tmp tmpfs rw 0 0
/dev/sda1 /mnt/data\040drive ext4 rw 0 0
/dev/sdb1 /mnt/tab\011and\134slash ext4 rw 0 0
overlay /var/lib/docker/overlay2/x/merged overlay rw 0 0
`
	got := parseMounts(strings.NewReader(in))
	if len(got) != 3 {
		t.Fatalf("want 3 mounts (dedupe + virtual filtered), got %+v", got)
	}
	if got[0].mount != "/" {
		t.Errorf("first mount should be / (dedupe first-wins), got %s", got[0].mount)
	}
	if got[1].mount != "/mnt/data drive" {
		t.Errorf("octal space unescape failed: %q", got[1].mount)
	}
	if got[2].mount != "/mnt/tab\tand\\slash" {
		t.Errorf("mount escape decoding failed: %q", got[2].mount)
	}
}

func TestStatfsConcurrencyIsBounded(t *testing.T) {
	for range maxBlockedStatfs {
		statfsSlots <- struct{}{}
	}
	defer func() {
		for range maxBlockedStatfs {
			<-statfsSlots
		}
	}()

	if _, ok := statfsWithTimeout("/", time.Second); ok {
		t.Fatal("statfs should be skipped when all bounded worker slots are occupied")
	}
}

func TestHumanBytes(t *testing.T) {
	cases := map[uint64]string{
		512:           "512B",
		1024:          "1.0K",
		1536:          "1.5K",
		1048576:       "1.0M",
		1979120929341: "1.8T",
	}
	for in, want := range cases {
		if got := HumanBytes(in); got != want {
			t.Errorf("HumanBytes(%d) = %s, want %s", in, got, want)
		}
	}
}

func TestPercent(t *testing.T) {
	if Percent(43.4) != "43%" {
		t.Errorf("got %s", Percent(43.4))
	}
	if Percent(120) != "100%" {
		t.Errorf("clamp failed: %s", Percent(120))
	}
}

func TestParseStatLine(t *testing.T) {
	// comm containing spaces, parens, and a ')' — the classic trap
	line := `1234 (tricky) name)) S 1 1234 1234 0 -1 4194560 100 0 0 0 250 150 0 0 20 0 4 0 987654 1000000 500 18446744073709551615 1 1 0 0 0 0 0 0 0 0 0 0 17 3 0 0 0 0 0`
	sf, ok := parseStatLine(line)
	if !ok {
		t.Fatal("parse failed")
	}
	if sf.comm != "tricky) name)" {
		t.Errorf("comm wrong: %q", sf.comm)
	}
	if sf.ppid != 1 {
		t.Errorf("ppid wrong: %d", sf.ppid)
	}
	if sf.ticks != 400 { // utime 250 + stime 150
		t.Errorf("ticks wrong: %d", sf.ticks)
	}
	if sf.starttime != 987654 {
		t.Errorf("starttime wrong: %d", sf.starttime)
	}
	if sf.state != "S" {
		t.Errorf("state wrong: %q", sf.state)
	}
	if sf.threads != 4 {
		t.Errorf("threads wrong: %d", sf.threads)
	}
}

func TestSplitIDName(t *testing.T) {
	id, name, ok := splitIDName("10de  NVIDIA Corporation")
	if !ok || id != "10de" || name != "NVIDIA Corporation" {
		t.Errorf("vendor parse: %q %q %v", id, name, ok)
	}
}

func TestPciIDsBracketDisplay(t *testing.T) {
	p := newPciIDs()
	p.once.Do(func() {}) // prevent real load
	p.vendors = map[string]string{"10de": "NVIDIA Corporation"}
	p.devices = map[string]map[string]string{"10de": {"2203": "GA102 [GeForce RTX 3090 Ti]"}}
	disp, full, ok := p.lookup("10de:2203")
	if !ok || disp != "GeForce RTX 3090 Ti" || full != "NVIDIA Corporation GA102 [GeForce RTX 3090 Ti]" {
		t.Errorf("lookup: %q / %q / %v", disp, full, ok)
	}
}

func TestNormBus(t *testing.T) {
	if normBus("00000000:05:00.0") != normBus("0000:05:00.0") {
		t.Error("domain normalization failed")
	}
}
