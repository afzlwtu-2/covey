// Package cdp is a small Chrome DevTools Protocol client for the browsers Covey lets agents drive (the Android built-in browser's bridge, a Covey-started Chromium, or either through a Covey tunnel): it picks a page, sends commands and keeps the page's console lines.
package cdp

import (
	"context"
	gwsocket "covey/internal/netgw/socket"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Dialer opens the TCP stream to the CDP endpoint (gwsocket.Dialer, or a Covey tunnel).
type Dialer func(ctx context.Context, network, addr string) (net.Conn, error)

// Target is one page (or worker) the endpoint lists.
type Target struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Title string `json:"title"`
	URL   string `json:"url"`
	WS    string `json:"webSocketDebuggerUrl"`
}

// ConsoleLine is one console message or uncaught exception of the page.
type ConsoleLine struct {
	Level string `json:"level"`
	Text  string `json:"text"`
	Time  int64  `json:"time"` // Unix ms
}

// Client is a connection to one page.
type Client struct {
	Target Target

	conn    *websocket.Conn
	mu      sync.Mutex
	next    int64
	pending map[int64]chan reply
	console []ConsoleLine
	loaded  chan struct{}
	closed  chan struct{}
	err     error
}

type reply struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type message struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	reply
}

func httpClient(dial Dialer) *http.Client {
	if dial == nil {
		var d gwsocket.Dialer
		dial = d.DialContext
	}
	return &http.Client{Transport: &http.Transport{DialContext: dial, DisableKeepAlives: true}, Timeout: 20 * time.Second}
}

// Targets lists the endpoint's pages.
func Targets(ctx context.Context, addr string, dial Dialer) ([]Target, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/json/list", nil)
	if err != nil {
		return nil, err
	}
	res, err := httpClient(dial).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the browser's DevTools answered %s", res.Status)
	}
	var list []Target
	if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
		return nil, err
	}
	return list, nil
}

// newPage asks the endpoint for a blank page (Chromium; Android's bridge starts its own).
func newPage(ctx context.Context, addr string, dial Dialer) (Target, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "http://"+addr+"/json/new?about:blank", nil)
	if err != nil {
		return Target{}, err
	}
	res, err := httpClient(dial).Do(req)
	if err != nil {
		return Target{}, err
	}
	defer res.Body.Close()
	var t Target
	if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&t) != nil || t.WS == "" {
		return Target{}, errors.New("the browser has no page and cannot open one")
	}
	return t, nil
}

// Connect attaches to the endpoint's first page (opening one when there is none).
func Connect(ctx context.Context, addr string, dial Dialer) (*Client, error) {
	var page Target
	for attempt := 0; attempt < 10 && page.WS == ""; attempt++ {
		list, err := Targets(ctx, addr, dial)
		if err != nil {
			return nil, err
		}
		for _, t := range list {
			if t.Type == "page" && t.WS != "" && !strings.HasPrefix(t.URL, "devtools://") {
				page = t
				break
			}
		}
		if page.WS == "" && attempt == 0 {
			if t, err := newPage(ctx, addr, dial); err == nil {
				page = t
			}
		}
		if page.WS == "" {
			// Android's bridge creates its page as the first DevTools client arrives.
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
		}
	}
	if page.WS == "" {
		return nil, errors.New("the browser shows no page")
	}
	return ConnectTarget(ctx, addr, dial, page)
}

// ConnectTarget attaches to one page target the endpoint listed.
func ConnectTarget(ctx context.Context, addr string, dial Dialer, page Target) (*Client, error) {
	u, err := url.Parse(page.WS)
	if err != nil {
		return nil, err
	}
	u.Host = addr // the endpoint may name its own address; reach it the way we reached /json
	conn, _, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{HTTPClient: httpClient(dial)})
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(64 << 20)
	c := &Client{Target: page, conn: conn, pending: map[int64]chan reply{}, loaded: make(chan struct{}, 1), closed: make(chan struct{})}
	go c.read()
	for _, m := range []string{"Page.enable", "Runtime.enable"} {
		if _, err := c.Call(ctx, m, nil); err != nil {
			c.Close()
			return nil, err
		}
	}
	return c, nil
}

func (c *Client) read() {
	defer close(c.closed)
	for {
		_, b, err := c.conn.Read(context.Background())
		if err != nil {
			c.mu.Lock()
			c.err = err
			for id, ch := range c.pending {
				close(ch)
				delete(c.pending, id)
			}
			c.mu.Unlock()
			return
		}
		var m message
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		if m.ID != 0 {
			c.mu.Lock()
			ch := c.pending[m.ID]
			delete(c.pending, m.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- m.reply
			}
			continue
		}
		c.event(m.Method, m.Params)
	}
}

const consoleKeep = 300

func (c *Client) event(method string, params json.RawMessage) {
	switch method {
	case "Page.loadEventFired":
		select {
		case c.loaded <- struct{}{}:
		default:
		}
	case "Runtime.consoleAPICalled":
		var p struct {
			Type string `json:"type"`
			Args []struct {
				Value       any    `json:"value"`
				Description string `json:"description"`
			} `json:"args"`
		}
		if json.Unmarshal(params, &p) != nil {
			return
		}
		var parts []string
		for _, a := range p.Args {
			switch {
			case a.Value != nil:
				if s, ok := a.Value.(string); ok {
					parts = append(parts, s)
				} else {
					b, _ := json.Marshal(a.Value)
					parts = append(parts, string(b))
				}
			default:
				parts = append(parts, a.Description)
			}
		}
		c.addConsole(p.Type, strings.Join(parts, " "))
	case "Runtime.exceptionThrown":
		var p struct {
			Details struct {
				Text      string `json:"text"`
				Exception struct {
					Description string `json:"description"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		}
		if json.Unmarshal(params, &p) == nil {
			c.addConsole("exception", strings.TrimSpace(p.Details.Text+" "+p.Details.Exception.Description))
		}
	}
}

func (c *Client) addConsole(level, text string) {
	if len(text) > 2000 {
		text = text[:2000] + "…"
	}
	c.mu.Lock()
	c.console = append(c.console, ConsoleLine{Level: level, Text: text, Time: time.Now().UnixMilli()})
	if len(c.console) > consoleKeep {
		c.console = c.console[len(c.console)-consoleKeep:]
	}
	c.mu.Unlock()
}

// Console returns the last n console lines (all with n <= 0); clear empties the buffer.
func (c *Client) Console(n int, clear bool) []ConsoleLine {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.console
	if n > 0 && len(out) > n {
		out = out[len(out)-n:]
	}
	out = append([]ConsoleLine(nil), out...)
	if clear {
		c.console = nil
	}
	return out
}

// Alive reports whether the connection is still open.
func (c *Client) Alive() bool {
	select {
	case <-c.closed:
		return false
	default:
		return true
	}
}

// Call sends one CDP command and waits for its result.
func (c *Client) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return nil, fmt.Errorf("the browser connection closed: %w", err)
	}
	c.next++
	id := c.next
	ch := make(chan reply, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	body := map[string]any{"id": id, "method": method}
	if params != nil {
		body["params"] = params
	}
	b, _ := json.Marshal(body)
	if err := c.conn.Write(ctx, websocket.MessageText, b); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}
	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	case r, ok := <-ch:
		if !ok {
			return nil, errors.New("the browser connection closed")
		}
		if r.Error != nil {
			return nil, fmt.Errorf("%s: %s", method, r.Error.Message)
		}
		return r.Result, nil
	}
}

// Close ends the connection.
func (c *Client) Close() { _ = c.conn.Close(websocket.StatusNormalClosure, "") }
