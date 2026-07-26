// Package tui is hyprhwmon's built-in terminal monitor — four tabs (Dashboard,
// Processes, Sensors, Drives) fed by the same protocol every shell uses. It connects
// to a running daemon when one exists, otherwise it samples in-process.
package tui

import (
	"fmt"
	"sort"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/CoastLineSec/hyprhwmon/internal/client"
	"github.com/CoastLineSec/hyprhwmon/internal/collect"
	"github.com/CoastLineSec/hyprhwmon/internal/server"
	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

const histLen = 60

var (
	styTabActive = lipgloss.NewStyle().Bold(true).Reverse(true).Padding(0, 1)
	styTab       = lipgloss.NewStyle().Faint(true).Padding(0, 1)
	styTitle     = lipgloss.NewStyle().Bold(true)
	styFaint     = lipgloss.NewStyle().Faint(true)
	styWarn      = lipgloss.NewStyle().Foreground(lipgloss.Color("11"))
	styCrit      = lipgloss.NewStyle().Foreground(lipgloss.Color("9")).Bold(true)
	styGood      = lipgloss.NewStyle().Foreground(lipgloss.Color("10"))
	stySel       = lipgloss.NewStyle().Reverse(true)
)

type ring struct {
	buf []float64
}

func (r *ring) push(v float64) {
	r.buf = append(r.buf, v)
	if len(r.buf) > histLen {
		r.buf = r.buf[len(r.buf)-histLen:]
	}
}

var sparkChars = []rune("▁▂▃▄▅▆▇█")

func spark(vals []float64, width int, max float64) string {
	if len(vals) > width {
		vals = vals[len(vals)-width:]
	}
	if max <= 0 {
		for _, v := range vals {
			if v > max {
				max = v
			}
		}
		max *= 1.1
	}
	var b strings.Builder
	for _, v := range vals {
		idx := 0
		if max > 0 {
			idx = int(v / max * float64(len(sparkChars)-1))
		}
		if idx < 0 {
			idx = 0
		}
		if idx >= len(sparkChars) {
			idx = len(sparkChars) - 1
		}
		b.WriteRune(sparkChars[idx])
	}
	return b.String()
}

func bar(pct float64, width int) string {
	if width < 3 {
		width = 3
	}
	fill := int(pct / 100 * float64(width))
	if fill > width {
		fill = width
	}
	if fill < 0 {
		fill = 0
	}
	s := strings.Repeat("█", fill) + strings.Repeat("░", width-fill)
	switch {
	case pct >= 90:
		return styCrit.Render(s)
	case pct >= 70:
		return styWarn.Render(s)
	default:
		return styGood.Render(s)
	}
}

func tempStyle(t float64) lipgloss.Style {
	switch {
	case t >= 85:
		return styCrit
	case t >= 70:
		return styWarn
	default:
		return lipgloss.NewStyle()
	}
}

// ---- messages ----

type stateMsg state.State
type sensorsMsg *state.SensorsReport
type smartMsg *state.SmartReport
type sensorsTick struct{}
type flashMsg string
type flashClear struct{}

type model struct {
	width, height int
	tab           int // 0..3

	mode string // "daemon" | "standalone"
	cl   *client.Client
	eng  *collect.Engine

	st      state.State
	sensors *state.SensorsReport
	smart   *state.SmartReport
	flash   string

	cpuHist, memHist     ring
	netRxHist, netTxHist ring
	diskRHist, diskWHist ring

	// processes tab
	sel       int
	sortBy    string // cpu | memory | pid | name
	search    string
	searching bool
}

// Run starts the TUI; it is the default hyprhwmon command.
func Run() error {
	m := &model{sortBy: "cpu"}

	if cl, err := client.Dial(server.SocketPath(), 2*time.Second); err == nil {
		m.mode = "daemon"
		m.cl = cl
	} else {
		m.mode = "standalone"
		m.eng = collect.NewEngine()
	}

	p := tea.NewProgram(m, tea.WithAltScreen())

	if m.cl != nil {
		setupDaemon(m.cl)
		go func() {
			for st := range m.cl.States {
				p.Send(stateMsg(st))
			}
		}()
	} else {
		m.eng.OnState = func(st state.State) { p.Send(stateMsg(st)) }
		go func() {
			// mirror daemon-mode's immediate first frame: enumerate GPUs, set demand,
			// then push one synchronous warm-up snapshot before the ticker takes over
			mods := append([]string{}, state.AllModules...)
			gpus := watchAllGpuIds(m.eng)
			m.eng.SetDemand(1, mods, gpus)
			p.Send(stateMsg(m.eng.GetState()))
			m.eng.Run()
		}()
	}

	_, err := p.Run()
	if m.cl != nil {
		m.cl.Close()
	}
	if m.eng != nil {
		m.eng.Stop()
	}
	return err
}

func setupDaemon(cl *client.Client) {
	_ = cl.Request("setModules", map[string]interface{}{"modules": state.AllModules}, nil)
	var gpus []state.GPUInfo
	if err := cl.Request("gpu", nil, &gpus); err == nil {
		ids := make([]interface{}, 0, len(gpus))
		for _, g := range gpus {
			ids = append(ids, g.PciID)
		}
		_ = cl.Request("setGpuIds", map[string]interface{}{"pciIds": ids}, nil)
	}
	_ = cl.Request("acquire", nil, nil)
	_ = cl.Subscribe()
}

func watchAllGpuIds(eng *collect.Engine) []string {
	var ids []string
	for _, g := range eng.GPUReport() {
		ids = append(ids, g.PciID)
	}
	return ids
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(m.fetchSensors, tickSensors())
}

func tickSensors() tea.Cmd {
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg { return sensorsTick{} })
}

