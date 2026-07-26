// hyprhwmon — hardware monitoring daemon + TUI for the Hypr ecosystem.
//
//	hyprhwmon daemon            run the monitoring daemon (unix socket server)
//	hyprhwmon <module> --json   one-shot standalone sample (no daemon needed)
//	hyprhwmon version
//
// Modules: all, cpu, memory, network, disk, mounts, processes, gpu, power, sensors,
// smart, system, hardware.
// Default command (no args) launches the TUI.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/CoastLineSec/hyprhwmon/internal/collect"
	"github.com/CoastLineSec/hyprhwmon/internal/server"
	"github.com/CoastLineSec/hyprhwmon/internal/state"
	"github.com/CoastLineSec/hyprhwmon/internal/tui"
)

func usage() {
	fmt.Fprintf(os.Stderr, `hyprhwmon %s — hardware monitoring for the Hypr ecosystem

Usage:
  hyprhwmon                       launch the TUI (uses the daemon when running)
  hyprhwmon daemon [--socket PATH] [--interval MS]
  hyprhwmon <all|cpu|memory|network|disk|mounts|processes|gpu|power|sensors|system|hardware> [--json] [--sample-ms MS]
  hyprhwmon smart [--json] [--refresh]
  hyprhwmon doctor [--apply]
  hyprhwmon version

The daemon serves live stats over %s (see PROTOCOL.md).
One-shot module commands sample standalone — no daemon required.
`, server.Version, server.SocketPath())
}

func main() {
	if len(os.Args) < 2 {
		// default: the TUI (connects to the daemon, or samples standalone)
		if err := tui.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}

	switch os.Args[1] {
	case "doctor":
		runDoctor(len(os.Args) > 2 && os.Args[2] == "--apply")
	case "tui":
		if err := tui.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
	case "version", "--version", "-v":
		fmt.Println("hyprhwmon", server.Version)
	case "daemon":
		runDaemon(os.Args[2:])
	case "all", "cpu", "memory", "network", "disk", "mounts", "system", "hardware", "processes", "gpu", "sensors", "smart", "power":
		runOneShot(os.Args[1], os.Args[2:])
	case "help", "--help", "-h":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", os.Args[1])
		usage()
		os.Exit(1)
	}
}

