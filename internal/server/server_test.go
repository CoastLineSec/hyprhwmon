package server

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/CoastLineSec/hyprhwmon/internal/collect"
	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

func TestListenCreatesPrivateSocket(t *testing.T) {
	engine := collect.NewEngine()
	srv := New(engine)
	path := filepath.Join(t.TempDir(), "hyprhwmon.sock")
	if err := srv.Listen(path); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("socket mode=%#o, want 0600", got)
	}
}

func TestListenRefusesToReplaceNonSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "important.txt")
	const contents = "keep me"
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := New(collect.NewEngine())
	defer srv.Close()
	if err := srv.Listen(path); err == nil {
		t.Fatal("Listen unexpectedly replaced a regular file")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("regular file was removed: %v", err)
	}
	if string(got) != contents {
		t.Fatalf("regular file contents changed: %q", got)
	}
}

func TestSendStateCoalescesWithoutBlocking(t *testing.T) {
	serverSide, clientSide := net.Pipe()
	defer clientSide.Close()
	c := newConn(serverSide)
	defer c.close()

	done := make(chan struct{})
	go func() {
		for i := range 10000 {
			c.sendState(i)
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("state delivery blocked without a socket reader")
	}

	c.stateMu.Lock()
	latest := c.latestState
	c.stateMu.Unlock()
	if latest != 9999 {
		t.Fatalf("latest coalesced state=%v, want 9999", latest)
	}
}

func TestLoggingDemandIncludesAllGPUs(t *testing.T) {
	srv := New(collect.NewEngine())
	demand := srv.snapshotDemand(true)
	if demand.acquired != 1 {
		t.Fatalf("logging acquired demand=%d, want 1", demand.acquired)
	}
	if !slices.Contains(demand.gpuIDs, collect.AllGPUDevices) {
		t.Fatalf("logging GPU demand=%v, want all-GPU token", demand.gpuIDs)
	}
	for _, module := range logModules {
		if !slices.Contains(demand.modules, module) {
			t.Errorf("logging demand missing module %q: %v", module, demand.modules)
		}
	}
}

func TestConcurrentConnectionDemandUpdates(t *testing.T) {
	srv := New(collect.NewEngine())
	const clients = 40

	conns := make([]*conn, 0, clients)
	peers := make([]net.Conn, 0, clients)
	srv.mu.Lock()
	for range clients {
		serverSide, clientSide := net.Pipe()
		c := newConn(serverSide)
		srv.conns[c] = struct{}{}
		conns = append(conns, c)
		peers = append(peers, clientSide)
	}
	srv.mu.Unlock()

	var wg sync.WaitGroup
	for i, c := range conns {
		wg.Add(1)
		go func(i int, c *conn) {
			defer wg.Done()
			srv.dispatch(c, request{ID: 1, Method: "acquire"})
			srv.dispatch(c, request{
				ID: 2, Method: "setModules",
				Params: map[string]interface{}{"modules": []interface{}{
					state.ModCPU, state.ModProcesses,
				}},
			})
			srv.dispatch(c, request{
				ID: 3, Method: "setGpuIds",
				Params: map[string]interface{}{"pciIds": []interface{}{"10de:2203"}},
			})
			srv.dispatch(c, request{
				ID: 4, Method: "setProcTopN",
				Params: map[string]interface{}{"n": float64(i + 1)},
			})
		}(i, c)
	}
	wg.Wait()

	demand := srv.snapshotDemand(false)
	if demand.acquired != clients {
		t.Errorf("acquired=%d, want %d", demand.acquired, clients)
	}
	if demand.procTopN != clients {
		t.Errorf("procTopN=%d, want %d", demand.procTopN, clients)
	}
	for _, module := range []string{state.ModCPU, state.ModProcesses} {
		if !slices.Contains(demand.modules, module) {
			t.Errorf("demand modules missing %q: %v", module, demand.modules)
		}
	}
	if !slices.Contains(demand.gpuIDs, "10de:2203") {
		t.Errorf("demand GPU IDs=%v", demand.gpuIDs)
	}

	for _, c := range conns {
		c.close()
	}
	for _, peer := range peers {
		_ = peer.Close()
	}
}
