package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/CoastLineSec/hyprhwmon/internal/collect"
)

// `hyprhwmon doctor` — reports what this machine could expose but currently doesn't,
// with the exact commands to unlock it: board sensor kernel modules (chipset/VRM/fan/
// T_SENSOR probes), SATA drive temps, RAPL power counters, NVIDIA metrics.

func hwmonNames() map[string]bool {
	names := map[string]bool{}
	entries, _ := os.ReadDir("/sys/class/hwmon")
	for _, e := range entries {
		if b, err := os.ReadFile(filepath.Join("/sys/class/hwmon", e.Name(), "name")); err == nil {
			names[strings.TrimSpace(string(b))] = true
		}
	}
	return names
}

func moduleAvailable(mod string) bool {
	return exec.Command("modinfo", "-n", mod).Run() == nil
}

func dmi(field string) string {
	b, _ := os.ReadFile("/sys/class/dmi/id/" + field)
	return strings.TrimSpace(string(b))
}

func powercapRuleApplied() bool {
	paths, _ := filepath.Glob("/sys/class/powercap/*/energy_uj")
	for _, path := range paths {
		info, err := os.Stat(path)
		if err == nil && info.Mode().Perm()&0o044 == 0o044 {
			return true
		}
	}
	return false
}

const powercapRule = `# hyprhwmon: allow unprivileged reads of RAPL energy counters for power monitoring.
SUBSYSTEM=="powercap", ACTION=="add", RUN+="/bin/chmod og+r %S%p/energy_uj"
`

func runDoctor(apply bool) {
	fmt.Println("hyprhwmon doctor — sensor & power coverage")
	fmt.Println()

	board := strings.TrimSpace(dmi("board_vendor") + " " + dmi("board_name"))
	fmt.Println("Board:", board)
	names := hwmonNames()

	var chips []string
	for n := range names {
		chips = append(chips, n)
	}
	fmt.Println("hwmon chips:", strings.Join(chips, ", "))
	fmt.Println()

	var suggestions []string
	var modules []string
	needUdevRule := false

	// board EC / Super-I/O sensors
	isAsus := strings.Contains(strings.ToLower(board), "asus")
	hasNct := false
	for n := range names {
		if strings.HasPrefix(n, "nct") {
			hasNct = true
		}
	}
	if isAsus && !names["asusec"] && moduleAvailable("asus_ec_sensors") {
		suggestions = append(suggestions, "asus_ec_sensors — chipset/VRM temps, board fans, and the T_SENSOR probe header on ASUS boards")
		modules = append(modules, "asus_ec_sensors")
	}
	if !hasNct && moduleAvailable("nct6775") {
		suggestions = append(suggestions, "nct6775 — Super-I/O chip: board fan RPMs, rail voltages, extra temps")
		modules = append(modules, "nct6775")
	}

	// SATA drive temps in hwmon
	hasSata := false
	blocks, _ := os.ReadDir("/sys/block")
	for _, b := range blocks {
		if strings.HasPrefix(b.Name(), "sd") {
			if r, err := os.ReadFile(filepath.Join("/sys/block", b.Name(), "device", "vendor")); err == nil && !strings.Contains(strings.ToLower(string(r)), "usb") {
				hasSata = true
			}
		}
	}
	if hasSata && !names["drivetemp"] && moduleAvailable("drivetemp") {
		suggestions = append(suggestions, "drivetemp — SATA drive temperatures directly in hwmon (SMART already covers them on demand)")
		modules = append(modules, "drivetemp")
	}

	// RAPL power counters
	pw := collect.NewPowerCollector()
	info := pw.Sample()
	if !info.Available && len(info.Domains) > 0 {
		needUdevRule = true
		suggestions = append(suggestions, "RAPL power counters are root-only — the udev rule unlocks them (doctor --apply installs it)")
	} else if info.Available {
		fmt.Println("✓ RAPL power counters readable (CPU package power available)")
	}

	// NVIDIA metrics path
	if _, err := exec.LookPath("nvidia-smi"); err != nil {
		if entries, _ := filepath.Glob("/sys/class/drm/card*/device/vendor"); entries != nil {
			for _, v := range entries {
				if b, err := os.ReadFile(v); err == nil && strings.TrimSpace(string(b)) == "0x10de" {
					suggestions = append(suggestions, "an NVIDIA GPU is present but nvidia-smi is missing — metrics fall back to hwmon (nouveau) or read null")
					break
				}
			}
		}
	}

	if len(suggestions) == 0 {
		fmt.Println("✓ Nothing to unlock — full coverage for this hardware.")
		return
	}
	fmt.Println("Available but not enabled:")
	for _, s := range suggestions {
		fmt.Println("  •", s)
	}
	fmt.Println()

	if !apply {
		fmt.Println("Apply everything above (loads modules, persists them, installs the udev rule):")
		fmt.Println("  sudo hyprhwmon doctor --apply")
		return
	}

	if os.Geteuid() != 0 {
		fmt.Println("--apply needs root: sudo hyprhwmon doctor --apply")
		os.Exit(1)
	}

	if len(modules) > 0 {
		for _, m := range modules {
			if err := exec.Command("modprobe", m).Run(); err != nil {
				fmt.Println("  ✗ modprobe", m, "failed:", err)
			} else {
				fmt.Println("  ✓ loaded", m)
			}
		}
		conf := strings.Join(modules, "\n") + "\n"
		if err := os.WriteFile("/etc/modules-load.d/hyprhwmon.conf", []byte(conf), 0o644); err != nil {
			fmt.Println("  ✗ persist failed:", err)
		} else {
			fmt.Println("  ✓ persisted to /etc/modules-load.d/hyprhwmon.conf")
		}
	}

	if needUdevRule {
		if err := os.WriteFile("/etc/udev/rules.d/99-hyprhwmon-powercap.rules", []byte(powercapRule), 0o644); err != nil {
			fmt.Println("  ✗ udev rule install failed:", err)
		} else if err := exec.Command("udevadm", "control", "--reload").Run(); err != nil {
			fmt.Println("  ✗ udev rule reload failed:", err)
		} else if err := exec.Command(
			"udevadm", "trigger", "--action=add", "--settle", "-s", "powercap",
		).Run(); err != nil {
			fmt.Println("  ✗ powercap trigger failed:", err)
		} else if !powercapRuleApplied() {
			fmt.Println("  ✗ udev rule ran, but RAPL counter permissions did not change")
		} else {
			fmt.Println("  ✓ udev rule installed — RAPL power counters unlocked")
		}
	}
	fmt.Println()
	fmt.Println("Done — re-run 'hyprhwmon doctor' to confirm, then restart the daemon:")
	fmt.Println("  systemctl --user restart hyprhwmon.service")
}
