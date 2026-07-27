// Package server implements hyprhwmon's unix-socket protocol (see PROTOCOL.md):
// newline-delimited JSON, a hello line on connect, request/response by id, and a
// subscribe stream that pushes each sampled State. Demand (acquire + module set +
// GPU ids) is tracked per connection and auto-released on disconnect; the engine
// runs the union.
package server

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/CoastLineSec/hyprhwmon/internal/collect"
	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

const ProtocolVersion = 2

var Version = "0.2.0"

// Capabilities lists what this build implements (grows in P2/P4).
var Capabilities = []string{
	"cpu", "memory", "network", "disk", "diskmounts", "processes", "system", "hardware", "gpu", "power", "sensors", "smart", "subscribe", "proctopn", "logging",
}

// logModules is the fixed set sampled while logging keeps the engine awake with no other
// demand. The recorder trims and redacts the process table before writing it.
var logModules = []string{"cpu", "memory", "network", "disk", "diskmounts", "processes", "system", "gpu", "power"}

type request struct {
	ID     int64                  `json:"id"`
	Method string                 `json:"method"`
	Params map[string]interface{} `json:"params"`
}

type conn struct {
	c net.Conn

	out       chan interface{}
	stateWake chan struct{}
	done      chan struct{}
	closeOnce sync.Once

	stateMu     sync.Mutex
	latestState interface{}

	// Demand and subscription fields are owned by Server.mu.
	acquired bool
	modules  []string
	gpuIds   []string
	procTopN *int // nil = default; 0 = all
	subID    *int64
}

const (
	connQueueSize    = 32
	connWriteTimeout = 5 * time.Second
)

func newConn(nc net.Conn) *conn {
	return &conn{
		c:         nc,
		out:       make(chan interface{}, connQueueSize),
		stateWake: make(chan struct{}, 1),
		done:      make(chan struct{}),
	}
}

func (c *conn) close() {
	c.closeOnce.Do(func() {
		close(c.done)
		_ = c.c.Close()
	})
}

func (c *conn) writeLoop() {
	enc := json.NewEncoder(c.c)
	for {
		var v interface{}
		select {
		case <-c.done:
			return
		case v = <-c.out:
		case <-c.stateWake:
			c.stateMu.Lock()
			v = c.latestState
			c.latestState = nil
			c.stateMu.Unlock()
		}
		if v == nil {
			continue
		}
		if err := c.c.SetWriteDeadline(time.Now().Add(connWriteTimeout)); err != nil {
			c.close()
			return
		}
		if err := enc.Encode(v); err != nil {
			c.close()
			return
		}
	}
}

func (c *conn) send(v interface{}) {
	select {
	case c.out <- v:
	case <-c.done:
	}
}

// sendState replaces any queued state with the newest snapshot and never blocks the
// engine callback on client I/O.
func (c *conn) sendState(v interface{}) {
	select {
	case <-c.done:
		return
	default:
	}

	c.stateMu.Lock()
	c.latestState = v
	c.stateMu.Unlock()
	select {
	case c.stateWake <- struct{}{}:
	default:
	}
}

func (c *conn) respond(id int64, result interface{}) {
	c.send(map[string]interface{}{"id": id, "result": result})
}

func (c *conn) respondErr(id int64, msg string) {
	c.send(map[string]interface{}{"id": id, "error": msg})
}

type Server struct {
	engine *collect.Engine
	ln     net.Listener
	path   string

	mu    sync.Mutex
	conns map[*conn]struct{}

	demandMu sync.Mutex
	rec      recorder
}

type engineDemand struct {
	acquired int
	modules  []string
	gpuIDs   []string
	procTopN int
}

func SocketPath() string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "hyprhwmon.sock")
}

func New(engine *collect.Engine) *Server {
	s := &Server{engine: engine, conns: map[*conn]struct{}{}}
	engine.OnState = s.broadcast
	return s
}

// Listen binds the socket, handling stale files from crashed instances.
func (s *Server) Listen(path string) error {
	if path == "" {
		path = SocketPath()
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("refusing to replace non-socket path %s", path)
		}
		// live instance check
		if c, err := net.Dial("unix", path); err == nil {
			c.Close()
			return fmt.Errorf("hyprhwmon already running on %s", path)
		}
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("remove stale socket: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect socket path: %w", err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(path)
		return fmt.Errorf("secure socket permissions: %w", err)
	}
	s.path = path
	s.ln = ln
	return nil
}

func (s *Server) Close() {
	if s.ln != nil {
		_ = s.ln.Close()
	}
	s.mu.Lock()
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		c.close()
	}
	s.rec.close()
	if s.path != "" {
		_ = os.Remove(s.path)
	}
}

func (s *Server) Serve() error {
	log.Printf("hyprhwmon %s listening on %s", Version, s.path)
	for {
		nc, err := s.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go s.handle(nc)
	}
}

func (s *Server) handle(nc net.Conn) {
	c := newConn(nc)
	s.mu.Lock()
	s.conns[c] = struct{}{}
	s.mu.Unlock()
	go c.writeLoop()
	defer func() {
		c.close()
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
		s.recomputeDemand()
	}()

	// hello line — lets clients learn version/capabilities and detect readiness
	c.send(map[string]interface{}{"hyprhwmon": map[string]interface{}{
		"version": Version, "protocol": ProtocolVersion, "capabilities": Capabilities,
	}})

	sc := bufio.NewScanner(nc)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			c.respondErr(0, "invalid json: "+err.Error())
			continue
		}
		s.dispatch(c, req)
	}
}

