package bootstrap

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeMirror(t *testing.T, prefix, group, name, main string) {
	t.Helper()
	dir := filepath.Join(termuxMirrorsDir(prefix), group)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("# This file is sourced by pkg\nWEIGHT=1\nMAIN=%q\nROOT=%q\nX11=%q\n", main+"/termux-main", main+"/termux-root", main+"/termux-x11")
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Fake mirrors on one TLS server: each path prefix answers with its own delay and Release date.
func TestSelectTermuxMirrorsKeepsTheFastestFreshMirrors(t *testing.T) {
	now := time.Now().UTC()
	type fake struct {
		delay time.Duration
		date  time.Time
		dead  bool
	}
	fakes := map[string]fake{
		"fast":   {delay: 0, date: now},
		"second": {delay: 30 * time.Millisecond, date: now.Add(-time.Hour)},
		"third":  {delay: 60 * time.Millisecond, date: now},
		"slow":   {delay: 250 * time.Millisecond, date: now},
		"stale":  {delay: 0, date: now.Add(-10 * 24 * time.Hour)},
		"dead":   {dead: true},
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		f, ok := fakes[name]
		if !ok || f.dead {
			http.NotFound(w, r)
			return
		}
		time.Sleep(f.delay)
		if strings.HasSuffix(r.URL.Path, "/Release") {
			fmt.Fprintf(w, "Origin: termux-main stable\nDate: %s\n", f.date.Format("Mon, 2 Jan 2006 15:04:05 MST"))
			return
		}
		_, _ = w.Write(make([]byte, 4096))
	}))
	defer srv.Close()

	prefix := t.TempDir()
	for name := range fakes {
		writeMirror(t, prefix, "asia", name, srv.URL+"/"+name)
	}
	// mirrors/default sits at the top level; one mirror is listed in two regions; one is HTTP only.
	if err := os.WriteFile(filepath.Join(termuxMirrorsDir(prefix), "default"),
		[]byte("WEIGHT=10\nMAIN=\""+srv.URL+"/slow/termux-main\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeMirror(t, prefix, "europe", "second", srv.URL+"/second")
	writeMirror(t, prefix, "russia", "plain", "http://plain.invalid")
	if err := os.MkdirAll(filepath.Join(prefix, "etc", "apt", "sources.list.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prefix, "etc", "apt", "sources.list.d", "root.list"), []byte("deb https://old root stable\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var log []string
	if !selectTermuxMirrors(context.Background(), prefix, srv.Client(), func(l string) { log = append(log, l) }) {
		t.Fatalf("no mirror chosen: %v", log)
	}
	choice, ok := readTermuxMirrorChoice(prefix)
	if !ok || len(choice.Chosen) != termuxMirrorsKept {
		t.Fatalf("choice %+v", choice)
	}
	if choice.Chosen[0].Name != "fast" {
		t.Fatalf("fastest mirror is %q, want fast (log %v)", choice.Chosen[0].Name, log)
	}
	for _, m := range choice.Chosen {
		if m.Name == "stale" || m.Name == "dead" {
			t.Fatalf("picked %s", m.Name)
		}
	}
	sources, _ := os.ReadFile(filepath.Join(prefix, "etc", "apt", "sources.list"))
	if !strings.Contains(string(sources), "deb "+srv.URL+"/fast/termux-main stable main") {
		t.Fatalf("sources.list = %q", sources)
	}
	root, _ := os.ReadFile(filepath.Join(prefix, "etc", "apt", "sources.list.d", "root.list"))
	if string(root) != "deb "+srv.URL+"/fast/termux-root root stable\n" {
		t.Fatalf("root.list = %q", root)
	}
	chosenDir, _ := os.ReadDir(termuxChosenMirrors(prefix))
	if len(chosenDir) != termuxMirrorsKept {
		t.Fatalf("chosen_mirrors holds %d files", len(chosenDir))
	}
	seen := map[string]bool{}
	for _, m := range choice.Chosen {
		if seen[m.Main] {
			t.Fatalf("%s chosen twice", m.Main)
		}
		seen[m.Main] = true
	}
	// Every other definition is gone: the default, the HTTP-only one and the second listing.
	if left := termuxMirrorFiles(prefix); len(left) != termuxMirrorsKept {
		t.Fatalf("%d mirror files left, want %d: %v", len(left), termuxMirrorsKept, left)
	}

	// A termux-tools upgrade restores the list; the next setup prunes it without checking again.
	writeMirror(t, prefix, "europe", "restored", "https://unreachable.invalid")
	if !selectTermuxMirrors(context.Background(), prefix, &http.Client{Transport: failingTransport{}}, func(string) {}) {
		t.Fatal("a recorded choice was not reused")
	}
	if left := termuxMirrorFiles(prefix); len(left) != termuxMirrorsKept {
		t.Fatalf("restored mirror kept: %d files", len(left))
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("no network in this test")
}

func TestSelectTermuxMirrorsLeavesConfigAloneWhenNothingAnswers(t *testing.T) {
	prefix := t.TempDir()
	writeMirror(t, prefix, "asia", "a", "https://a.invalid")
	if selectTermuxMirrors(context.Background(), prefix, &http.Client{Transport: failingTransport{}}, func(string) {}) {
		t.Fatal("chose a mirror with no network")
	}
	if len(listTermuxMirrors(prefix)) != 1 {
		t.Fatal("mirrors removed without a choice")
	}
	if _, err := os.Stat(termuxChosenMirrors(prefix)); !os.IsNotExist(err) {
		t.Fatal("chosen_mirrors written without a choice")
	}
}

func TestReleaseDateReadsTermuxFormat(t *testing.T) {
	for _, in := range []string{"Tue, 8 Dec 2026 14:11:47 UTC", "Tue, 08 Dec 2026 14:11:47 UTC", "Tue, 8 Dec 2026 14:11:47 +0000"} {
		got, ok := releaseDate([]byte("Origin: x\nDate: " + in + "\n"))
		if !ok || got.Day() != 8 || got.Hour() != 14 {
			t.Fatalf("%q -> %v %v", in, got, ok)
		}
	}
}
