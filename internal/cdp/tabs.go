// Tabs and layout of a browser driven over CDP: Covey's Android browser (its /covey/ API on the bridge: tabs, a side-by-side or stacked split, the pane's size) or Chromium (/json/new, /json/activate, /json/close), with one page connection per tab.
package cdp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Tab is one page of the browser. On Covey's browser ID is its tab id (t1, t2…), on
// Chromium the target id.
type Tab struct {
	ID      string `json:"id"`
	URL     string `json:"url"`
	Title   string `json:"title"`
	Active  bool   `json:"active"`
	Visible bool   `json:"visible,omitempty"`
}

// Layout is how Covey's browser shows its tabs: one, two side by side (columns) or stacked
// (rows), and the pane's size in the terminal.
type Layout struct {
	Mode  string   `json:"mode,omitempty"` // single, columns, rows
	Tabs  []string `json:"tabs,omitempty"`
	Ratio float64  `json:"ratio,omitempty"`
	Pane  string   `json:"pane,omitempty"` // normal, maximized
}

// Tabs is the browser's tabs and layout.
type Tabs struct {
	Browser  string         `json:"browser"` // "covey" (Android) or "chromium"
	Tabs     []Tab          `json:"tabs"`
	Layout   *Layout        `json:"layout,omitempty"`
	Pane     string         `json:"pane,omitempty"`
	Viewport map[string]int `json:"viewport,omitempty"`
}

// Browser is a CDP endpoint with its tabs.
type Browser struct {
	Addr  string
	Dial  Dialer
	covey bool

	mu      sync.Mutex
	pages   map[string]*Client // tab id → page connection
	current string
}

// ErrNoSplit says a split layout needs Covey's built-in browser.
var ErrNoSplit = errors.New("split layouts are a feature of Covey's built-in browser on Android; here open tabs (browser action=tab_new) and size the page with action=resize")

// OpenBrowser probes the endpoint (Covey's /covey/tabs, else plain Chromium).
func OpenBrowser(ctx context.Context, addr string, dial Dialer) (*Browser, error) {
	b := &Browser{Addr: addr, Dial: dial, pages: map[string]*Client{}}
	var t Tabs
	switch err := b.covey_(ctx, http.MethodGet, "/covey/tabs", nil, &t); {
	case err == nil:
		b.covey = true
	case errors.Is(err, errNoCoveyAPI):
		if _, err := Targets(ctx, addr, dial); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	return b, nil
}

// Covey reports whether this is Covey's built-in browser (tabs API, split layouts).
func (b *Browser) Covey() bool { return b.covey }

var errNoCoveyAPI = errors.New("no Covey tabs API")

func (b *Browser) covey_(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, _ := json.Marshal(in)
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+b.Addr+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := httpClient(b.Dial).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode == http.StatusNotFound && !bytes.Contains(raw, []byte(`"code"`)) {
		return errNoCoveyAPI
	}
	if res.StatusCode >= 300 {
		var e struct{ Code, Message string }
		_ = json.Unmarshal(raw, &e)
		if e.Message == "" && e.Code == "" {
			return errNoCoveyAPI
		}
		return fmt.Errorf("browser: %s", firstOf(e.Message, e.Code))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("browser: %w", err)
		}
	}
	return nil
}

