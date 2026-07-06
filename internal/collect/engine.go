package collect

import (
	"sync"
	"time"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// Engine owns the collectors and the sampling loop. Demand (how many clients want ticks,
// which modules, which GPUs) is pushed in by the server; the engine idles completely at
// zero demand. Delta state lives in the collectors and is reset after idle gaps so the
// first sample after a wake reads 0 rates (documented warm-up semantics).

type Engine struct {
	mu sync.Mutex

	cpu  *CPUCollector
	net  *NetworkCollector
	disk *DiskIOCollector
	proc *ProcCollector
	gpu  *GPUCollector
	pwr  *PowerCollector

	hardware *state.HardwareInfo

	modules    map[string]bool
	gpuIds     []string
	intervalMs int

	acquired   int
	seq        int64
	tickCount  int64
	lastSample time.Time
	lastState  *state.State

	mountsCache []state.MountInfo

	wake chan struct{}
	stop chan struct{}

	// OnState is invoked (outside the engine lock) with each fresh snapshot.
	OnState func(state.State)
}

const (
	DefaultIntervalMs = 3000
	MinIntervalMs     = 500
	MaxIntervalMs     = 60000
	mountsEveryNTicks = 10
)

func NewEngine() *Engine {
	return &Engine{
		cpu:        NewCPUCollector(),
		net:        NewNetworkCollector(),
		disk:       NewDiskIOCollector(),
		proc:       NewProcCollector(),
		gpu:        NewGPUCollector(),
		pwr:        NewPowerCollector(),
		modules:    map[string]bool{},
		intervalMs: DefaultIntervalMs,
		wake:       make(chan struct{}, 1),
		stop:       make(chan struct{}),
	}
}

func (e *Engine) poke() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// SetDemand replaces the whole demand picture in one call (server recomputes the union
// across connections on every change).
func (e *Engine) SetDemand(acquired int, modules []string, gpuIds []string) {
	e.mu.Lock()
	e.acquired = acquired
	e.modules = map[string]bool{}
	for _, m := range modules {
		e.modules[m] = true
	}
	e.gpuIds = append([]string(nil), gpuIds...)
	e.mu.Unlock()
	e.poke()
}

func (e *Engine) SetInterval(ms int) int {
	if ms < MinIntervalMs {
		ms = MinIntervalMs
	}
	if ms > MaxIntervalMs {
		ms = MaxIntervalMs
	}
	e.mu.Lock()
	e.intervalMs = ms
	e.mu.Unlock()
	e.poke()
	return ms
}

// Hardware returns the cached static hardware identity.
func (e *Engine) Hardware() *state.HardwareInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.hardware == nil {
		e.hardware = SampleHardware()
	}
	return e.hardware
}

// GetState returns the latest snapshot, sampling synchronously if none exists yet.
func (e *Engine) GetState() state.State {
	e.mu.Lock()
	if e.lastState == nil {
		st := e.sampleLocked()
		e.mu.Unlock()
		return st
	}
	st := *e.lastState
	e.mu.Unlock()
	return st
}

func (e *Engine) Stop() { close(e.stop) }

// Run is the sampler loop; start it in a goroutine.
func (e *Engine) Run() {
	for {
		e.mu.Lock()
		active := e.acquired > 0 && len(e.modules) > 0
		interval := time.Duration(e.intervalMs) * time.Millisecond
		e.mu.Unlock()

		if !active {
			select {
			case <-e.stop:
				return
			case <-e.wake:
				continue
			}
		}

		e.mu.Lock()
		st := e.sampleLocked()
		cb := e.OnState
		e.mu.Unlock()
		if cb != nil {
			cb(st)
		}

		select {
		case <-e.stop:
			return
		case <-time.After(interval):
		case <-e.wake:
			// demand/interval changed — loop re-evaluates immediately
		}
	}
}

// sampleLocked runs one collection pass. Caller holds e.mu.
func (e *Engine) sampleLocked() state.State {
	now := time.Now()

	// Idle-gap warm-up: stale delta baselines produce garbage averages, so reset them.
	if !e.lastSample.IsZero() {
		gap := now.Sub(e.lastSample)
		if gap > 3*time.Duration(e.intervalMs)*time.Millisecond {
			e.cpu.Reset()
			e.net.Reset()
			e.disk.Reset()
			e.proc.Reset()
			e.pwr.Reset()
		}
	}
	e.lastSample = now
	e.seq++
	e.tickCount++

	mods := make([]string, 0, len(e.modules))
	for m := range e.modules {
		mods = append(mods, m)
	}

	st := state.State{
		Seq:        e.seq,
		TsMs:       now.UnixMilli(),
		IntervalMs: e.intervalMs,
		Modules:    mods,
	}

	if e.modules[state.ModCPU] {
		st.CPU = e.cpu.Sample()
	}
	if e.modules[state.ModMemory] {
		st.Memory = SampleMemory()
	}
	if e.modules[state.ModNetwork] {
		st.Network = e.net.Sample()
	}
	if e.modules[state.ModDisk] {
		st.Disk = e.disk.Sample()
	}
	if e.modules[state.ModDiskMounts] {
		// statfs can touch slow media — refresh every Nth tick, reuse the cache between
		if e.mountsCache == nil || e.tickCount%mountsEveryNTicks == 1 {
			e.mountsCache = SampleMounts()
		}
		st.DiskMounts = e.mountsCache
	}
	if e.modules[state.ModSystem] {
		st.System = SampleSystem()
	}
	if e.modules[state.ModProcesses] {
		memTotal := uint64(0)
		if st.Memory != nil {
			memTotal = st.Memory.Total
		} else if m := SampleMemory(); m != nil {
			memTotal = m.Total
		}
		st.Processes = e.proc.Sample(memTotal)
	}
	if e.modules[state.ModGPU] {
		st.GPUs = e.gpu.SampleTick(e.gpuIds)
	}
	if e.modules[state.ModPower] {
		st.Power = e.pwr.Sample()
		if st.Power != nil {
			total := st.Power.CPUPackageWatts
			for _, g := range st.GPUs {
				if g.PowerWatts != nil {
					total += *g.PowerWatts
				}
			}
			st.Power.ComponentTotalWatts = total
		}
	}
	if e.hardware == nil {
		e.hardware = SampleHardware()
	}
	st.Hardware = e.hardware

	e.lastState = &st
	return st
}

// GPUReport serves the on-demand `gpu` request: full fields for every card.
func (e *Engine) GPUReport() []state.GPUInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.gpu.FullReport()
}

// OneShot performs a standalone two-pass sample (for the CLI): warm-up, wait, real sample.
func OneShot(modules []string, sampleMs int) state.State {
	e := NewEngine()
	e.SetDemand(1, modules, nil)
	e.mu.Lock()
	e.sampleLocked() // warm-up pass (rates 0)
	e.mu.Unlock()
	time.Sleep(time.Duration(sampleMs) * time.Millisecond)
	e.mu.Lock()
	st := e.sampleLocked()
	e.mu.Unlock()
	return st
}
