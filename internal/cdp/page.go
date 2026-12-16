// Page actions agents use through the Covey MCP: open a URL, read the page as text with numbered interactive elements, click, type, run JavaScript, take screenshots, wait for text and go back.
package cdp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Eval runs expression in the page (awaiting a promise) and returns its JSON value.
func (c *Client) Eval(ctx context.Context, expression string) (json.RawMessage, error) {
	raw, err := c.Call(ctx, "Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true, "awaitPromise": true, "userGesture": true})
	if err != nil {
		return nil, err
	}
	var r struct {
		Result struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
			Desc  string          `json:"description"`
		} `json:"result"`
		Exception *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	if r.Exception != nil {
		return nil, fmt.Errorf("the page threw: %s", strings.TrimSpace(r.Exception.Text+" "+r.Exception.Exception.Description))
	}
	if len(r.Result.Value) == 0 {
		if r.Result.Type == "undefined" {
			return json.RawMessage("null"), nil
		}
		b, _ := json.Marshal(r.Result.Desc)
		return b, nil
	}
	return r.Result.Value, nil
}

// Navigate opens url and waits (up to 30 s) for the page to load.
func (c *Client) Navigate(ctx context.Context, url string) error {
	select {
	case <-c.loaded: // drop a stale load event
	default:
	}
	raw, err := c.Call(ctx, "Page.navigate", map[string]any{"url": url})
	if err != nil {
		return err
	}
	var r struct {
		ErrorText string `json:"errorText"`
	}
	if json.Unmarshal(raw, &r) == nil && r.ErrorText != "" {
		return fmt.Errorf("could not open %s: %s", url, r.ErrorText)
	}
	return c.WaitLoaded(ctx, 30*time.Second)
}

// WaitLoaded waits until the document is complete.
func (c *Client) WaitLoaded(ctx context.Context, max time.Duration) error {
	deadline := time.Now().Add(max)
	for time.Now().Before(deadline) {
		v, err := c.Eval(ctx, "document.readyState")
		if err == nil && string(v) == `"complete"` {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.loaded:
		case <-time.After(200 * time.Millisecond):
		}
	}
	return errors.New("the page is still loading")
}

// Element is one interactive element a snapshot numbers.
type Element struct {
	Ref         int    `json:"ref"`
	Tag         string `json:"tag"`
	Role        string `json:"role,omitempty"`
	Type        string `json:"type,omitempty"`
	Text        string `json:"text,omitempty"`
	Name        string `json:"name,omitempty"`
	Value       string `json:"value,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	Href        string `json:"href,omitempty"`
	Disabled    bool   `json:"disabled,omitempty"`
}

// Snapshot is the page as an agent reads it.
type Snapshot struct {
	URL       string    `json:"url"`
	Title     string    `json:"title"`
	Text      string    `json:"text"`
	Truncated bool      `json:"truncated,omitempty"`
	Elements  []Element `json:"elements"`
}

// snapshotJS numbers the visible interactive elements (data-covey-ref) and returns the
// page's visible text.
const snapshotJS = `(() => {
  const max = %d, maxEl = %d;
  document.querySelectorAll('[data-covey-ref]').forEach(e => e.removeAttribute('data-covey-ref'));
  const sel = 'a[href],button,input,select,textarea,summary,[role=button],[role=link],[role=checkbox],[role=tab],[role=menuitem],[contenteditable=""],[contenteditable=true],[onclick],[tabindex]:not([tabindex="-1"])';
  const out = [];
  let n = 0;
  for (const e of document.querySelectorAll(sel)) {
    if (out.length >= maxEl) break;
    const r = e.getBoundingClientRect(), st = getComputedStyle(e);
    if ((r.width === 0 && r.height === 0) || st.visibility === 'hidden' || st.display === 'none') continue;
    if (e.type === 'hidden') continue;
    n++; e.setAttribute('data-covey-ref', String(n));
    const t = (e.innerText || e.value || e.getAttribute('aria-label') || e.title || e.alt || '').replace(/\s+/g, ' ').trim();
    out.push({ref: n, tag: e.tagName.toLowerCase(), role: e.getAttribute('role') || '', type: e.type || '',
      text: t.slice(0, 120), name: e.name || e.id || '', value: (e.tagName === 'INPUT' || e.tagName === 'TEXTAREA') && e.type !== 'password' ? String(e.value).slice(0, 120) : '',
      placeholder: e.placeholder || '', href: e.href || '', disabled: !!e.disabled});
  }
  const text = (document.body ? document.body.innerText : '').replace(/\n{3,}/g, '\n\n');
  return {url: location.href, title: document.title, text: text.slice(0, max), truncated: text.length > max, elements: out};
})()`

// Snapshot reads the page: its visible text (up to maxText characters) and up to maxElements
// numbered interactive elements that Click and Type can name by ref.
func (c *Client) Snapshot(ctx context.Context, maxText, maxElements int) (Snapshot, error) {
	if maxText <= 0 {
		maxText = 12000
	}
	if maxElements <= 0 {
		maxElements = 150
	}
	raw, err := c.Eval(ctx, fmt.Sprintf(snapshotJS, maxText, maxElements))
	if err != nil {
		return Snapshot{}, err
	}
	var s Snapshot
	err = json.Unmarshal(raw, &s)
	return s, err
}

// Locator names an element: a snapshot ref, a CSS selector or visible text.
type Locator struct {
	Ref      int    `json:"ref,omitempty"`
	Selector string `json:"selector,omitempty"`
	Text     string `json:"text,omitempty"`
}

func (l Locator) js() (string, error) {
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	switch {
	case l.Ref > 0:
		return fmt.Sprintf(`document.querySelector('[data-covey-ref="%d"]')`, l.Ref), nil
	case l.Selector != "":
		return "document.querySelector(" + q(l.Selector) + ")", nil
	case l.Text != "":
		return `(() => { const want = ` + q(strings.ToLower(l.Text)) + `;
  const all = [...document.querySelectorAll('a,button,input[type=submit],input[type=button],[role=button],[role=link],label,summary,li,span,div')];
  const hit = all.find(e => (e.innerText || e.value || '').trim().toLowerCase() === want) ||
              all.find(e => (e.innerText || e.value || '').trim().toLowerCase().includes(want));
  return hit || null; })()`, nil
	}
	return "", errors.New("name the element: ref (from browser action=snapshot), selector or text")
}

// center scrolls the element into view and returns its centre in CSS pixels.
func (c *Client) center(ctx context.Context, l Locator) (float64, float64, string, error) {
	find, err := l.js()
	if err != nil {
		return 0, 0, "", err
	}
	raw, err := c.Eval(ctx, `(() => { const e = `+find+`; if (!e) return null; e.scrollIntoView({block: 'center', inline: 'center'});
  const r = e.getBoundingClientRect(); return {x: r.left + r.width / 2, y: r.top + r.height / 2,
  what: (e.tagName.toLowerCase() + ' ' + (e.innerText || e.value || e.getAttribute('aria-label') || '').replace(/\s+/g, ' ').trim()).slice(0, 80)}; })()`)
	if err != nil {
		return 0, 0, "", err
	}
	var p *struct {
		X, Y float64
		What string
	}
	if json.Unmarshal(raw, &p) != nil || p == nil {
		return 0, 0, "", errors.New("no such element on the page (take a new snapshot with browser action=snapshot: refs change when the page does)")
	}
	return p.X, p.Y, p.What, nil
}

// Click clicks the element the way a finger or mouse would (pointer events at its centre).
func (c *Client) Click(ctx context.Context, l Locator) (string, error) {
	x, y, what, err := c.center(ctx, l)
	if err != nil {
		return "", err
	}
	for _, typ := range []string{"mouseMoved", "mousePressed", "mouseReleased"} {
		p := map[string]any{"type": typ, "x": x, "y": y, "button": "left", "clickCount": 1}
		if typ == "mouseMoved" {
			p["button"] = "none"
			delete(p, "clickCount")
		}
		if _, err := c.Call(ctx, "Input.dispatchMouseEvent", p); err != nil {
			return "", err
		}
	}
	return what, nil
}

// Type focuses the element (clearing it first when clear is set), types text and presses
// Enter when submit is set.
func (c *Client) Type(ctx context.Context, l Locator, text string, clear, submit bool) error {
	find, err := l.js()
	if err != nil {
		return err
	}
	clearJS := ""
	if clear {
		clearJS = `if ('value' in e) { e.value = ''; e.dispatchEvent(new Event('input', {bubbles: true})); } else if (e.isContentEditable) { e.textContent = ''; }`
	}
	raw, err := c.Eval(ctx, `(() => { const e = `+find+`; if (!e) return false; e.scrollIntoView({block: 'center'}); e.focus(); `+clearJS+` return true; })()`)
	if err != nil {
		return err
	}
	if string(raw) != "true" {
		return errors.New("no such element on the page (take a new snapshot with browser action=snapshot)")
	}
	if text != "" {
		if _, err := c.Call(ctx, "Input.insertText", map[string]any{"text": text}); err != nil {
			return err
		}
	}
	if submit {
		return c.Key(ctx, "Enter")
	}
	return nil
}

// Key presses one key (Enter, Tab, Escape, Backspace, ArrowDown…).
func (c *Client) Key(ctx context.Context, key string) error {
	codes := map[string]int{"Enter": 13, "Tab": 9, "Escape": 27, "Backspace": 8, "ArrowDown": 40, "ArrowUp": 38, "ArrowLeft": 37, "ArrowRight": 39, "Space": 32}
	code, ok := codes[key]
	if !ok {
		return fmt.Errorf("unknown key %q", key)
	}
	down := map[string]any{"type": "keyDown", "key": key, "code": key, "windowsVirtualKeyCode": code, "nativeVirtualKeyCode": code}
	if key == "Enter" {
		down["text"] = "\r"
	}
	if _, err := c.Call(ctx, "Input.dispatchKeyEvent", down); err != nil {
		return err
	}
	_, err := c.Call(ctx, "Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": key, "code": key, "windowsVirtualKeyCode": code, "nativeVirtualKeyCode": code})
	return err
}

// Screenshot returns a PNG of the viewport (or the whole page).
func (c *Client) Screenshot(ctx context.Context, full bool) ([]byte, error) {
	raw, err := c.Call(ctx, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": full})
	if err != nil {
		return nil, err
	}
	var r struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(r.Data)
}

// Back goes one page back in the history.
func (c *Client) Back(ctx context.Context) error {
	raw, err := c.Call(ctx, "Page.getNavigationHistory", nil)
	if err != nil {
		return err
	}
	var h struct {
		Current int `json:"currentIndex"`
		Entries []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &h); err != nil {
		return err
	}
	if h.Current <= 0 || h.Current > len(h.Entries)-1 {
		return errors.New("there is no earlier page")
	}
	if _, err := c.Call(ctx, "Page.navigateToHistoryEntry", map[string]any{"entryId": h.Entries[h.Current-1].ID}); err != nil {
		return err
	}
	return c.WaitLoaded(ctx, 30*time.Second)
}

// WaitFor waits until the page shows text, or an element matches selector.
func (c *Client) WaitFor(ctx context.Context, text, selector string, max time.Duration) error {
	if text == "" && selector == "" {
		return errors.New("wait for text or a selector")
	}
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	expr := "document.body && document.body.innerText.includes(" + q(text) + ")"
	if selector != "" {
		expr = "!!document.querySelector(" + q(selector) + ")"
	}
	deadline := time.Now().Add(max)
	for {
		v, err := c.Eval(ctx, expr)
		if err == nil && string(v) == "true" {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("not on the page after %s", max.Round(time.Second))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}