func runDaemon(args []string) {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	socket := fs.String("socket", "", "socket path (default $XDG_RUNTIME_DIR/hyprhwmon.sock)")
	interval := fs.Int("interval", collect.DefaultIntervalMs, "default sampling interval in ms")
	fs.Parse(args)

	engine := collect.NewEngine()
	engine.SetInterval(*interval)
	srv := server.New(engine)
	if err := srv.Listen(*socket); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	go engine.Run()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		srv.Close()
		engine.Stop()
	}()

	if err := srv.Serve(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

var moduleMap = map[string][]string{
	"all":       {state.ModCPU, state.ModMemory, state.ModNetwork, state.ModDisk, state.ModDiskMounts, state.ModSystem, state.ModProcesses, state.ModGPU, state.ModPower},
	"cpu":       {state.ModCPU},
	"memory":    {state.ModMemory},
	"network":   {state.ModNetwork},
	"disk":      {state.ModDisk},
	"mounts":    {state.ModDiskMounts},
	"system":    {state.ModSystem},
	"hardware":  {},
	"processes": {state.ModProcesses},
	"gpu":       {state.ModGPU},
	"sensors":   {},
	"smart":     {},
	"power":     {state.ModPower},
}

func runOneShot(module string, args []string) {
	fs := flag.NewFlagSet(module, flag.ExitOnError)
	jsonOut := fs.Bool("json", false, "JSON output")
	sampleMs := fs.Int("sample-ms", 500, "delta sampling window in ms")
	var refresh *bool
	if module == "smart" {
		refresh = fs.Bool("refresh", false, "refresh SMART data before reading")
	}
	fs.Parse(args)

	if module == "hardware" {
		hw := collect.SampleHardware()
		printJSONOrText(*jsonOut, hw, func() {
			fmt.Printf("hostname:     %s\nkernel:       %s\ndistro:       %s\narch:         %s\nmotherboard:  %s\nbios:         %s %s (%s)\n",
				hw.Hostname, hw.Kernel, hw.Distro, hw.Arch, hw.BIOS.Motherboard, hw.BIOS.Vendor, hw.BIOS.Version, hw.BIOS.Date)
		})
		return
	}

	if module == "power" {
		st := collect.OneShot(moduleMap[module], *sampleMs)
		printJSONOrText(*jsonOut, st.Power, func() {
			pw := st.Power
			if pw == nil || !pw.Available {
				hint := "power unavailable"
				if pw != nil && pw.Hint != "" {
					hint = pw.Hint
				}
				fmt.Println(hint)
				return
			}
			for _, d := range pw.Domains {
				marker := " "
				if d.TopLevel {
					marker = "*"
				}
				fmt.Printf("  %s %-14s %7.2f W\n", marker, d.Name, d.Watts)
			}
			fmt.Printf("  CPU package total: %.2f W\n", pw.CPUPackageWatts)
		})
		return
	}

	if module == "smart" {
		rep := collect.SampleSmart(*refresh)
		printJSONOrText(*jsonOut, rep, func() {
			for _, d := range rep.Drives {
				health := "unknown"
				if d.Healthy != nil {
					if *d.Healthy {
						health = "healthy"
					} else {
						health = "FAILING"
					}
				}
				fmt.Printf("%-14s %-28s %-5s %7s  %s\n", d.Device, d.Model, d.Bus, collect.HumanBytes(d.SizeBytes), health)
				line := "  "
				if d.TempC > 0 {
					line += fmt.Sprintf("temp %.0f°C  ", d.TempC)
				}
				if d.PowerOnHours > 0 {
					line += fmt.Sprintf("power-on %dh  ", d.PowerOnHours)
				}
				if d.WearPercent != nil {
					line += fmt.Sprintf("wear %.0f%%  ", *d.WearPercent)
				}
				if d.BadSectors != nil {
					line += fmt.Sprintf("bad-sectors %d  ", *d.BadSectors)
				}
				if d.RefreshError != "" {
					line += "refresh-error:" + d.RefreshError + "  "
				}
				line += "src:" + d.Source
				fmt.Println(line)
			}
		})
		return
	}

	if module == "sensors" {
		rep := collect.SampleSensors()
		printJSONOrText(*jsonOut, rep, func() {
			for _, c := range rep.Chips {
				fmt.Printf("%s (%s)\n", c.Name, c.Hwmon)
				for _, t := range c.Temps {
					fmt.Printf("  temp  %-16s %6.1f°C\n", t.Label, t.Value)
				}
				for _, f := range c.Fans {
					fmt.Printf("  fan   %-16s %6.0f rpm\n", f.Label, f.Value)
				}
				for _, pw := range c.Power {
					fmt.Printf("  power %-16s %6.1f W\n", pw.Label, pw.Value)
				}
				for _, v := range c.Voltages {
					fmt.Printf("  volt  %-16s %6.0f mV\n", v.Label, v.Value)
				}
			}
		})
		return
	}

	if module == "gpu" {
		g := collect.NewGPUCollector()
		gpus := g.FullReport()
		// second pass after a short window so Δenergy-derived power has a baseline
		time.Sleep(time.Duration(*sampleMs) * time.Millisecond)
		gpus = g.FullReport()
		printJSONOrText(*jsonOut, gpus, func() { printGPUText(gpus) })
		return
	}

	st := collect.OneShot(moduleMap[module], *sampleMs)
	printJSONOrText(*jsonOut, st, func() { printStateText(st) })
}

func printJSONOrText(asJSON bool, v interface{}, text func()) {
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.Encode(v)
		return
	}
	text()
}