func (m *model) fetchSensors() tea.Msg {
	if m.cl != nil {
		var rep state.SensorsReport
		if err := m.cl.Request("sensors", nil, &rep); err == nil {
			return sensorsMsg(&rep)
		}
		return nil
	}
	return sensorsMsg(collect.SampleSensors())
}

func (m *model) fetchSmart() tea.Msg {
	if m.cl != nil {
		var rep state.SmartReport
		if err := m.cl.Request("smart", nil, &rep); err == nil {
			return smartMsg(&rep)
		}
		return nil
	}
	return smartMsg(collect.SampleSmart(false))
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case stateMsg:
		m.st = state.State(msg)
		if m.st.CPU != nil {
			m.cpuHist.push(m.st.CPU.Usage)
		}
		if m.st.Memory != nil {
			m.memHist.push(m.st.Memory.UsedPercent)
		}
		if m.st.Network != nil {
			m.netRxHist.push(m.st.Network.TotalRxRate)
			m.netTxHist.push(m.st.Network.TotalTxRate)
		}
		if m.st.Disk != nil {
			m.diskRHist.push(m.st.Disk.TotalReadRate)
			m.diskWHist.push(m.st.Disk.TotalWriteRate)
		}
	case sensorsMsg:
		if msg != nil {
			m.sensors = msg
		}
	case smartMsg:
		if msg != nil {
			m.smart = msg
		}
	case sensorsTick:
		if m.tab == 2 {
			return m, tea.Batch(m.fetchSensors, tickSensors())
		}
		return m, tickSensors()
	case flashMsg:
		m.flash = string(msg)
		return m, tea.Tick(2*time.Second, func(time.Time) tea.Msg { return flashClear{} })
	case flashClear:
		m.flash = ""
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *model) handleKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.searching {
		switch k.String() {
		case "enter", "esc":
			m.searching = false
		case "backspace":
			if len(m.search) > 0 {
				m.search = m.search[:len(m.search)-1]
			}
		default:
			if len(k.String()) == 1 {
				m.search += k.String()
			}
		}
		return m, nil
	}

	switch k.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "1", "2", "3", "4":
		return m, m.selectTab(int(k.String()[0] - '1'))
	case "tab":
		return m, m.selectTab((m.tab + 1) % 4)
	case "shift+tab":
		return m, m.selectTab((m.tab + 3) % 4)
	case "j", "down":
		m.sel++
	case "k", "up":
		if m.sel > 0 {
			m.sel--
		}
	case "g", "home":
		m.sel = 0
	case "s":
		order := []string{"cpu", "memory", "pid", "name"}
		for i, o := range order {
			if o == m.sortBy {
				m.sortBy = order[(i+1)%len(order)]
				break
			}
		}
	case "/":
		if m.tab == 1 {
			m.searching = true
			m.search = ""
		}
	case "x", "X":
		if m.tab == 1 {
			procs := m.visibleProcs()
			if m.sel < len(procs) {
				sig := syscall.SIGTERM
				name := "SIGTERM"
				if k.String() == "X" {
					sig = syscall.SIGKILL
					name = "SIGKILL"
				}
				p := procs[m.sel]
				startedTicks, ok := collect.ProcessStartTicks(p.PID)
				if !ok || p.StartedTicks == 0 || startedTicks != p.StartedTicks {
					return m, func() tea.Msg {
						return flashMsg(fmt.Sprintf("process %d exited or changed", p.PID))
					}
				}
				if err := syscall.Kill(int(p.PID), sig); err != nil {
					return m, func() tea.Msg { return flashMsg(fmt.Sprintf("kill %d: %v", p.PID, err)) }
				}
				return m, func() tea.Msg { return flashMsg(fmt.Sprintf("%s → %s (%d)", name, p.Command, p.PID)) }
			}
		}
	}
	return m, nil
}

