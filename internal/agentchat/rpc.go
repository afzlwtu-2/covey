// JSON-RPC over an agent's stdin and stdout: requests, responses, notifications and requests from the agent.
package agentchat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
)

// JSON-RPC 2.0 over newline-delimited stdio, as ACP and `codex app-server` use it (Codex omits the "jsonrpc" member).

const maxRPCLine = 64 << 20

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	if len(e.Data) > 0 && len(e.Data) < 512 {
		return fmt.Sprintf("%s (%d): %s", e.Message, e.Code, e.Data)
	}
	return fmt.Sprintf("%s (%d)", e.Message, e.Code)
}

const (
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
	rpcAuthRequired   = -32000
)

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

var errConnClosed = errors.New("agent connection closed")

// rpcConn is one JSON-RPC peer. Notifications are handled in arrival order on the read loop,
// so every session/update before a response is applied before that response is delivered.
// Requests from the agent are handed to onRequest on the read loop as well; the handler
// answers later with reply (permission prompts wait for the user).
type rpcConn struct {
	wmu sync.Mutex
	w   io.Writer

	mu      sync.Mutex
	next    int64
	pending map[int64]chan rpcMessage
	closed  chan struct{}

	onRequest func(id json.RawMessage, method string, params json.RawMessage)
	onNotify  func(method string, params json.RawMessage)
}

func newRPCConn(r io.Reader, w io.Writer, onRequest func(json.RawMessage, string, json.RawMessage), onNotify func(string, json.RawMessage)) *rpcConn {
	c := &rpcConn{w: w, pending: map[int64]chan rpcMessage{}, closed: make(chan struct{}), onRequest: onRequest, onNotify: onNotify}
	go c.readLoop(r)
	return c
}

func (c *rpcConn) readLoop(r io.Reader) {
	defer func() {
		c.mu.Lock()
		close(c.closed)
		c.pending = map[int64]chan rpcMessage{}
		c.mu.Unlock()
	}()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxRPCLine)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] != '{' {
			continue // agents sometimes print log lines on stdout
		}
		var m rpcMessage
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		switch {
		case m.Method != "" && len(m.ID) > 0 && string(m.ID) != "null":
			if c.onRequest != nil {
				c.onRequest(m.ID, m.Method, m.Params)
			} else {
				c.reply(m.ID, nil, &rpcError{Code: rpcMethodNotFound, Message: "method not found"})
			}
		case m.Method != "":
			if c.onNotify != nil {
				c.onNotify(m.Method, m.Params)
			}
		case len(m.ID) > 0:
			id, err := strconv.ParseInt(string(m.ID), 10, 64)
			if err != nil {
				continue
			}
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		}
	}
}

func (c *rpcConn) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.wmu.Lock()
	defer c.wmu.Unlock()
	select {
	case <-c.closed:
		return errConnClosed
	default:
	}
	_, err = c.w.Write(b)
	return err
}

// Call sends a request and waits for its response, the context, or the connection's end.
func (c *rpcConn) Call(ctx context.Context, method string, params, result any) error {
	c.mu.Lock()
	select {
	case <-c.closed:
		c.mu.Unlock()
		return errConnClosed
	default:
	}
	c.next++
	id := c.next
	ch := make(chan rpcMessage, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return m.Error
		}
		if result != nil && len(m.Result) > 0 && string(m.Result) != "null" {
			return json.Unmarshal(m.Result, result)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	case <-c.closed:
		return errConnClosed
	}
}

func (c *rpcConn) Notify(method string, params any) error {
	return c.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *rpcConn) reply(id json.RawMessage, result any, rerr *rpcError) {
	m := map[string]any{"jsonrpc": "2.0", "id": id}
	if rerr != nil {
		m["error"] = rerr
	} else {
		if result == nil {
			result = struct{}{}
		}
		m["result"] = result
	}
	_ = c.write(m)
}

func (c *rpcConn) Done() <-chan struct{} { return c.closed }
