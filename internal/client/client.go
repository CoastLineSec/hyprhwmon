// Package client is a small Go client for the hyprhwmon protocol — used by the TUI
// (client #1 of the multi-shell contract) and handy for tests/tools.
package client

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

type Hello struct {
	Version      string   `json:"version"`
	Protocol     int      `json:"protocol"`
	Capabilities []string `json:"capabilities"`
}

type envelope struct {
	Hello  *Hello          `json:"hyprhwmon"`
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

type Client struct {
	c   net.Conn
	enc *json.Encoder
	mu  sync.Mutex // write + pending bookkeeping

	hello   Hello
	nextID  int64
	pending map[int64]chan envelope

	subID  int64
	States chan state.State

	closed chan struct{}
}

// Dial connects and consumes the hello line.
func Dial(path string, timeout time.Duration) (*Client, error) {
	nc, err := net.DialTimeout("unix", path, timeout)
	if err != nil {
		return nil, err
	}
	cl := &Client{
		c:       nc,
		enc:     json.NewEncoder(nc),
		nextID:  100,
		pending: map[int64]chan envelope{},
		States:  make(chan state.State, 4),
		closed:  make(chan struct{}),
	}
	nc.SetReadDeadline(time.Now().Add(timeout))
	sc := bufio.NewScanner(nc)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	if !sc.Scan() {
		nc.Close()
		return nil, errors.New("no hello from daemon")
	}
	var env envelope
	if err := json.Unmarshal(sc.Bytes(), &env); err != nil || env.Hello == nil {
		nc.Close()
		return nil, errors.New("bad hello from daemon")
	}
	cl.hello = *env.Hello
	nc.SetReadDeadline(time.Time{})
	go cl.readLoop(sc)
	return cl, nil
}

func (cl *Client) Hello() Hello { return cl.hello }

func (cl *Client) readLoop(sc *bufio.Scanner) {
	for sc.Scan() {
		var env envelope
		if err := json.Unmarshal(sc.Bytes(), &env); err != nil {
			continue
		}
		if cl.subIDLoad() != 0 && env.ID == cl.subIDLoad() {
			var st state.State
			if err := json.Unmarshal(env.Result, &st); err == nil {
				select {
				case cl.States <- st:
				default: // drop if the UI is behind — freshest wins
					select {
					case <-cl.States:
					default:
					}
					select {
					case cl.States <- st:
					default:
					}
				}
			}
			continue
		}
		cl.mu.Lock()
		ch, ok := cl.pending[env.ID]
		if ok {
			delete(cl.pending, env.ID)
		}
		cl.mu.Unlock()
		if ok {
			ch <- env
		}
	}
	close(cl.closed)
	close(cl.States)
}

func (cl *Client) subIDLoad() int64 {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	return cl.subID
}

func (cl *Client) removePending(id int64) {
	cl.mu.Lock()
	delete(cl.pending, id)
	cl.mu.Unlock()
}

// Request performs a synchronous call.
func (cl *Client) Request(method string, params map[string]interface{}, out interface{}) error {
	cl.mu.Lock()
	cl.nextID++
	id := cl.nextID
	ch := make(chan envelope, 1)
	cl.pending[id] = ch
	err := cl.enc.Encode(map[string]interface{}{"id": id, "method": method, "params": params})
	cl.mu.Unlock()
	if err != nil {
		cl.removePending(id)
		return err
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case env := <-ch:
		if env.Error != "" {
			return errors.New(env.Error)
		}
		if out != nil {
			return json.Unmarshal(env.Result, out)
		}
		return nil
	case <-cl.closed:
		cl.removePending(id)
		return errors.New("connection closed")
	case <-timer.C:
		cl.removePending(id)
		return errors.New("request timeout: " + method)
	}
}

// Subscribe starts the state stream on cl.States.
func (cl *Client) Subscribe() error {
	cl.mu.Lock()
	cl.nextID++
	id := cl.nextID
	cl.subID = id
	err := cl.enc.Encode(map[string]interface{}{"id": id, "method": "subscribe"})
	cl.mu.Unlock()
	return err
}

func (cl *Client) Close() { cl.c.Close() }
