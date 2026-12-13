// Tests the client side of Covey's browser tabs API (/covey/ on the Android CDP bridge) against a fake bridge: detection, listing, opening, switching, closing and layout validation.
package cdp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCoveyTabsAPI(t *testing.T) {
	var gotLayout map[string]any
	var calls []string
	tabs := []map[string]any{{"id": "t1", "url": "about:blank", "active": true, "visible": true}}
	mux := http.NewServeMux()
	state := func(w http.ResponseWriter) {
		_ = json.NewEncoder(w).Encode(map[string]any{"tabs": tabs, "layout": map[string]any{"mode": "single", "tabs": []string{"t1"}}, "pane": "normal"})
	}
	mux.HandleFunc("GET /covey/tabs", func(w http.ResponseWriter, r *http.Request) { state(w) })
	mux.HandleFunc("POST /covey/tabs", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		calls = append(calls, "new "+req["url"].(string))
		tabs = append(tabs, map[string]any{"id": "t2", "url": req["url"]})
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "t2"})
	})
	mux.HandleFunc("POST /covey/tabs/{id}/{op}", func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.PathValue("op")+" "+r.PathValue("id"))
		if r.PathValue("id") == "t9" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"no_tab","message":"no tab t9"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("POST /covey/layout", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotLayout)
		state(w)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	addr := strings.TrimPrefix(srv.URL, "http://")
	b, err := OpenBrowser(ctx, addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !b.Covey() {
		t.Fatal("Covey's browser not detected")
	}
	ts, err := b.Tabs(ctx)
	if err != nil || ts.Browser != "covey" || len(ts.Tabs) != 1 || ts.Layout.Mode != "single" {
		t.Fatalf("tabs: %+v %v", ts, err)
	}
	id, err := b.NewTab(ctx, "http://127.0.0.1:5173/", true)
	if err != nil || id != "t2" {
		t.Fatalf("new: %s %v", id, err)
	}
	if err := b.Activate(ctx, "t2"); err != nil {
		t.Fatal(err)
	}
	if err := b.CloseTab(ctx, "t2"); err != nil {
		t.Fatal(err)
	}
	if err := b.Activate(ctx, "t9"); err == nil || !strings.Contains(err.Error(), "no tab t9") {
		t.Fatalf("missing tab: %v", err)
	}
	if want := []string{"new http://127.0.0.1:5173/", "activate t2", "close t2", "activate t9"}; strings.Join(calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls %v", calls)
	}
	if _, err := b.SetLayout(ctx, Layout{Mode: "columns", Tabs: []string{"t1", "t2"}, Ratio: 0.6, Pane: "maximized"}); err != nil {
		t.Fatal(err)
	}
	if gotLayout["mode"] != "columns" || gotLayout["ratio"] != 0.6 || gotLayout["pane"] != "maximized" {
		t.Fatalf("layout sent: %v", gotLayout)
	}
	for _, bad := range []Layout{{Mode: "grid"}, {Ratio: 0.95}, {Pane: "tiny"}} {
		if _, err := b.SetLayout(ctx, bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestChromiumIsNotCovey(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/json/list", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`[]`)) })
	srv := httptest.NewServer(mux) // /covey/tabs answers a plain 404
	defer srv.Close()
	b, err := OpenBrowser(context.Background(), strings.TrimPrefix(srv.URL, "http://"), nil)
	if err != nil || b.Covey() {
		t.Fatalf("%v %v", b, err)
	}
	if _, err := b.SetLayout(context.Background(), Layout{Mode: "columns"}); err != ErrNoSplit {
		t.Fatalf("split: %v", err)
	}
}