func (m *model) selectTab(tab int) tea.Cmd {
	m.tab = tab
	if m.tab == 2 {
		return m.fetchSensors
	}
	if m.tab == 3 && m.smart == nil {
		return m.fetchSmart
	}
	return nil
}

func (m *model) visibleProcs() []state.ProcInfo {
	procs := append([]state.ProcInfo{}, m.st.Processes...)
	if m.search != "" {
		q := strings.ToLower(m.search)
		f := procs[:0]
		for _, p := range procs {
			if strings.Contains(strings.ToLower(p.Command), q) ||
				strings.Contains(strings.ToLower(p.FullCommand), q) ||
				strings.Contains(fmt.Sprint(p.PID), q) {
				f = append(f, p)
			}
		}
		procs = f
	}
	switch m.sortBy {
	case "memory":
		sort.SliceStable(procs, func(a, b int) bool { return procs[a].MemoryKB > procs[b].MemoryKB })
	case "pid":
		sort.SliceStable(procs, func(a, b int) bool { return procs[a].PID < procs[b].PID })
	case "name":
		sort.SliceStable(procs, func(a, b int) bool { return procs[a].Command < procs[b].Command })
	default: // cpu — engine order already, but keep stable after filtering
		sort.SliceStable(procs, func(a, b int) bool { return procs[a].CPU > procs[b].CPU })
	}
	return procs
}

// ---- views ----

func (m *model) View() string {
	if m.width == 0 {
		return "starting…"
	}
	var body string
	switch m.tab {
	case 0:
		body = m.viewDashboard()
	case 1:
		body = m.viewProcesses()
	case 2:
		body = m.viewSensors()
	case 3:
		body = m.viewDrives()
	}
	header := m.viewHeader()
	footer := m.viewFooter()

	bodyH := m.height - lipgloss.Height(header) - lipgloss.Height(footer)
	if bodyH < 0 {
		bodyH = 0
	}
	lines := strings.Split(body, "\n")
	if len(lines) > bodyH {
		lines = lines[:bodyH]
	}
	for len(lines) < bodyH {
		lines = append(lines, "")
	}
	return header + "\n" + strings.Join(lines, "\n") + "\n" + footer
}

