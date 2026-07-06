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

	"github.com/CoastLineSec/hyprhwmon/internal/collect"
	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

const ProtocolVersion = 1

var Version = "0.1.0"

// Capabilities lists what this build implements (grows in P2/P4).
var Capabilities = []string{
	"cpu", "memory", "network", "disk", "diskmounts", "processes", "system", "hardware", "gpu", "power", "sensors", "smart", "subscribe",
}

type request struct {
	ID     int64                  `json:"id"`
	Method string                 `json:"method"`
	Params map[string]interface{} `json:"params"`
}

type conn struct {
	c    net.Conn
	mu   sync.Mutex // guards writes
	enc  *json.Encoder
	dead bool

	acquired bool
	modules  []string
	gpuIds   []string
	subID    *int64
}

func (c *conn) send(v interface{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dead {
		return
	}
	if err := c.enc.Encode(v); err != nil {
		c.dead = true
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
	s.path = path
	if _, err := os.Stat(path); err == nil {
		// live instance check
		if c, err := net.Dial("unix", path); err == nil {
			c.Close()
			return fmt.Errorf("hyprhwmon already running on %s", path)
		}
		_ = os.Remove(path)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	s.ln = ln
	return nil
}

func (s *Server) Close() {
	if s.ln != nil {
		s.ln.Close()
	}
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
	c := &conn{c: nc, enc: json.NewEncoder(nc)}
	s.mu.Lock()
	s.conns[c] = struct{}{}
	s.mu.Unlock()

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

	// disconnect: drop the connection's demand contributions
	nc.Close()
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
	s.recomputeDemand()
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
		c.acquired = true
		s.recomputeDemand()
		c.respond(req.ID, "ok")
	case "release":
		c.acquired = false
		s.recomputeDemand()
		c.respond(req.ID, "ok")
	case "setModules":
		c.modules = validModules(paramStrings(req.Params, "modules"))
		s.recomputeDemand()
		c.respond(req.ID, "ok")
	case "setGpuIds":
		c.gpuIds = paramStrings(req.Params, "pciIds")
		s.recomputeDemand()
		c.respond(req.ID, "ok")
	case "setInterval":
		ms := collect.DefaultIntervalMs
		if v, ok := req.Params["ms"].(float64); ok {
			ms = int(v)
		}
		c.respond(req.ID, s.engine.SetInterval(ms))
	case "subscribe":
		id := req.ID
		c.subID = &id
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
	case "ping":
		c.respond(req.ID, "pong")
	default:
		c.respondErr(req.ID, "unknown method: "+req.Method)
	}
}

// recomputeDemand pushes the union of all connections' demand into the engine.
func (s *Server) recomputeDemand() {
	s.mu.Lock()
	acquired := 0
	modSet := map[string]bool{}
	gpuSet := map[string]bool{}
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
	}
	s.mu.Unlock()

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
	s.engine.SetDemand(acquired, mods, gpus)
}

// broadcast pushes a snapshot to every subscribed connection.
func (s *Server) broadcast(st state.State) {
	s.mu.Lock()
	targets := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		if c.subID != nil {
			targets = append(targets, c)
		}
	}
	s.mu.Unlock()
	for _, c := range targets {
		c.send(map[string]interface{}{"id": *c.subID, "result": st})
	}
}
