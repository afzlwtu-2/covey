// Drives a real headless Chromium (when one is installed) through every page action: open, snapshot, type, click, eval, console, wait, back and screenshot.
package cdp

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"covey/internal/browserhost"
)

func TestPageActionsOnHeadlessChromium(t *testing.T) {
	if _, err := browserhost.Find(); err != nil {
		t.Skip(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<!doctype html><title>Form</title><body><h1>Sign up</h1>
<input id="name" placeholder="Your name"><button id="go" onclick="document.getElementById('out').textContent='Hello '+document.getElementById('name').value; console.log('clicked', 42)">Send</button>
<p id="out"></p><a href="/two">Next page</a></body>`)
	})
	mux.HandleFunc("/two", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<!doctype html><title>Two</title><body><p>Second page</p></body>`)
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	base := "http://" + ln.Addr().String()

	state := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	addr, err := browserhost.Endpoint(ctx, state, false)
	if err != nil {
		t.Fatal(err)
	}
	defer browserhost.Stop(state)
	c, err := Connect(ctx, addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Navigate(ctx, base+"/"); err != nil {
		t.Fatal(err)
	}
	snap, err := c.Snapshot(ctx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Title != "Form" || len(snap.Elements) != 3 || snap.Elements[0].Placeholder != "Your name" {
		t.Fatalf("snapshot: %#v", snap)
	}
	if err := c.Type(ctx, Locator{Ref: snap.Elements[0].Ref}, "Afzal", true, false); err != nil {
		t.Fatal(err)
	}
	if what, err := c.Click(ctx, Locator{Text: "send"}); err != nil {
		t.Fatal(err)
	} else if what == "" {
		t.Fatal("no description of the clicked element")
	}
	if err := c.WaitFor(ctx, "Hello Afzal", "", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if v, err := c.Eval(ctx, "document.getElementById('out').textContent"); err != nil || string(v) != `"Hello Afzal"` {
		t.Fatalf("eval: %s %v", v, err)
	}
	time.Sleep(200 * time.Millisecond)
	lines := c.Console(0, true)
	if len(lines) == 0 || lines[len(lines)-1].Text != "clicked 42" {
		t.Fatalf("console: %#v", lines)
	}
	png, err := c.Screenshot(ctx, false)
	if err != nil || !bytes.HasPrefix(png, []byte("\x89PNG")) {
		t.Fatalf("screenshot: %v", err)
	}
	if _, err := c.Click(ctx, Locator{Selector: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := c.WaitFor(ctx, "Second page", "", 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := c.Back(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.WaitFor(ctx, "", "#name", 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Eval(ctx, "throw new Error('boom')"); err == nil {
		t.Fatal("a page error must come back as an error")
	}
	// The same browser is found again instead of a second one starting.
	again, err := browserhost.Endpoint(ctx, state, false)
	if err != nil || again != addr {
		t.Fatalf("second endpoint %s %v (first %s)", again, err, addr)
	}
}

func TestTabsOnHeadlessChromium(t *testing.T) {
	if _, err := browserhost.Find(); err != nil {
		t.Skip(err)
	}
	state := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	addr, err := browserhost.Endpoint(ctx, state, false)
	if err != nil {
		t.Fatal(err)
	}
	defer browserhost.Stop(state)
	b, err := OpenBrowser(ctx, addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Covey() {
		t.Fatal("Chromium taken for Covey's browser")
	}
	first, firstID, err := b.Page(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Navigate(ctx, "data:text/html,<title>One</title>one"); err != nil {
		t.Fatal(err)
	}
	second, err := b.NewTab(ctx, "data:text/html,<title>Two</title>two", false)
	if err != nil {
		t.Fatal(err)
	}
	tabs, err := b.Tabs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tabs.Tabs) < 2 {
		t.Fatalf("tabs: %+v", tabs)
	}
	for _, x := range tabs.Tabs {
		if x.ID == second && !x.Active {
			t.Fatalf("the new tab is not active: %+v", tabs)
		}
	}
	p2, id, err := b.Page(ctx, "")
	if err != nil || id != second {
		t.Fatalf("active page %s %v", id, err)
	}
	if v, _ := p2.Eval(ctx, "document.title"); string(v) != `"Two"` {
		t.Fatalf("second tab title %s", v)
	}
	if err := p2.Resize(ctx, 390, 844, 2, false); err != nil {
		t.Fatal(err)
	}
	if v, _ := p2.Eval(ctx, "window.innerWidth"); string(v) != "390" {
		t.Fatalf("resized width %s", v)
	}
	if err := b.Activate(ctx, firstID); err != nil {
		t.Fatal(err)
	}
	p1, _, err := b.Page(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := p1.Eval(ctx, "document.title"); string(v) != `"One"` {
		t.Fatalf("first tab title %s", v)
	}
	if _, err := b.SetLayout(ctx, Layout{Mode: "columns"}); err != ErrNoSplit {
		t.Fatalf("split on Chromium: %v", err)
	}
	if err := b.CloseTab(ctx, second); err != nil {
		t.Fatal(err)
	}
	tabs, _ = b.Tabs(ctx)
	for _, x := range tabs.Tabs {
		if x.ID == second {
			t.Fatal("closed tab still listed")
		}
	}
}
