package collect

import (
	"bufio"
	"os"
	"strings"
	"syscall"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// Hardware collector: static identity — hostname, kernel, distro, arch, DMI board/BIOS.
// Collected once and cached by the engine.

func dmiField(name string) string {
	s, _ := readTrimmed("/sys/class/dmi/id/" + name) // EACCES on some fields → empty, fine
	return s
}

func SampleHardware() *state.HardwareInfo {
	hw := &state.HardwareInfo{}
	hw.Hostname, _ = os.Hostname()

	var uts syscall.Utsname
	if err := syscall.Uname(&uts); err == nil {
		hw.Kernel = utsString(uts.Release[:])
		hw.Arch = utsString(uts.Machine[:])
	}

	if f, err := os.Open("/etc/os-release"); err == nil {
		sc := bufio.NewScanner(f)
		var pretty, name string
		for sc.Scan() {
			line := sc.Text()
			if v, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
				pretty = strings.Trim(v, `"`)
			} else if v, ok := strings.CutPrefix(line, "NAME="); ok {
				name = strings.Trim(v, `"`)
			}
		}
		f.Close()
		if pretty != "" {
			hw.Distro = pretty
		} else {
			hw.Distro = name
		}
	}

	boardVendor := dmiField("board_vendor")
	boardName := dmiField("board_name")
	hw.BIOS = state.BIOSInfo{
		Vendor:      dmiField("bios_vendor"),
		Version:     dmiField("bios_version"),
		Date:        dmiField("bios_date"),
		Motherboard: strings.TrimSpace(boardVendor + " " + boardName),
	}
	return hw
}

func utsString(b []int8) string {
	out := make([]byte, 0, len(b))
	for _, c := range b {
		if c == 0 {
			break
		}
		out = append(out, byte(c))
	}
	return string(out)
}