func (m *model) viewHeader() string {
	names := []string{"1 Dashboard", "2 Processes", "3 Sensors", "4 Drives"}
	var tabs []string
	for i, n := range names {
		if i == m.tab {
			tabs = append(tabs, styTabActive.Render(n))
		} else {
			tabs = append(tabs, styTab.Render(n))
		}
	}
	right := styFaint.Render(fmt.Sprintf("hyprhwmon %s · %s", server.Version, m.mode))
	left := strings.Join(tabs, " ")
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		gap = 1
	}
	return left + strings.Repeat(" ", gap) + right
}

func (m *model) viewFooter() string {
	keys := "q quit · 1-4/tab tabs"
	switch m.tab {
	case 1:
		keys = "q quit · j/k move · s sort(" + m.sortBy + ") · / search · x term · X kill"
		if m.searching {
			keys = "search: " + m.search + "▌  (enter/esc done)"
		} else if m.search != "" {
			keys += " · filter:" + m.search
		}
	}
	if m.flash != "" {
		keys = m.flash + "   " + keys
	}
	return styFaint.Render(keys)
}

func rateStr(v float64) string { return collect.HumanBytes(uint64(v)) + "/s" }

func (m *model) viewDashboard() string {
	var b strings.Builder
	w := m.width
	sparkW := w - 44
	if sparkW < 10 {
		sparkW = 10
	}

	if c := m.st.CPU; c != nil {
		b.WriteString(styTitle.Render("CPU ") + fmt.Sprintf(" %s · %d cores · %.0f MHz · ", c.Model, c.Count, c.Frequency) +
			tempStyle(c.Temperature).Render(fmt.Sprintf("%.0f°C", c.Temperature)) + "\n")
		b.WriteString(fmt.Sprintf(" %5.1f%% %s %s\n", c.Usage, bar(c.Usage, 24), styFaint.Render(spark(m.cpuHist.buf, sparkW, 100))))
		// per-core mini rows, 8 per line
		for i := 0; i < len(c.CoreUsage); i += 8 {
			var row strings.Builder
			for j := i; j < i+8 && j < len(c.CoreUsage); j++ {
				row.WriteString(fmt.Sprintf(" %2d %s", j, bar(c.CoreUsage[j], 6)))
			}
			b.WriteString(styFaint.Render(row.String()) + "\n")
		}
	}
	if mem := m.st.Memory; mem != nil {
		b.WriteString("\n" + styTitle.Render("MEM ") + fmt.Sprintf(" %s / %s",
			collect.HumanBytes(mem.Used*1024), collect.HumanBytes(mem.Total*1024)) + "\n")
		b.WriteString(fmt.Sprintf(" %5.1f%% %s %s\n", mem.UsedPercent, bar(mem.UsedPercent, 24), styFaint.Render(spark(m.memHist.buf, sparkW, 100))))
		if mem.SwapTotal > 0 {
			swapUsed := mem.SwapTotal - mem.SwapFree
			pct := float64(swapUsed) / float64(mem.SwapTotal) * 100
			b.WriteString(fmt.Sprintf(" swap %4.1f%% %s %s / %s\n", pct, bar(pct, 17),
				collect.HumanBytes(swapUsed*1024), collect.HumanBytes(mem.SwapTotal*1024)))
		}
	}
	if n := m.st.Network; n != nil {
		b.WriteString("\n" + styTitle.Render("NET ") + fmt.Sprintf(" ↓ %-12s ↑ %-12s", rateStr(n.TotalRxRate), rateStr(n.TotalTxRate)) + "\n")
		b.WriteString(" ↓ " + styFaint.Render(spark(m.netRxHist.buf, sparkW, 0)) + "\n")
		b.WriteString(" ↑ " + styFaint.Render(spark(m.netTxHist.buf, sparkW, 0)) + "\n")
	}
	if d := m.st.Disk; d != nil {
		b.WriteString("\n" + styTitle.Render("I/O ") + fmt.Sprintf(" read %-12s write %-12s", rateStr(d.TotalReadRate), rateStr(d.TotalWriteRate)) + "\n")
		b.WriteString(" r " + styFaint.Render(spark(m.diskRHist.buf, sparkW, 0)) + "\n")
		b.WriteString(" w " + styFaint.Render(spark(m.diskWHist.buf, sparkW, 0)) + "\n")
	}
	if len(m.st.GPUs) > 0 {
		b.WriteString("\n" + styTitle.Render("GPU") + "\n")
		for _, g := range m.st.GPUs {
			line := fmt.Sprintf(" %-28s %-7s ", g.DisplayName, g.Driver)
			if g.Temperature > 0 {
				line += tempStyle(g.Temperature).Render(fmt.Sprintf("%3.0f°C ", g.Temperature))
			}
			if g.MemTemp != nil {
				line += styFaint.Render(fmt.Sprintf("vram %3.0f°C ", *g.MemTemp))
			}
			if g.BusyPercent != nil {
				line += fmt.Sprintf("busy %3.0f%% ", *g.BusyPercent)
			}
			if g.VRAMUsedMB != nil && g.VRAMTotalMB != nil {
				line += fmt.Sprintf("vram %5.0f/%.0fMB ", *g.VRAMUsedMB, *g.VRAMTotalMB)
			}
			if g.PowerWatts != nil {
				line += fmt.Sprintf("%5.1fW ", *g.PowerWatts)
			}
			if g.FanRPM != nil && *g.FanRPM > 0 {
				line += fmt.Sprintf("%4.0frpm ", *g.FanRPM)
			}
			if g.CoreClockMHz != nil {
				line += styFaint.Render(fmt.Sprintf("%4.0fMHz", *g.CoreClockMHz))
			}
			b.WriteString(line + "\n")
		}
	}
	if pw := m.st.Power; pw != nil {
		if pw.Available {
			line := fmt.Sprintf("\n%s  cpu %.1fW", styTitle.Render("PWR"), pw.CPUPackageWatts)
			for _, g := range m.st.GPUs {
				if g.PowerWatts != nil {
					line += fmt.Sprintf(" · %s %.1fW", g.DisplayName, *g.PowerWatts)
				}
			}
			line += styFaint.Render(fmt.Sprintf("  (components ≈ %.1fW)", pw.ComponentTotalWatts))
			b.WriteString(line + "\n")
		} else if pw.Hint != "" {
			b.WriteString("\n" + styFaint.Render("PWR  "+pw.Hint) + "\n")
		}
	}
	if s := m.st.System; s != nil {
		b.WriteString("\n" + styFaint.Render(fmt.Sprintf(" load %s · %d procs · %d threads · up %s",
			s.LoadAvg, s.Processes, s.Threads, humanDur(s.UptimeSec))) + "\n")
	}
	return b.String()
}