func printStateText(st state.State) {
	if st.CPU != nil {
		fmt.Printf("CPU   %s (%d cores)  %.1f%%  %.0f°C  %.0f MHz\n",
			st.CPU.Model, st.CPU.Count, st.CPU.Usage, st.CPU.Temperature, st.CPU.Frequency)
	}
	if st.Memory != nil {
		fmt.Printf("MEM   %s / %s  (%.1f%%)   swap %s / %s\n",
			collect.HumanBytes(st.Memory.Used*1024), collect.HumanBytes(st.Memory.Total*1024), st.Memory.UsedPercent,
			collect.HumanBytes((st.Memory.SwapTotal-st.Memory.SwapFree)*1024), collect.HumanBytes(st.Memory.SwapTotal*1024))
	}
	if st.Network != nil {
		fmt.Printf("NET   ↓ %s/s  ↑ %s/s\n",
			collect.HumanBytes(uint64(st.Network.TotalRxRate)), collect.HumanBytes(uint64(st.Network.TotalTxRate)))
		for _, i := range st.Network.Interfaces {
			fmt.Printf("      %-12s ↓ %s/s  ↑ %s/s\n", i.Name, collect.HumanBytes(uint64(i.RxRate)), collect.HumanBytes(uint64(i.TxRate)))
		}
	}
	if st.Disk != nil {
		fmt.Printf("IO    read %s/s  write %s/s\n",
			collect.HumanBytes(uint64(st.Disk.TotalReadRate)), collect.HumanBytes(uint64(st.Disk.TotalWriteRate)))
		for _, d := range st.Disk.Devices {
			fmt.Printf("      %-12s r %s/s  w %s/s\n", d.Name, collect.HumanBytes(uint64(d.ReadRate)), collect.HumanBytes(uint64(d.WriteRate)))
		}
	}
	for _, m := range st.DiskMounts {
		fmt.Printf("FS    %-20s %-8s %6s / %-6s  %-5s avail %s\n", m.Mount, m.FSType, m.Used, m.Size, m.Percent, m.Avail)
	}
	if st.System != nil {
		fmt.Printf("SYS   load %s   procs %d   threads %d   boot %s   up %ds\n",
			st.System.LoadAvg, st.System.Processes, st.System.Threads, st.System.BootTime, st.System.UptimeSec)
	}
}

func printGPUText(gpus []state.GPUInfo) {
	for _, g := range gpus {
		fmt.Printf("%-6s %-9s %-8s %s  [%s @ %s]\n", g.Card, g.Vendor, g.Driver, g.DisplayName, g.PciID, g.PciBus)
		line := "       "
		if g.Temperature > 0 {
			line += fmt.Sprintf("temp %.0f°C  ", g.Temperature)
		}
		if g.MemTemp != nil {
			line += fmt.Sprintf("vram-temp %.0f°C  ", *g.MemTemp)
		}
		if g.BusyPercent != nil {
			line += fmt.Sprintf("busy %.0f%%  ", *g.BusyPercent)
		}
		if g.VRAMUsedMB != nil && g.VRAMTotalMB != nil {
			line += fmt.Sprintf("vram %.0f/%.0fMB  ", *g.VRAMUsedMB, *g.VRAMTotalMB)
		}
		if g.PowerWatts != nil {
			line += fmt.Sprintf("power %.1fW  ", *g.PowerWatts)
		}
		if g.FanRPM != nil {
			line += fmt.Sprintf("fan %.0frpm  ", *g.FanRPM)
		}
		if g.CoreClockMHz != nil {
			line += fmt.Sprintf("core %.0fMHz  ", *g.CoreClockMHz)
		}
		if g.MemClockMHz != nil {
			line += fmt.Sprintf("mem %.0fMHz  ", *g.MemClockMHz)
		}
		if g.VoltageMV != nil {
			line += fmt.Sprintf("%.0fmV", *g.VoltageMV)
		}
		fmt.Println(line)
	}
}
