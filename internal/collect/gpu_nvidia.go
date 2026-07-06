package collect

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// NVIDIA backend: one batched nvidia-smi query per pass, hard 2s timeout, and a busy
// guard so a hung smi can never stack up or stall the sampler — absence just means nulls.

type nvidiaMetrics struct {
	name        string
	tempC       float64
	busyPct     *float64
	vramUsedMB  *float64
	vramTotalMB *float64
	powerW      *float64
	coreMHz     *float64
	memMHz      *float64
}

type nvidiaCollector struct {
	busy atomic.Bool
	last map[string]nvidiaMetrics // keyed by normBus
}

func runSmi(fields string) ([][]string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "nvidia-smi",
		"--query-gpu="+fields, "--format=csv,noheader,nounits").Output()
	if err != nil {
		return nil, false
	}
	var rows [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		cols := strings.Split(line, ",")
		for i := range cols {
			cols[i] = strings.TrimSpace(cols[i])
		}
		rows = append(rows, cols)
	}
	return rows, true
}

func (n *nvidiaCollector) queryNames() map[string]string {
	out := map[string]string{}
	rows, ok := runSmi("pci.bus_id,name")
	if !ok {
		return out
	}
	for _, r := range rows {
		if len(r) >= 2 {
			out[normBus(r[0])] = r[1]
		}
	}
	return out
}

func smiFloat(s string) *float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil // "[N/A]" etc.
	}
	return &v
}

func (n *nvidiaCollector) queryMetrics() map[string]nvidiaMetrics {
	if !n.busy.CompareAndSwap(false, true) {
		return n.last // previous exec still running — reuse last values
	}
	defer n.busy.Store(false)

	rows, ok := runSmi("pci.bus_id,name,temperature.gpu,utilization.gpu,memory.used,memory.total,power.draw,clocks.gr,clocks.mem")
	if !ok {
		return n.last
	}
	out := map[string]nvidiaMetrics{}
	for _, r := range rows {
		if len(r) < 9 {
			continue
		}
		m := nvidiaMetrics{name: r[1]}
		if t := smiFloat(r[2]); t != nil {
			m.tempC = *t
		}
		m.busyPct = smiFloat(r[3])
		m.vramUsedMB = smiFloat(r[4])
		m.vramTotalMB = smiFloat(r[5])
		m.powerW = smiFloat(r[6])
		m.coreMHz = smiFloat(r[7])
		m.memMHz = smiFloat(r[8])
		out[normBus(r[0])] = m
	}
	n.last = out
	return out
}

func applyNvidia(info *state.GPUInfo, m nvidiaMetrics) {
	info.Temperature = m.tempC
	info.BusyPercent = m.busyPct
	info.VRAMUsedMB = m.vramUsedMB
	info.VRAMTotalMB = m.vramTotalMB
	info.PowerWatts = m.powerW
	info.CoreClockMHz = m.coreMHz
	info.MemClockMHz = m.memMHz
}

// collectNvidiaHwmonFallback covers nouveau (and smi-less setups): the open driver
// exposes standard hwmon channels under the card device; the proprietary one doesn't.
func collectNvidiaHwmonFallback(info *state.GPUInfo, d *gpuDevice) {
	hw := amdHwmonDir(d.Dir) // same layout: device/hwmon/hwmon*
	if hw == "" {
		return
	}
	if t, ok := readMilli(hw + "/temp1_input"); ok {
		info.Temperature = t
	}
	if v, ok := readInt(hw + "/fan1_input"); ok {
		f := float64(v)
		info.FanRPM = &f
	}
	if v, ok := readInt(hw + "/power1_input"); ok && v > 0 {
		f := float64(v) / 1e6
		info.PowerWatts = &f
	}
}