func humanDur(sec int64) string {
	d := sec / 86400
	h := (sec % 86400) / 3600
	mi := (sec % 3600) / 60
	if d > 0 {
		return fmt.Sprintf("%dd %dh %dm", d, h, mi)
	}
	if h > 0 {
		return fmt.Sprintf("%dh %dm", h, mi)
	}
	return fmt.Sprintf("%dm", mi)
}

func (m *model) viewProcesses() string {
	procs := m.visibleProcs()
	maxRows := m.height - 5
	if maxRows < 3 {
		maxRows = 3
	}
	if m.sel >= len(procs) && len(procs) > 0 {
		m.sel = len(procs) - 1
	}
	// keep selection visible
	start := 0
	if m.sel >= maxRows {
		start = m.sel - maxRows + 1
	}

	var b strings.Builder
	b.WriteString(styTitle.Render(fmt.Sprintf(" %-8s %-6s %6s %10s  %-24s %s", "PID", "USER", "CPU%", "MEM", "NAME", "COMMAND")) + "\n")
	for i := start; i < len(procs) && i < start+maxRows; i++ {
		p := procs[i]
		row := fmt.Sprintf(" %-8d %-6.6s %5.1f%% %9s  %-24.24s %.60s",
			p.PID, p.Username, p.CPU, collect.HumanBytes(p.MemoryKB*1024), p.Command, p.FullCommand)
		if i == m.sel {
			row = stySel.Render(row)
		}
		b.WriteString(row + "\n")
	}
	if len(procs) == 0 {
		b.WriteString(styFaint.Render("  (no processes match)") + "\n")
	}
	return b.String()
}

