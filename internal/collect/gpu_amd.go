package collect

import (
	"path/filepath"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// AMD (amdgpu) backend — pure sysfs: busy %, VRAM, and the device hwmon's
// temp/power/fan/clock/voltage channels.

func amdHwmonDir(devDir string) string {
	dirs, _ := filepath.Glob(filepath.Join(devDir, "hwmon", "hwmon*"))
	if len(dirs) == 0 {
		return ""
	}
	return dirs[0]
}

func collectAMD(info *state.GPUInfo, d *gpuDevice) {
	if v, ok := readInt(filepath.Join(d.Dir, "gpu_busy_percent")); ok {
		f := float64(v)
		info.BusyPercent = &f
	}
	if v, ok := readInt(filepath.Join(d.Dir, "mem_info_vram_used")); ok {
		f := float64(v) / (1024 * 1024)
		info.VRAMUsedMB = &f
	}
	if v, ok := readInt(filepath.Join(d.Dir, "mem_info_vram_total")); ok {
		f := float64(v) / (1024 * 1024)
		info.VRAMTotalMB = &f
	}

	hw := amdHwmonDir(d.Dir)
	if hw == "" {
		return
	}
	if t, ok := readMilli(filepath.Join(hw, "temp1_input")); ok { // edge
		info.Temperature = t
	}
	if t, ok := readMilli(filepath.Join(hw, "temp2_input")); ok { // junction/hotspot
		info.HotspotTemp = &t
	}
	if t, ok := readMilli(filepath.Join(hw, "temp3_input")); ok { // mem
		info.MemTemp = &t
	}
	// power: µW → W (power1_average preferred, power1_input fallback)
	if v, ok := readInt(filepath.Join(hw, "power1_average")); ok && v > 0 {
		f := float64(v) / 1e6
		info.PowerWatts = &f
	} else if v, ok := readInt(filepath.Join(hw, "power1_input")); ok && v > 0 {
		f := float64(v) / 1e6
		info.PowerWatts = &f
	}
	if v, ok := readInt(filepath.Join(hw, "fan1_input")); ok {
		f := float64(v)
		info.FanRPM = &f
	}
	// clocks: Hz → MHz
	if v, ok := readInt(filepath.Join(hw, "freq1_input")); ok && v > 0 {
		f := float64(v) / 1e6
		info.CoreClockMHz = &f
	}
	if v, ok := readInt(filepath.Join(hw, "freq2_input")); ok && v > 0 {
		f := float64(v) / 1e6
		info.MemClockMHz = &f
	}
	if v, ok := readInt(filepath.Join(hw, "in0_input")); ok && v > 0 {
		f := float64(v)
		info.VoltageMV = &f
	}
}
