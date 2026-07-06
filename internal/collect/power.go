package collect

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// CPU/package power via the kernel's powercap (RAPL) interface: Δenergy_uj → watts,
// exactly like the Intel Arc's energy counter. The kernel ships energy_uj root-only
// (side-channel hardening), so most systems need the packaged udev rule once; until
// then the collector degrades to Available=false with an actionable hint.

const powercapRoot = "/sys/class/powercap"

type raplDomain struct {
	path     string // .../intel-rapl:0
	name     string // package-0, core, dram…
	topLevel bool   // no parent domain — safe to sum without double counting
	prevUJ   int64
	prevAt   time.Time
}

type PowerCollector struct {
	domains  []*raplDomain
	scanned  bool
	readable bool
}

func NewPowerCollector() *PowerCollector { return &PowerCollector{} }

func (p *PowerCollector) Reset() {
	for _, d := range p.domains {
		d.prevAt = time.Time{}
	}
}

func (p *PowerCollector) scan() {
	p.scanned = true
	entries, err := os.ReadDir(powercapRoot)
	if err != nil {
		return
	}
	for _, e := range entries {
		n := e.Name()
		// domains look like intel-rapl:0 (top) and intel-rapl:0:0 (sub)
		if !strings.Contains(n, ":") {
			continue // the controller node itself (e.g. "intel-rapl")
		}
		dir := filepath.Join(powercapRoot, n)
		if _, err := os.Stat(filepath.Join(dir, "energy_uj")); err != nil {
			continue
		}
		name, _ := readTrimmed(filepath.Join(dir, "name"))
		d := &raplDomain{
			path:     dir,
			name:     name,
			topLevel: strings.Count(n, ":") == 1,
		}
		p.domains = append(p.domains, d)
	}
	sort.Slice(p.domains, func(a, b int) bool { return p.domains[a].path < p.domains[b].path })
	// readability probe on the first domain
	for _, d := range p.domains {
		if _, err := os.ReadFile(filepath.Join(d.path, "energy_uj")); err == nil {
			p.readable = true
		}
		break
	}
}

func (p *PowerCollector) Sample() *state.PowerInfo {
	if !p.scanned {
		p.scan()
	}
	info := &state.PowerInfo{}
	if len(p.domains) == 0 {
		info.Hint = "no RAPL powercap domains found"
		return info
	}

	now := time.Now()
	anyRead := false
	for _, d := range p.domains {
		uj, ok := readInt(filepath.Join(d.path, "energy_uj"))
		if !ok {
			continue
		}
		anyRead = true
		var watts float64
		haveRate := false
		if !d.prevAt.IsZero() && uj >= d.prevUJ {
			dt := now.Sub(d.prevAt).Seconds()
			if dt > 0.2 {
				watts = float64(uj-d.prevUJ) / 1e6 / dt
				haveRate = true
			}
		}
		d.prevUJ = uj
		d.prevAt = now

		dom := state.PowerDomain{Name: d.name, TopLevel: d.topLevel}
		if haveRate {
			dom.Watts = watts
			if d.topLevel {
				info.CPUPackageWatts += watts
			}
		}
		info.Domains = append(info.Domains, dom)
	}

	if !anyRead {
		info.Hint = "RAPL energy counters are root-only on this kernel — install the packaged udev rule: sudo make install-udev (see README)"
		return info
	}
	info.Available = true
	return info
}