func (m *model) viewSensors() string {
	if m.sensors == nil {
		return styFaint.Render(" reading sensors…")
	}
	var b strings.Builder
	for _, c := range m.sensors.Chips {
		b.WriteString(styTitle.Render(" "+c.Name) + styFaint.Render(" ("+c.Hwmon+")") + "\n")
		for _, t := range c.Temps {
			b.WriteString(fmt.Sprintf("   %-20s %s", t.Label, tempStyle(t.Value).Render(fmt.Sprintf("%6.1f°C", t.Value))))
			if t.Crit > 0 {
				b.WriteString(styFaint.Render(fmt.Sprintf("  (crit %.0f°C)", t.Crit)))
			}
			b.WriteString("\n")
		}
		for _, f := range c.Fans {
			b.WriteString(fmt.Sprintf("   %-20s %6.0f rpm\n", f.Label, f.Value))
		}
		for _, p := range c.Power {
			b.WriteString(fmt.Sprintf("   %-20s %6.1f W\n", p.Label, p.Value))
		}
		for _, v := range c.Voltages {
			b.WriteString(fmt.Sprintf("   %-20s %6.0f mV\n", v.Label, v.Value))
		}
	}
	return b.String()
}

func (m *model) viewDrives() string {
	var b strings.Builder
	b.WriteString(styTitle.Render(fmt.Sprintf(" %-22s %-8s %8s %8s %8s  %5s", "MOUNT", "FS", "SIZE", "USED", "AVAIL", "USE")) + "\n")
	for _, mt := range m.st.DiskMounts {
		pct := 0.0
		if mt.SizeBytes > 0 {
			pct = float64(mt.UsedBytes) / float64(mt.SizeBytes) * 100
		}
		row := fmt.Sprintf(" %-22.22s %-8s %8s %8s %8s  %5s %s",
			mt.Mount, mt.FSType, mt.Size, mt.Used, mt.Avail, mt.Percent, bar(pct, 14))
		b.WriteString(row + "\n")
	}
	if len(m.st.DiskMounts) == 0 {
		b.WriteString(styFaint.Render("  (mounts appear once the diskmounts module ticks)") + "\n")
	}
	if d := m.st.Disk; d != nil {
		b.WriteString("\n" + styTitle.Render(" I/O") + "\n")
		for _, dev := range d.Devices {
			b.WriteString(fmt.Sprintf("   %-12s read %-12s write %-12s\n", dev.Name, rateStr(dev.ReadRate), rateStr(dev.WriteRate)))
		}
	}
	b.WriteString("\n" + styTitle.Render(" DRIVE HEALTH (SMART)") + "\n")
	if m.smart == nil {
		b.WriteString(styFaint.Render("   reading…") + "\n")
	} else {
		for _, d := range m.smart.Drives {
			health := styFaint.Render("unknown")
			if d.Healthy != nil {
				if *d.Healthy {
					health = styGood.Render("healthy")
				} else {
					health = styCrit.Render("FAILING")
				}
			}
			row := fmt.Sprintf("   %-12s %-26.26s %7s  ", d.Device, d.Model, collect.HumanBytes(d.SizeBytes))
			if d.TempC > 0 {
				row += tempStyle(d.TempC).Render(fmt.Sprintf("%3.0f°C", d.TempC)) + "  "
			} else {
				row += "   —   "
			}
			if d.PowerOnHours > 0 {
				row += fmt.Sprintf("%6dh  ", d.PowerOnHours)
			} else {
				row += "      —  "
			}
			if d.WearPercent != nil {
				row += fmt.Sprintf("wear %2.0f%%  ", *d.WearPercent)
			} else if d.BadSectors != nil {
				row += fmt.Sprintf("bad %d  ", *d.BadSectors)
			}
			b.WriteString(row + health + "\n")
		}
	}
	return b.String()
}
