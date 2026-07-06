package collect

import (
	"bufio"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// Network collector: /proc/net/dev cumulative bytes → per-second rates.
// An interface counts as physical when /sys/class/net/<if>/device exists or its name
// carries a known physical prefix; virtual noise is excluded regardless.

var netExcludePrefixes = []string{"lo", "veth", "docker", "br-", "virbr", "tun", "tap", "wg", "tailscale"}
var netIncludePrefixes = []string{"wl", "en", "eth", "ww", "usb", "lxc"}

func netIfaceWanted(name string) bool {
	for _, p := range netExcludePrefixes {
		if strings.HasPrefix(name, p) {
			return false
		}
	}
	if _, err := os.Stat("/sys/class/net/" + name + "/device"); err == nil {
		return true
	}
	for _, p := range netIncludePrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

type netCounters struct {
	rx, tx uint64
}

type NetworkCollector struct {
	prev   map[string]netCounters
	prevAt time.Time
}

func NewNetworkCollector() *NetworkCollector { return &NetworkCollector{} }

func (n *NetworkCollector) Reset() { n.prev = nil }

func parseNetDev(r io.Reader) map[string]netCounters {
	out := map[string]netCounters{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		i := strings.IndexByte(line, ':')
		if i < 0 {
			continue
		}
		name := strings.TrimSpace(line[:i])
		f := strings.Fields(line[i+1:])
		if len(f) < 9 {
			continue
		}
		rx, err1 := strconv.ParseUint(f[0], 10, 64)
		tx, err2 := strconv.ParseUint(f[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		out[name] = netCounters{rx: rx, tx: tx}
	}
	return out
}

func (n *NetworkCollector) Sample() *state.NetworkInfo {
	info := &state.NetworkInfo{Interfaces: []state.NetIface{}}
	f, err := os.Open("/proc/net/dev")
	if err != nil {
		return info
	}
	cur := parseNetDev(f)
	f.Close()
	now := time.Now()

	dt := 0.0
	if n.prev != nil {
		dt = now.Sub(n.prevAt).Seconds()
	}

	for name, c := range cur {
		if !netIfaceWanted(name) {
			continue
		}
		iface := state.NetIface{Name: name, Rx: c.rx, Tx: c.tx}
		if dt > 0 {
			if p, ok := n.prev[name]; ok && c.rx >= p.rx && c.tx >= p.tx {
				iface.RxRate = float64(c.rx-p.rx) / dt
				iface.TxRate = float64(c.tx-p.tx) / dt
			}
		}
		info.TotalRxRate += iface.RxRate
		info.TotalTxRate += iface.TxRate
		info.Interfaces = append(info.Interfaces, iface)
	}
	n.prev = cur
	n.prevAt = now
	return info
}
