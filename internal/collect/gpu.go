package collect

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// GPU enumeration: /sys/class/drm/card* → PCI ids, bus address, driver. Extras (temps,
// busy, VRAM, power, clocks) are vendor-specific and only collected for watched pciIds
// during ticks; the on-demand `gpu` request reads everything for every card.

var cardRe = regexp.MustCompile(`^card[0-9]+$`)

// AllGPUDevices is an internal demand token used when every detected GPU should have
// dynamic metrics collected. PCI IDs remain the normal client-facing watch identifiers.
const AllGPUDevices = "*"

type gpuDevice struct {
	Card   string // "card0"
	Dir    string // /sys/class/drm/card0/device
	PciBus string // 0000:03:00.0
	PciID  string // 8086:56a0
	Vendor string
	Driver string

	name     string // resolved lazily
	fullName string

	intel *intelGPUState // per-device delta state (energy)
}

type GPUCollector struct {
	devices []*gpuDevice
	nvidia  nvidiaCollector
	pciDB   *pciIDs
}

func NewGPUCollector() *GPUCollector {
	g := &GPUCollector{pciDB: newPciIDs()}
	g.enumerate()
	return g
}

func vendorName(id string) string {
	switch id {
	case "8086":
		return "Intel"
	case "10de":
		return "NVIDIA"
	case "1002":
		return "AMD"
	default:
		return "Unknown"
	}
}

func (g *GPUCollector) enumerate() {
	// carry per-device delta state (Δenergy baselines) across re-enumeration
	type previousDevice struct {
		intel          *intelGPUState
		name, fullName string
	}
	previous := map[string]previousDevice{}
	for _, d := range g.devices {
		previous[d.PciBus] = previousDevice{
			intel: d.intel, name: d.name, fullName: d.fullName,
		}
	}
	g.devices = nil
	entries, err := os.ReadDir("/sys/class/drm")
	if err != nil {
		return
	}
	for _, e := range entries {
		if !cardRe.MatchString(e.Name()) {
			continue
		}
		devDir := filepath.Join("/sys/class/drm", e.Name(), "device")
		ven, ok1 := readTrimmed(filepath.Join(devDir, "vendor"))
		dev, ok2 := readTrimmed(filepath.Join(devDir, "device"))
		if !ok1 || !ok2 {
			continue
		}
		ven = strings.TrimPrefix(strings.ToLower(ven), "0x")
		dev = strings.TrimPrefix(strings.ToLower(dev), "0x")

		pciBus := ""
		if target, err := os.Readlink(devDir); err == nil {
			pciBus = filepath.Base(target)
		}
		driver := ""
		if target, err := os.Readlink(filepath.Join(devDir, "driver")); err == nil {
			driver = filepath.Base(target)
		}

		prev := previous[pciBus]
		ist := prev.intel
		if ist == nil {
			ist = &intelGPUState{}
		}
		g.devices = append(g.devices, &gpuDevice{
			Card:     e.Name(),
			Dir:      devDir,
			PciBus:   pciBus,
			PciID:    ven + ":" + dev,
			Vendor:   vendorName(ven),
			Driver:   driver,
			name:     prev.name,
			fullName: prev.fullName,
			intel:    ist,
		})
	}
}

// resolveNames fills displayName/fullName for every device (name ladder:
// nvidia-smi → product_name → pci.ids → fallback).
func (g *GPUCollector) resolveNames() {
	smiNames := map[string]string{}
	hasNvidia := false
	for _, d := range g.devices {
		if d.Vendor == "NVIDIA" {
			hasNvidia = true
		}
	}
	if hasNvidia {
		smiNames = g.nvidia.queryNames()
	}
	for _, d := range g.devices {
		if d.name != "" {
			continue
		}
		if n, ok := smiNames[normBus(d.PciBus)]; ok && n != "" {
			d.name = n
			d.fullName = n
			continue
		}
		if pn, ok := readTrimmed(filepath.Join(d.Dir, "product_name")); ok && pn != "" {
			d.name = pn
			d.fullName = pn
			continue
		}
		if disp, full, ok := g.pciDB.lookup(d.PciID); ok {
			d.name = disp
			d.fullName = full
			continue
		}
		d.name = "GPU " + d.PciID
		d.fullName = d.name
	}
}

// normBus normalizes a PCI address for matching across sources: lowercase and
// domain-stripped ("00000000:05:00.0" and "0000:05:00.0" both → "05:00.0").
func normBus(bus string) string {
	bus = strings.ToLower(strings.TrimSpace(bus))
	if i := strings.IndexByte(bus, ':'); i >= 0 {
		if strings.Count(bus, ":") == 2 { // has a domain part
			return bus[i+1:]
		}
	}
	return bus
}

// SampleTick fills metadata for all GPUs and extras only for watched pciIds.
func (g *GPUCollector) SampleTick(watched []string) []state.GPUInfo {
	for _, id := range watched {
		if id == AllGPUDevices {
			g.enumerate()
			return g.collect(nil, true)
		}
	}
	return g.collect(watched, false)
}

// FullReport reads everything for every card (the on-demand `gpu` request).
func (g *GPUCollector) FullReport() []state.GPUInfo {
	g.enumerate() // pick up hotplug on explicit queries
	for _, d := range g.devices {
		d.name = ""
	}
	return g.collect(nil, true)
}

func (g *GPUCollector) collect(watched []string, all bool) []state.GPUInfo {
	g.resolveNames()

	watchSet := map[string]bool{}
	for _, w := range watched {
		watchSet[strings.ToLower(w)] = true
	}

	// one batched nvidia-smi call covers every watched/queried NVIDIA card
	wantNvidia := false
	for _, d := range g.devices {
		if d.Vendor == "NVIDIA" && (all || watchSet[d.PciID]) {
			wantNvidia = true
		}
	}
	var smi map[string]nvidiaMetrics
	if wantNvidia {
		smi = g.nvidia.queryMetrics()
	}

	out := make([]state.GPUInfo, 0, len(g.devices))
	for i, d := range g.devices {
		info := state.GPUInfo{
			Index:       i,
			Card:        d.Card,
			PciBus:      d.PciBus,
			PciID:       d.PciID,
			Vendor:      d.Vendor,
			Driver:      d.Driver,
			DisplayName: d.name,
			FullName:    d.fullName,
		}
		if all || watchSet[d.PciID] {
			switch d.Vendor {
			case "NVIDIA":
				if m, ok := smi[normBus(d.PciBus)]; ok {
					applyNvidia(&info, m)
				} else {
					collectNvidiaHwmonFallback(&info, d) // nouveau / smi absent
				}
			case "AMD":
				collectAMD(&info, d)
			case "Intel":
				collectIntel(&info, d)
			}
		}
		out = append(out, info)
	}
	return out
}
