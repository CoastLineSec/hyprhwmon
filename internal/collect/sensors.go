package collect

import (
	"path/filepath"
	"sort"
	"strings"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// Full hwmon enumeration — every chip, every labeled channel. This is the "entire field"
// sensors view: temps, fans, power, voltages and raw energy counters.

func channelLabel(inputPath, fallback string) string {
	if l, ok := readTrimmed(strings.TrimSuffix(inputPath, "_input") + "_label"); ok && l != "" {
		return l
	}
	return fallback
}

func collectChannels(dir, prefix string, scale float64) []state.SensorChannel {
	inputs, _ := filepath.Glob(filepath.Join(dir, prefix+"[0-9]*_input"))
	sort.Strings(inputs)
	var out []state.SensorChannel
	for _, in := range inputs {
		v, ok := readInt(in)
		if !ok {
			continue
		}
		base := strings.TrimSuffix(filepath.Base(in), "_input")
		ch := state.SensorChannel{
			Label: channelLabel(in, base),
			Value: float64(v) / scale,
		}
		if m, ok := readInt(strings.TrimSuffix(in, "_input") + "_max"); ok {
			ch.Max = float64(m) / scale
		}
		if c, ok := readInt(strings.TrimSuffix(in, "_input") + "_crit"); ok {
			ch.Crit = float64(c) / scale
		}
		out = append(out, ch)
	}
	return out
}

func SampleSensors() *state.SensorsReport {
	rep := &state.SensorsReport{}
	for _, chip := range hwmonChips() {
		sc := state.SensorChip{
			Hwmon:    filepath.Base(chip.Dir),
			Name:     chip.Name,
			Temps:    collectChannels(chip.Dir, "temp", 1000), // m°C → °C
			Fans:     collectChannels(chip.Dir, "fan", 1),     // RPM
			Power:    collectChannels(chip.Dir, "power", 1e6), // µW → W
			Voltages: collectChannels(chip.Dir, "in", 1),      // mV
			Energy:   collectChannels(chip.Dir, "energy", 1),  // µJ counters
		}
		if len(sc.Temps)+len(sc.Fans)+len(sc.Power)+len(sc.Voltages)+len(sc.Energy) == 0 {
			continue
		}
		rep.Chips = append(rep.Chips, sc)
	}
	return rep
}
