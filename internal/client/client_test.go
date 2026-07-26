package client

import (
	"bufio"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

func TestRequestRemovesPendingOnEncodeFailure(t *testing.T) {
	serverSide, clientSide := net.Pipe()
	_ = serverSide.Close()

	cl := &Client{
		c:       clientSide,
		enc:     json.NewEncoder(clientSide),
		pending: map[int64]chan envelope{},
		States:  make(chan state.State, 1),
		closed:  make(chan struct{}),
	}
	defer clientSide.Close()

	if err := cl.Request("ping", nil, nil); err == nil {
		t.Fatal("request unexpectedly succeeded on a closed pipe")
	}
	if len(cl.pending) != 0 {
		t.Fatalf("pending requests leaked after encode failure: %d", len(cl.pending))
	}
}

func TestRequestRemovesPendingWhenConnectionCloses(t *testing.T) {
	serverSide, clientSide := net.Pipe()
	cl := &Client{
		c:       clientSide,
		enc:     json.NewEncoder(clientSide),
		pending: map[int64]chan envelope{},
		States:  make(chan state.State, 1),
		closed:  make(chan struct{}),
	}
	go cl.readLoop(bufio.NewScanner(clientSide))

	go func() {
		var request map[string]interface{}
		_ = json.NewDecoder(serverSide).Decode(&request)
		_ = serverSide.Close()
	}()

	if err := cl.Request("ping", nil, nil); err == nil {
		t.Fatal("request unexpectedly succeeded after connection closure")
	}
	if len(cl.pending) != 0 {
		t.Fatalf("pending requests leaked after connection closure: %d", len(cl.pending))
	}
	_ = clientSide.Close()

	select {
	case <-cl.closed:
	case <-time.After(time.Second):
		t.Fatal("client read loop did not observe connection closure")
	}
}