func firstOf(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func pages(list []Target) []Target {
	var out []Target
	for _, t := range list {
		if t.Type == "page" && t.WS != "" && !strings.HasPrefix(t.URL, "devtools://") {
			out = append(out, t)
		}
	}
	return out
}

// Tabs lists the tabs; on Chromium the active one is the tab this client last used.
func (b *Browser) Tabs(ctx context.Context) (Tabs, error) {
	if b.covey {
		var t Tabs
		if err := b.covey_(ctx, http.MethodGet, "/covey/tabs", nil, &t); err != nil {
			return t, err
		}
		t.Browser = "covey"
		return t, nil
	}
	list, err := Targets(ctx, b.Addr, b.Dial)
	if err != nil {
		return Tabs{}, err
	}
	b.mu.Lock()
	cur := b.current
	b.mu.Unlock()
	out := Tabs{Browser: "chromium"}
	for i, t := range pages(list) {
		out.Tabs = append(out.Tabs, Tab{ID: t.ID, URL: t.URL, Title: t.Title, Active: t.ID == cur || (cur == "" && i == 0)})
	}
	return out, nil
}

// Page returns the connection to tab ("" for the active tab), connecting when needed.
func (b *Browser) Page(ctx context.Context, tab string) (*Client, string, error) {
	if tab == "" {
		t, err := b.Tabs(ctx)
		if err != nil {
			return nil, "", err
		}
		for _, x := range t.Tabs {
			if x.Active {
				tab = x.ID
			}
		}
		if tab == "" && len(t.Tabs) > 0 {
			tab = t.Tabs[0].ID
		}
		if tab == "" {
			if b.covey {
				return nil, "", errors.New("the browser has no tab open")
			}
			// Chromium with no page: open one.
			if tab, err = b.NewTab(ctx, "", false); err != nil {
				return nil, "", err
			}
		}
	}
	b.mu.Lock()
	c := b.pages[tab]
	b.mu.Unlock()
	if c != nil && c.Alive() {
		b.setCurrent(tab)
		return c, tab, nil
	}
	c, err := b.connect(ctx, tab)
	if err != nil {
		return nil, "", err
	}
	b.mu.Lock()
	if old := b.pages[tab]; old != nil && old != c {
		old.Close()
	}
	b.pages[tab] = c
	b.mu.Unlock()
	b.setCurrent(tab)
	return c, tab, nil
}

func (b *Browser) setCurrent(tab string) {
	b.mu.Lock()
	b.current = tab
	b.mu.Unlock()
}

// connect finds tab's target: on Chromium by id; on Covey's browser each WebView answers
// window.__coveyTab.id().
func (b *Browser) connect(ctx context.Context, tab string) (*Client, error) {
	list, err := Targets(ctx, b.Addr, b.Dial)
	if err != nil {
		return nil, err
	}
	all := pages(list)
	if !b.covey {
		for _, t := range all {
			if t.ID == tab {
				return ConnectTarget(ctx, b.Addr, b.Dial, t)
			}
		}
		return nil, fmt.Errorf("no tab %s (browser action=tabs lists them)", tab)
	}
	if len(all) == 1 && tab == "t1" {
		// Covey's browser before tabs, or one tab: nothing to match.
		return ConnectTarget(ctx, b.Addr, b.Dial, all[0])
	}
	var lastErr error
	for _, t := range all {
		c, err := ConnectTarget(ctx, b.Addr, b.Dial, t)
		if err != nil {
			lastErr = err
			continue
		}
		v, err := c.Eval(ctx, `window.__coveyTab ? String(window.__coveyTab.id()) : ""`)
		var id string
		_ = json.Unmarshal(v, &id)
		if err == nil && id == tab {
			return c, nil
		}
		c.Close()
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("no tab %s (browser action=tabs lists them)", tab)
}

// NewTab opens url in a new tab and returns its id; unless background it becomes active.
func (b *Browser) NewTab(ctx context.Context, url string, background bool) (string, error) {
	if b.covey {
		var r struct {
			ID string `json:"id"`
		}
		if err := b.covey_(ctx, http.MethodPost, "/covey/tabs", map[string]any{"url": url, "background": background}, &r); err != nil {
			return "", err
		}
		if !background {
			b.setCurrent(r.ID)
		}
		return r.ID, nil
	}
	t, err := newPage(ctx, b.Addr, b.Dial)
	if err != nil {
		return "", err
	}
	c, err := ConnectTarget(ctx, b.Addr, b.Dial, t)
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	b.pages[t.ID] = c
	b.mu.Unlock()
	if url != "" {
		if err := c.Navigate(ctx, url); err != nil {
			return t.ID, err
		}
	}
	if !background {
		_ = b.Activate(ctx, t.ID)
	}
	return t.ID, nil
}

// Activate shows tab (Covey's browser) or brings it to the front (Chromium).
func (b *Browser) Activate(ctx context.Context, tab string) error {
	if b.covey {
		if err := b.covey_(ctx, http.MethodPost, "/covey/tabs/"+tab+"/activate", map[string]any{}, nil); err != nil {
			return err
		}
	} else if err := b.jsonGet(ctx, "/json/activate/"+tab); err != nil {
		return err
	}
	b.setCurrent(tab)
	return nil
}

// CloseTab closes tab.
func (b *Browser) CloseTab(ctx context.Context, tab string) error {
	b.mu.Lock()
	if c := b.pages[tab]; c != nil {
		c.Close()
		delete(b.pages, tab)
	}
	if b.current == tab {
		b.current = ""
	}
	b.mu.Unlock()
	if b.covey {
		return b.covey_(ctx, http.MethodPost, "/covey/tabs/"+tab+"/close", map[string]any{}, nil)
	}
	if err := b.jsonGet(ctx, "/json/close/"+tab); err != nil {
		return err
	}
	// Chromium closes the tab after answering: wait until it is gone from the list.
	for range 20 {
		list, err := Targets(ctx, b.Addr, b.Dial)
		if err != nil {
			return nil
		}
		gone := true
		for _, t := range list {
			if t.ID == tab {
				gone = false
			}
		}
		if gone {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

func (b *Browser) jsonGet(ctx context.Context, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+b.Addr+path, nil)
	if err != nil {
		return err
	}
	res, err := httpClient(b.Dial).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode >= 300 {
		return fmt.Errorf("browser: %s %s", res.Status, strings.TrimSpace(string(raw)))
	}
	return nil
}

// SetLayout splits Covey's browser (columns, rows) or shows one tab, and sizes its pane.
func (b *Browser) SetLayout(ctx context.Context, l Layout) (Tabs, error) {
	if !b.covey {
		return Tabs{}, ErrNoSplit
	}
	switch l.Mode {
	case "", "single", "columns", "rows":
	default:
		return Tabs{}, errors.New("layout mode is single, columns (side by side) or rows (stacked)")
	}
	if l.Ratio != 0 && (l.Ratio < 0.2 || l.Ratio > 0.8) {
		return Tabs{}, errors.New("ratio is 0.2 to 0.8")
	}
	switch l.Pane {
	case "", "normal", "maximized":
	default:
		return Tabs{}, errors.New("pane is normal or maximized")
	}
	var t Tabs
	err := b.covey_(ctx, http.MethodPost, "/covey/layout", l, &t)
	t.Browser = "covey"
	return t, err
}

// Close drops every page connection (the browser and its tabs stay).
func (b *Browser) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for k, c := range b.pages {
		c.Close()
		delete(b.pages, k)
	}
}

// Resize sets the page's viewport in CSS pixels (mobile emulates a phone's touch layout);
// width 0 restores the browser's own size.
func (c *Client) Resize(ctx context.Context, width, height int, scale float64, mobile bool) error {
	if width <= 0 {
		_, err := c.Call(ctx, "Emulation.clearDeviceMetricsOverride", nil)
		return err
	}
	if width < 200 || width > 4000 || height < 200 || height > 4000 {
		return errors.New("width and height are 200 to 4000 CSS pixels")
	}
	if scale <= 0 {
		scale = 1
	}
	_, err := c.Call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width": width, "height": height, "deviceScaleFactor": scale, "mobile": mobile})
	if err == nil && mobile {
		_, _ = c.Call(ctx, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true, "maxTouchPoints": 5})
	}
	return err
}
