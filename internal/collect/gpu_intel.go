package collect

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// Intel backend — xe (Arc dGPUs) and i915 (iGPUs/older dGPUs), pure sysfs.
// xe exposes labeled hwmon temps (pkg/vram), fans and voltage, but often only an
// energy counter — watts are derived from Δenergy/Δt kept per device.

type intelGPUState struct {
	prevEnergyUJ int64
	prevAt       time.Time
}

func intelHwmonDir(devDir string) string {
	dirs, _ := filepath.Glob(filepath.Join(devDir, "hwmon", "hwmon*"))
	if len(dirs) == 0 {
		return ""
	}
	return dirs[0]
}

func collectIntel(info *state.GPUInfo, d *gpuDevice) {
	hw := intelHwmonDir(d.Dir)
	if hw != "" {
		// labeled temps: pkg → primary, vram → memTemp; fall back to temp1
		inputs, _ := filepath.Glob(filepath.Join(hw, "temp*_input"))
		gotPrimary := false
		for _, in := range inputs {
			label, _ := readTrimmed(strings.TrimSuffix(in, "_input") + "_label")
			t, ok := readMilli(in)
			if !ok {
				continue
			}
			switch label {
			case "pkg":
				info.Temperature = t
				gotPrimary = true
			case "vram":
				v := t
				info.MemTemp = &v
			}
		}
		if !gotPrimary && len(inputs) > 0 {
			if t, ok := readMilli(inputs[0]); ok {
				info.Temperature = t
			}
		}
		if v, ok := readInt(filepath.Join(hw, "fan1_input")); ok {
			f := float64(v)
			info.FanRPM = &f
		}
		if v, ok := readInt(filepath.Join(hw, "in1_input")); ok && v > 0 {
			f := float64(v)
			info.VoltageMV = &f
		} else if v, ok := readInt(filepath.Join(hw, "in0_input")); ok && v > 0 {
			f := float64(v)
			info.VoltageMV = &f
		}

		// direct power if the driver offers it, else derive from the energy counter
		if v, ok := readInt(filepath.Join(hw, "power2_input")); ok && v > 0 {
			f := float64(v) / 1e6
			info.PowerWatts = &f
		} else if v, ok := readInt(filepath.Join(hw, "power1_input")); ok && v > 0 {
			f := float64(v) / 1e6
			info.PowerWatts = &f
		} else {
			for _, ename := range []string{"energy2_input", "energy1_input"} {
				if uj, ok := readInt(filepath.Join(hw, ename)); ok {
					now := time.Now()
					st := d.intel
					if st.prevAt.IsZero() || uj < st.prevEnergyUJ {
						st.prevEnergyUJ, st.prevAt = uj, now
						break
					}
					dt := now.Sub(st.prevAt).Seconds()
					if dt > 0.2 {
						w := float64(uj-st.prevEnergyUJ) / 1e6 / dt
						info.PowerWatts = &w
						st.prevEnergyUJ, st.prevAt = uj, now
					}
					break
				}
			}
		}
	}

	// clocks: xe tile layout first, then i915's flat files
	cardDir := filepath.Dir(d.Dir) // /sys/class/drm/cardN
	for _, p := range []string{
		filepath.Join(d.Dir, "tile0", "gt0", "freq0", "cur_freq"),
		filepath.Join(cardDir, "gt", "gt0", "rps_cur_freq_mhz"),
		filepath.Join(cardDir, "gt_cur_freq_mhz"),
	} {
		if v, ok := readInt(p); ok && v > 0 {
			f := float64(v)
			info.CoreClockMHz = &f
			break
		}
	}
}
