// MCP client connections: a program over its standard input and output, or an address over streamable HTTP.
package mcpgate

import (
	"bufio"
	"bytes"
	"context"
	"covey/internal/mcpreg"
	"covey/internal/netgw/socket"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	protocolVersion = "2025-06-18"
	startWait       = 60 * time.Second
	// endWait lets a server clean up (release a test device, say) after its input closed.
	endWait    = 8 * time.Second
	maxMessage = 64 << 20
)

// conn is a connection to one running MCP server.
type conn interface {
	call(ctx context.Context, method string, params any) (json.RawMessage, error)
	notify(method string, params any)
	close()
	alive() bool
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

// --- a program on this device ---

type stdioConn struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	dir     string
	wmu     sync.Mutex
	mu      sync.Mutex
	next    int64
	waiting map[string]chan message
	done    chan struct{}
	err     error
	stderr  tail
	changed func()
}

// tail keeps the end of what a server wrote to standard error, for its error message.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 2000 {
		t.b = append([]byte(nil), t.b[len(t.b)-2000:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.b))
}

func startProgram(d mcpreg.Def, dir string, changed func()) (conn, error) {
	name, args := mcpreg.CommandLine(d)
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = dir, os.Environ()
	for k, v := range d.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	// A group of its own: helpers it started end with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c := &stdioConn{cmd: cmd, dir: dir, waiting: map[string]chan message{}, done: make(chan struct{}), changed: changed}
	cmd.Stderr, cmd.WaitDelay = &c.stderr, time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	c.in = in
	go c.read(out)
	return c, nil
}

func (c *stdioConn) read(out io.Reader) {
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64<<10), maxMessage)
	for sc.Scan() {
		var m message
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue // some servers log to standard output
		}
		switch {
		case m.Method != "" && len(m.ID) > 0:
			c.answer(m)
		case m.Method == "notifications/tools/list_changed":
			go c.changed()
		case len(m.ID) > 0:
			c.mu.Lock()
			ch := c.waiting[string(m.ID)]
			delete(c.waiting, string(m.ID))
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		}
	}
	err := c.cmd.Wait()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.err = fmt.Errorf("the server ended (%v)", err)
	if err == nil {
		c.err = errors.New("the server ended")
	}
	if text := c.stderr.String(); text != "" {
		c.err = fmt.Errorf("%w: %s", c.err, text)
	}
	close(c.done)
}

// answer replies to what a server asks its client: where it works, and whether it is there.
func (c *stdioConn) answer(m message) {
	reply := message{JSONRPC: "2.0", ID: m.ID}
	switch m.Method {
	case "ping":
		reply.Result = json.RawMessage("{}")
	case "roots/list":
		root := map[string]string{"uri": (&url.URL{Scheme: "file", Path: c.dir}).String(), "name": filepath.Base(c.dir)}
		reply.Result, _ = json.Marshal(map[string]any{"roots": []any{root}})
	default:
		reply.Error = &rpcError{-32601, "not supported: " + m.Method}
	}
	c.write(reply)
}

func (c *stdioConn) write(m message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.in.Write(append(b, '\n'))
	return err
}

func (c *stdioConn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	ch := make(chan message, 1)
	c.mu.Lock()
	c.next++
	id := strconv.FormatInt(c.next, 10)
	c.waiting[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.waiting, id)
		c.mu.Unlock()
	}()
	if err := c.write(message{JSONRPC: "2.0", ID: json.RawMessage(id), Method: method, Params: params}); err != nil && c.alive() {
		return nil, err
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return nil, m.Error
		}
		return m.Result, nil
	case <-c.done:
		c.mu.Lock()
		defer c.mu.Unlock()
		return nil, c.err
	case <-ctx.Done():
		c.notify("notifications/cancelled", map[string]any{"requestId": json.RawMessage(id), "reason": "cancelled"})
		return nil, ctx.Err()
	}
}

func (c *stdioConn) notify(method string, params any) {
	_ = c.write(message{JSONRPC: "2.0", Method: method, Params: params})
}

func (c *stdioConn) alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

func (c *stdioConn) close() {
	_ = c.in.Close()
	select {
	case <-c.done:
	case <-time.After(endWait):
	}
	_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL) // also helpers it left behind
	<-c.done
}

// --- a server at an address (streamable HTTP) ---

type httpConn struct {
	url     string
	headers map[string]string
	client  *http.Client
	session atomic.Value
	next    atomic.Int64
}

func openAddress(d mcpreg.Def) conn {
	return &httpConn{url: d.URL, headers: d.Headers,
		client: &http.Client{Transport: &http.Transport{DialContext: (&socket.Dialer{}).DialContext, Proxy: http.ProxyFromEnvironment, IdleConnTimeout: time.Minute}}}
}

func (c *httpConn) post(ctx context.Context, m message) (*http.Response, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", protocolVersion)
	if id, _ := c.session.Load().(string); id != "" {
		req.Header.Set("Mcp-Session-Id", id)
	}
	for k, v := range c.headers {
		req.Header.Set(k, os.Expand(v, os.Getenv))
	}
	res, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	if id := res.Header.Get("Mcp-Session-Id"); id != "" {
		c.session.Store(id)
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		res.Body.Close()
		return nil, errSignIn
	case res.StatusCode >= 300:
		text, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		res.Body.Close()
		return nil, fmt.Errorf("the server answered %s: %s", res.Status, strings.TrimSpace(string(text)))
	}
	return res, nil
}

var errSignIn = errors.New("the server wants its own sign-in, which only the agent itself can do; the owner can load it in the agent under Agents → Agent Hub → MCP servers")

func (c *httpConn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := strconv.FormatInt(c.next.Add(1), 10)
	res, err := c.post(ctx, message{JSONRPC: "2.0", ID: json.RawMessage(id), Method: method, Params: params})
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	take := func(b []byte) (json.RawMessage, bool, error) {
		var m message
		if json.Unmarshal(b, &m) != nil || string(m.ID) != id || m.Method != "" {
			return nil, false, nil
		}
		if m.Error != nil {
			return nil, true, m.Error
		}
		return m.Result, true, nil
	}
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		b, err := io.ReadAll(io.LimitReader(res.Body, maxMessage))
		if err != nil {
			return nil, err
		}
		if out, ok, err := take(b); ok {
			return out, err
		}
		return nil, errors.New("the server sent no answer")
	}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64<<10), maxMessage)
	var data []byte
	for sc.Scan() {
		line := sc.Text()
		if rest, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(append(data, strings.TrimPrefix(rest, " ")...), '\n')
			continue
		}
		if line == "" && len(data) > 0 {
			if out, ok, err := take(data); ok {
				return out, err
			}
			data = nil
		}
	}
	if out, ok, err := take(data); ok {
		return out, err
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("the server sent no answer")
}

func (c *httpConn) notify(method string, params any) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if res, err := c.post(ctx, message{JSONRPC: "2.0", Method: method, Params: params}); err == nil {
		res.Body.Close()
	}
}

func (c *httpConn) alive() bool { return true }

func (c *httpConn) close() { c.client.CloseIdleConnections() }