func paramStrings(p map[string]interface{}, key string) []string {
	v, ok := p[key]
	if !ok {
		return nil
	}
	arr, ok := v.([]interface{})
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, it := range arr {
		if s, ok := it.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func validModules(in []string) []string {
	valid := map[string]bool{}
	for _, m := range state.AllModules {
		valid[m] = true
	}
	out := in[:0]
	for _, m := range in {
		if valid[m] {
			out = append(out, m)
		}
	}
	return out
}

func (s *Server) dispatch(c *conn, req request) {
	switch req.Method {
	case "getState":
		c.respond(req.ID, s.engine.GetState())
	case "hardware":
		c.respond(req.ID, s.engine.Hardware())
	case "acquire":
		s.mu.Lock()
		c.acquired = true
		s.mu.Unlock()
		s.recomputeDemand()
		c.respond(req.ID, "ok")
	case "release":
		s.mu.Lock()
		c.acquired = false
		s.mu.Unlock()
		s.recomputeDemand()
		c.respond(req.ID, "ok")
	case "setModules":
		modules := validModules(paramStrings(req.Params, "modules"))
		s.mu.Lock()
		c.modules = modules
		s.mu.Unlock()
		s.recomputeDemand()
		c.respond(req.ID, "ok")
	case "setGpuIds":
		gpuIDs := paramStrings(req.Params, "pciIds")
		s.mu.Lock()
		c.gpuIds = gpuIDs
		s.mu.Unlock()
		s.recomputeDemand()
		c.respond(req.ID, "ok")
	case "setInterval":
		ms := collect.DefaultIntervalMs
		if v, ok := req.Params["ms"].(float64); ok {
			ms = int(v)
		}
		c.respond(req.ID, s.engine.SetInterval(ms))
	case "setProcTopN":
		n := collect.DefaultProcTopN
		if v, ok := req.Params["n"].(float64); ok {
			n = int(v)
		}
		if n < 0 {
			n = 0
		}
		s.mu.Lock()
		c.procTopN = &n
		s.mu.Unlock()
		s.recomputeDemand()
		c.respond(req.ID, n)
	case "subscribe":
		id := req.ID
		s.mu.Lock()
		c.subID = &id
		s.mu.Unlock()
		// push the latest snapshot immediately so clients render without waiting a tick
		st := s.engine.GetState()
		c.send(map[string]interface{}{"id": id, "result": st})
	case "gpu":
		c.respond(req.ID, s.engine.GPUReport())
	case "sensors":
		c.respond(req.ID, collect.SampleSensors())
	case "smart":
		refresh := false
		if v, ok := req.Params["refresh"].(bool); ok {
			refresh = v
		}
		c.respond(req.ID, collect.SampleSmart(refresh))
	case "setLogging":
		// {"enabled": bool} toggles; without the param this is a pure status query
		if v, ok := req.Params["enabled"].(bool); ok {
			s.rec.setEnabled(v)
			log.Printf("logging %v (dir %s)", v, logDir())
			s.recomputeDemand()
		}
		c.respond(req.ID, s.rec.status())
	case "ping":
		c.respond(req.ID, "pong")
	default:
		c.respondErr(req.ID, "unknown method: "+req.Method)
	}
}

func (s *Server) snapshotDemand(logging bool) engineDemand {
	s.mu.Lock()
	defer s.mu.Unlock()

	acquired := 0
	modSet := map[string]bool{}
	gpuSet := map[string]bool{}
	topN := -1 // unset → default; the most demanding acquired connection wins (0 = all)
	for c := range s.conns {
		if !c.acquired {
			continue
		}
		acquired++
		for _, m := range c.modules {
			modSet[m] = true
		}
		for _, g := range c.gpuIds {
			gpuSet[g] = true
		}
		if c.procTopN != nil {
			n := *c.procTopN
			if n == 0 {
				topN = 0
			} else if topN != 0 && n > topN {
				topN = n
			}
		}
	}

	if logging {
		acquired++
		for _, m := range logModules {
			modSet[m] = true
		}
		gpuSet[collect.AllGPUDevices] = true
	}

	if topN < 0 {
		topN = collect.DefaultProcTopN
	}

	mods := make([]string, 0, len(modSet))
	for m := range modSet {
		mods = append(mods, m)
	}
	sort.Strings(mods)
	gpus := make([]string, 0, len(gpuSet))
	for g := range gpuSet {
		gpus = append(gpus, g)
	}
	sort.Strings(gpus)
	return engineDemand{
		acquired: acquired,
		modules:  mods,
		gpuIDs:   gpus,
		procTopN: topN,
	}
}

// recomputeDemand pushes the union of all connections' demand into the engine.
func (s *Server) recomputeDemand() {
	s.demandMu.Lock()
	defer s.demandMu.Unlock()

	demand := s.snapshotDemand(s.rec.isEnabled())
	s.engine.SetProcTopN(demand.procTopN)
	s.engine.SetDemand(demand.acquired, demand.modules, demand.gpuIDs)
}

// broadcast pushes a snapshot to every subscribed connection (and feeds the recorder).
func (s *Server) broadcast(st state.State) {
	s.rec.maybeWrite(st)
	type target struct {
		conn *conn
		id   int64
	}
	s.mu.Lock()
	targets := make([]target, 0, len(s.conns))
	for c := range s.conns {
		if c.subID != nil {
			targets = append(targets, target{conn: c, id: *c.subID})
		}
	}
	s.mu.Unlock()
	for _, target := range targets {
		target.conn.sendState(map[string]interface{}{"id": target.id, "result": st})
	}
}
