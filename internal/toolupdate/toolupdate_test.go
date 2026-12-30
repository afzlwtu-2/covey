// Tests the tool updater: versions, holds in settings files, the unmetered decision, checks against a fake registry, updates, automatic updates, and LAN copies between two devices (checksums, unsafe bundles, rollback).
package toolupdate

import (
	"archive/tar"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersions(t *testing.T) {
	for _, c := range []struct{ out, want string }{
		{"2.1.345 (Claude Code)", "2.1.345"},
		{"codex-cli 0.172.0", "0.172.0"},
		{"1.5.28", "1.5.28"},
		{"qwen 0.29.0-beta.1\n", "0.29.0-beta.1"},
		{"no version", ""},
		// agy on Android logs a timestamp before its version.
		{"ERROR: logging before google.Init: I1211 09:01:02.340863       1 server_zerog.go:66] Initialized\n1.5.28\n", "1.5.28"},
		{"I1211 09:01:02.340863 started; agy version 1.5.28 ready", "1.5.28"},
	} {
		if got := parseVersion(c.out); got != c.want {
			t.Errorf("parseVersion(%q) = %q", c.out, got)
		}
	}
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"2.1.346", "2.1.345", true}, {"2.1.345", "2.1.345", false}, {"2.10.0", "2.9.9", true},
		{"1.0.0", "1.0.0-rc.1", true}, {"1.0.0-rc.1", "1.0.0", false}, {"1.2", "1.1.9", true},
		{"", "1.0", false}, {"1.0", "", true},
	} {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%q,%q) = %v", c.a, c.b, got)
		}
	}
}

func TestSetJSONKeepsEverythingElse(t *testing.T) {
	in := `{
  "ui": {"theme": "dark"},
  "env": {"API_KEY": "secret-value"},
  "zeta": [1, 2]
}`
	out, err := setJSON([]byte(in), []string{"general", "enableAutoUpdate"}, false)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, `"API_KEY": "secret-value"`) || !strings.Contains(s, `"enableAutoUpdate": false`) {
		t.Fatalf("lost or missing: %s", s)
	}
	if strings.Index(s, `"ui"`) > strings.Index(s, `"env"`) || strings.Index(s, `"zeta"`) > strings.Index(s, `"general"`) {
		t.Fatalf("order changed: %s", s)
	}
	again, _ := setJSON(out, []string{"general", "enableAutoUpdate"}, false)
	if string(again) != s {
		t.Fatal("a second hold changed the file")
	}
	out, err = setJSON(out, []string{"env", "DISABLE_AUTOUPDATER"}, "1")
	if err != nil || !strings.Contains(string(out), `"API_KEY": "secret-value"`) || !strings.Contains(string(out), `"DISABLE_AUTOUPDATER": "1"`) {
		t.Fatalf("nested: %s %v", out, err)
	}
	if _, err := setJSON([]byte("// comment\n{}"), []string{"a"}, 1); err == nil {
		t.Fatal("a file with comments was rewritten")
	}
	if _, err := setJSON([]byte(`{"general": 3}`), []string{"general", "x"}, 1); err == nil {
		t.Fatal("a non-object was replaced")
	}
	if out, _ := setJSON(nil, []string{"autoupdate"}, false); strings.TrimSpace(string(out)) != "{\n  \"autoupdate\": false\n}" {
		t.Fatalf("empty: %q", out)
	}
}

func TestSetTOMLTop(t *testing.T) {
	in := "# my config\nmodel = \"gpt\"\n\n[profiles.x]\ncheck_for_update_on_startup = true\n"
	out, _ := setTOMLTop([]byte(in), "check_for_update_on_startup", false)
	if !strings.HasPrefix(string(out), "check_for_update_on_startup = false\n# my config") || !strings.Contains(string(out), "[profiles.x]\ncheck_for_update_on_startup = true") {
		t.Fatalf("insert: %q", out)
	}
	again, _ := setTOMLTop(out, "check_for_update_on_startup", false)
	if string(again) != string(out) {
		t.Fatal("not idempotent")
	}
	out, _ = setTOMLTop([]byte("check_for_update_on_startup = true\n[x]\n"), "check_for_update_on_startup", false)
	if string(out) != "check_for_update_on_startup = false\n[x]\n" {
		t.Fatalf("replace: %q", out)
	}
}

func TestApplyHolds(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{".claude", ".codex", ".qwen", ".config/fish", ".aisw/profiles/codex/work", ".aisw/profiles/codex/home"} {
		_ = os.MkdirAll(filepath.Join(home, d), 0o755)
	}
	_ = os.WriteFile(filepath.Join(home, ".qwen/settings.json"), []byte(`{"env":{"K":"v"}}`), 0o600)
	res := applyHolds(home, "", false)
	byWhere := map[string]HoldResult{}
	for _, r := range res {
		byWhere[strings.TrimPrefix(r.Where, home+"/")] = r
	}
	for _, w := range []string{".claude/settings.json", ".codex/config.toml", ".qwen/settings.json",
		".config/environment.d/60-covey-tool-holds.conf", ".config/fish/conf.d/covey-tool-holds.fish",
		".aisw/profiles/codex/work/config.toml", ".aisw/profiles/codex/home/config.toml"} {
		if !byWhere[w].Done {
			t.Errorf("%s: %+v", w, byWhere[w])
		}
	}
	if _, ok := byWhere[".gemini/settings.json"]; ok {
		t.Error("held a tool that was never used")
	}
	b, _ := os.ReadFile(filepath.Join(home, ".qwen/settings.json"))
	if st, _ := os.Stat(filepath.Join(home, ".qwen/settings.json")); st.Mode().Perm() != 0o600 || !strings.Contains(string(b), `"K": "v"`) {
		t.Fatalf("qwen settings: %s %v", b, st.Mode())
	}
	// A linked settings file stays a link; its target gets the hold.
	dots := filepath.Join(t.TempDir(), "claude-settings.json")
	_ = os.WriteFile(dots, []byte(`{"model":"opus"}`), 0o600)
	_ = os.Remove(filepath.Join(home, ".claude/settings.json"))
	_ = os.Symlink(dots, filepath.Join(home, ".claude/settings.json"))
	applyHolds(home, "", false)
	if fi, _ := os.Lstat(filepath.Join(home, ".claude/settings.json")); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced by a file")
	}
	if b, _ := os.ReadFile(dots); !strings.Contains(string(b), "DISABLE_AUTOUPDATER") || !strings.Contains(string(b), `"model": "opus"`) {
		t.Fatalf("link target: %s", b)
	}
	env, _ := os.ReadFile(filepath.Join(home, ".config/environment.d/60-covey-tool-holds.conf"))
	if !strings.Contains(string(env), "AGY_CLI_DISABLE_AUTO_UPDATE=1") || !strings.Contains(string(env), "DISABLE_AUTOUPDATER=1") {
		t.Fatalf("environment.d: %s", env)
	}
	fish, _ := os.ReadFile(filepath.Join(home, ".config/fish/conf.d/covey-tool-holds.fish"))
	if !strings.Contains(string(fish), `set -gx AGY_CLI_DISABLE_AUTO_UPDATE "1"`) {
		t.Fatalf("fish: %s", fish)
	}
	// Android: Termux's profile.d and fish conf.d.
	prefix := t.TempDir()
	_ = os.MkdirAll(filepath.Join(prefix, "etc"), 0o755)
	applyHolds(t.TempDir(), prefix, true)
	sh, _ := os.ReadFile(filepath.Join(prefix, "etc/profile.d/covey-tool-holds.sh"))
	if !strings.Contains(string(sh), `export DISABLE_AUTOUPDATER="1"`) {
		t.Fatalf("profile.d: %s", sh)
	}
}

func TestFreeNetwork(t *testing.T) {
	office := Settings{FreeWiFi: []string{"T3-Floor-2"}}
	for _, c := range []struct {
		n    Network
		s    Settings
		want bool
	}{
		{Network{Online: true, Metered: false}, Settings{}, true},
		{Network{Online: true, Metered: true}, Settings{}, false},
		{Network{Online: false, Metered: false}, Settings{}, false},
		{Network{Online: true, WiFi: true, SSID: "T3-Floor-2", Metered: true}, office, true},
		{Network{Online: true, WiFi: true, SSID: "Home", Metered: false}, office, false},
		{Network{Online: true, Metered: false, Device: "enp0s20f0u6"}, office, false}, // wired/tether
		{Network{Online: true, WiFi: true, Metered: false}, office, true},             // Android: no name, its flag
	} {
		if got := c.n.Free(c.s.FreeWiFi); got != c.want {
			t.Errorf("%+v %+v: %v", c.n, c.s, got)
		}
	}
}

// device is one fake device: HOME with fake CLIs, and its manager.
type device struct {
	home string
	m    *Manager
}

func script(t *testing.T, path, version string) {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	// `update` rewrites the program as the next version, like a CLI's own updater.
	body := "#!/bin/sh\nif [ \"$1\" = update ]; then\n  [ -f \"$0.fail\" ] && { echo 'network down' >&2; exit 1; }\n  sed -i 's/^V=.*/V=" + "\"9.9.9\"/' \"$0\"; exit 0\nfi\nV=\"" + version + "\"\necho \"$V (fake)\"\n"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func newDevice(t *testing.T, registry *httptest.Server, free bool) *device {
	t.Helper()
	home := t.TempDir()
	bin := filepath.Join(home, ".local/bin")
	_ = os.MkdirAll(bin, 0o755)
	m := New(t.TempDir(), func() []string {
		return []string{"HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin"}
	}, "")
	m.Android = false
	m.Network = func() Network { return Network{Online: true, Metered: !free} }
	if registry != nil {
		target, _ := url.Parse(registry.URL)
		m.HTTP = &http.Client{Transport: rewrite{target}}
	}
	return &device{home: home, m: m}
}

// rewrite sends every request to the test server, keeping the path.
type rewrite struct{ to *url.URL }

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = r.to.Scheme, r.to.Host
	return http.DefaultTransport.RoundTrip(req)
}

func fakeRegistry(latest map[string]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.EscapedPath()
		switch {
		case strings.HasSuffix(p, "claude-code-releases/stable"):
			_, _ = w.Write([]byte(latest["claude-stable"] + "\n"))
		case strings.HasSuffix(p, "claude-code-releases/latest"):
			_, _ = w.Write([]byte(firstNonEmpty(latest["claude-native"], latest["claude"]) + "\n"))
		case strings.Contains(p, "claude-code"):
			_ = json.NewEncoder(w).Encode(map[string]string{"version": latest["claude"]})
		case strings.Contains(p, "antigravity-cli"):
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("# Changelog\n\n## " + latest["agy"] + "\n- things\n## 1.0.0\n"))
		default:
			http.NotFound(w, r)
		}
	}))
}

func tool(s Status, id string) ToolStatus {
	for _, t := range s.Tools {
		if t.ID == id {
			return t
		}
	}
	return ToolStatus{}
}

func TestCheckUpdateAndAuto(t *testing.T) {
	reg := fakeRegistry(map[string]string{"claude": "9.9.9", "agy": "2.0.0"})
	defer reg.Close()
	d := newDevice(t, reg, false)
	script(t, filepath.Join(d.home, ".local/bin/claude"), "2.1.345")
	script(t, filepath.Join(d.home, ".local/bin/agy"), "2.0.0")
	ctx := context.Background()

	st := d.m.Check(ctx)
	c, a := tool(st, "claude"), tool(st, "agy")
	if c.Installed != "2.1.345" || c.Latest != "9.9.9" || !c.Update || c.State != "available" || c.Kind != KindBinary {
		t.Fatalf("claude: %+v", c)
	}
	if a.Installed != "2.0.0" || a.Latest != "2.0.0" || a.Update || a.State != "current" {
		t.Fatalf("agy: %+v", a)
	}
	if tool(st, "codex").ID != "" || tool(st, "termux").ID != "" {
		t.Fatal("listed a tool that is not installed, or Termux on Linux")
	}
	if !strings.Contains(st.Plan, "1 update waits for an unmetered network") {
		t.Fatalf("plan: %q", st.Plan)
	}

	// Metered: nothing installs by itself.
	d.m.autoUpdate(ctx)
	if v := tool(d.m.Status(), "claude"); v.Installed != "2.1.345" {
		t.Fatalf("updated on a metered network: %+v", v)
	}
	// A chat on it: wait. Unmetered and free: install.
	d.m.Network = func() Network { return Network{Online: true, Metered: false} }
	d.m.Busy = func(id string) bool { return id == "claude" }
	d.m.autoUpdate(ctx)
	if v := tool(d.m.Status(), "claude"); v.Installed != "2.1.345" {
		t.Fatalf("replaced under a running chat: %+v", v)
	}
	d.m.Busy = nil
	off := false
	_ = d.m.SaveSettings(Settings{Auto: &off})
	d.m.autoUpdate(ctx)
	if v := tool(d.m.Status(), "claude"); v.Installed != "2.1.345" {
		t.Fatal("updated with automatic updates off")
	}
	_ = d.m.SaveSettings(Settings{})
	var told []string
	d.m.OnUpdated = func(ts ToolStatus) { told = append(told, ts.ID+" "+ts.Installed) }
	d.m.autoUpdate(ctx)
	v := tool(d.m.Status(), "claude")
	if v.Installed != "9.9.9" || v.State != "updated" || v.Update || len(told) != 1 {
		t.Fatalf("after update: %+v %v", v, told)
	}

	// A failing update is reported and not retried by itself for the same version.
	reg2 := fakeRegistry(map[string]string{"claude": "9.9.10", "agy": "2.0.0"})
	defer reg2.Close()
	target, _ := url.Parse(reg2.URL)
	d.m.HTTP = &http.Client{Transport: rewrite{target}}
	_ = os.WriteFile(filepath.Join(d.home, ".local/bin/claude.fail"), nil, 0o600)
	d.m.Check(ctx)
	if err := d.m.Update(ctx, "claude"); err == nil || !strings.Contains(err.Error(), "network down") {
		t.Fatalf("failing update: %v", err)
	}
	if v := tool(d.m.Check(ctx), "claude"); v.State != "failed" || !strings.Contains(v.Error, "network down") {
		t.Fatalf("failed state: %+v", v)
	}
}

// lanPeers connects device b to device a's API, as a LAN-only peer would.
type lanPeers struct {
	srv  *httptest.Server
	name string
}

// peerServer serves a device's updates API the way its Covey agent does to paired devices,
// which answer a request without the protocol version with 426.
func peerServer(m *Manager, wrap func(http.ResponseWriter, *http.Request) http.ResponseWriter) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Covey-Version") != "1" {
			http.Error(w, `{"code":"unsupported_protocol_version"}`, http.StatusUpgradeRequired)
			return
		}
		if wrap != nil {
			w = wrap(w, r)
		}
		m.Mount(http.NotFoundHandler()).ServeHTTP(w, r)
	}))
}

func (l lanPeers) Peers() []Peer { return []Peer{{ID: "a", Name: l.name}} }
func (l lanPeers) Client(string) *http.Client {
	target, _ := url.Parse(l.srv.URL)
	return &http.Client{Transport: rewrite{target}}
}

func TestCopyFromPeerOnTheLAN(t *testing.T) {
	reg := fakeRegistry(map[string]string{"claude": "1.0.0", "agy": "2.0.0"})
	defer reg.Close()
	ctx := context.Background()
	a := newDevice(t, reg, false)
	script(t, filepath.Join(a.home, ".local/bin/agy"), "2.0.0")
	a.m.Check(ctx)
	var tamper bool
	bad := peerServer(a.m, func(w http.ResponseWriter, r *http.Request) http.ResponseWriter {
		if tamper && strings.Contains(r.URL.Path, "/bundle/") {
			return wrongSum{w}
		}
		return w
	})
	defer bad.Close()

	// b is metered, with an older agy: it copies from a instead of downloading.
	b := newDevice(t, reg, false)
	script(t, filepath.Join(b.home, ".local/bin/agy"), "1.0.0")
	b.m.Peers = lanPeers{srv: bad, name: "POCO"}
	b.m.Check(ctx)
	b.m.findPeers(ctx)
	v := tool(b.m.Status(), "agy")
	if v.Peer != "POCO" || !v.Update {
		t.Fatalf("peer not found: %+v", v)
	}
	if !strings.Contains(b.m.Status().Plan, "copying from POCO") {
		t.Fatalf("plan: %s", b.m.Status().Plan)
	}

	// A corrupted copy is refused and nothing changes.
	tamper = true
	if err := b.m.Update(ctx, "agy"); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("tampered: %v", err)
	}
	if out, _ := os.ReadFile(filepath.Join(b.home, ".local/bin/agy")); !strings.Contains(string(out), `V="1.0.0"`) {
		t.Fatal("a corrupted copy replaced the program")
	}
	// The failed peer is forgotten: automatic updates do not retry it every few minutes.
	if v := tool(b.m.Status(), "agy"); v.Peer != "" || v.PeerID != "" {
		t.Fatalf("failed peer kept: %+v", v)
	}

	// The real copy: metered network, automatic, verified by running it.
	tamper = false
	b.m.findPeers(ctx)
	b.m.autoUpdate(ctx)
	v = tool(b.m.Status(), "agy")
	if v.Installed != "2.0.0" || v.State != "updated" {
		t.Fatalf("after copy: %+v", v)
	}
	if entries, _ := os.ReadDir(filepath.Join(b.home, ".cache", "covey-toolupdate", "backup", "agy")); len(entries) != 0 {
		t.Fatal("backup left behind")
	}
	// Staged under HOME (a rename into HOME fails across mount points on Android).
	if entries, _ := os.ReadDir(filepath.Join(b.home, ".cache", "covey-toolupdate", "stage")); len(entries) != 0 {
		t.Fatal("stage left behind")
	}
}

// Update now looks for a copy on the LAN before downloading, and a copy older than the
// newest release still counts as updated.
func TestUpdateNowCopiesFromPeer(t *testing.T) {
	ctx := context.Background()
	regA := fakeRegistry(map[string]string{"agy": "2.0.0"})
	defer regA.Close()
	a := newDevice(t, regA, false)
	script(t, filepath.Join(a.home, ".local/bin/agy"), "2.0.0")
	a.m.Check(ctx)
	srv := peerServer(a.m, nil)
	defer srv.Close()

	regB := fakeRegistry(map[string]string{"agy": "3.0.0"})
	defer regB.Close()
	b := newDevice(t, regB, false) // metered
	script(t, filepath.Join(b.home, ".local/bin/agy"), "1.0.0")
	b.m.Peers = lanPeers{srv: srv, name: "POCO"}
	if v := tool(b.m.Check(ctx), "agy"); v.Peer != "" || !v.Update {
		t.Fatalf("before: %+v", v)
	}
	if err := b.m.Update(ctx, "agy"); err != nil {
		t.Fatal(err)
	}
	v := tool(b.m.Status(), "agy")
	// The program's own updater would have made it 9.9.9: 2.0.0 came from the peer.
	if v.Installed != "2.0.0" || v.State != "updated" {
		t.Fatalf("after Update now: %+v", v)
	}
}

// A failed copy on an unmetered network downloads the update instead.
func TestFailedCopyDownloadsWhenFree(t *testing.T) {
	ctx := context.Background()
	regA := fakeRegistry(map[string]string{"agy": "2.0.0"})
	defer regA.Close()
	a := newDevice(t, regA, false)
	script(t, filepath.Join(a.home, ".local/bin/agy"), "2.0.0")
	a.m.Check(ctx)
	bad := peerServer(a.m, func(w http.ResponseWriter, r *http.Request) http.ResponseWriter {
		if strings.Contains(r.URL.Path, "/bundle/") {
			return wrongSum{w}
		}
		return w
	})
	defer bad.Close()

	regB := fakeRegistry(map[string]string{"agy": "9.9.9"})
	defer regB.Close()
	b := newDevice(t, regB, true) // unmetered
	script(t, filepath.Join(b.home, ".local/bin/agy"), "1.0.0")
	b.m.Peers = lanPeers{srv: bad, name: "POCO"}
	b.m.Check(ctx)
	b.m.findPeers(ctx)
	if err := b.m.Update(ctx, "agy"); err != nil {
		t.Fatalf("download after a failed copy: %v", err)
	}
	if v := tool(b.m.Status(), "agy"); v.Installed != "9.9.9" || v.State != "updated" || v.Peer != "" {
		t.Fatalf("after: %+v", v)
	}
}

// wrongSum announces a checksum the bytes do not have.
type wrongSum struct{ http.ResponseWriter }

func (w wrongSum) WriteHeader(code int) {
	w.Header().Set("X-Covey-XXH64", "0000000000000000")
	w.ResponseWriter.WriteHeader(code)
}

func (w wrongSum) Write(b []byte) (int, error) {
	w.Header().Set("X-Covey-XXH64", "0000000000000000")
	return w.ResponseWriter.Write(b)
}

func TestSwapInRollsBack(t *testing.T) {
	home, stage := t.TempDir(), t.TempDir()
	_ = os.MkdirAll(filepath.Join(home, ".local/bin"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".local/bin/agy"), []byte("old"), 0o755)
	_ = os.MkdirAll(filepath.Join(stage, ".local/bin"), 0o755)
	_ = os.WriteFile(filepath.Join(stage, ".local/bin/agy"), []byte("new"), 0o755)
	_ = os.MkdirAll(filepath.Join(stage, "newdir"), 0o755)
	man := bundleManifest{Tool: "agy", Version: "2", Paths: []string{".local/bin/agy", "newdir"}}
	err := swapIn(man, stage, home, filepath.Join(t.TempDir(), "bak"), func() error { return os.ErrInvalid })
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".local/bin/agy")); string(b) != "old" {
		t.Fatalf("not restored: %q", b)
	}
	if _, err := os.Stat(filepath.Join(home, "newdir")); err == nil {
		t.Fatal("new path left after rollback")
	}
}

func TestUnsafeBundlesAreRefused(t *testing.T) {
	home := t.TempDir()
	build := func(entries func(tw *tar.Writer)) string {
		p := filepath.Join(t.TempDir(), "b.tar")
		f, _ := os.Create(p)
		tw := tar.NewWriter(f)
		mb, _ := json.Marshal(bundleManifest{Tool: "agy", Version: "2", Paths: []string{".local/bin"}})
		_ = tw.WriteHeader(&tar.Header{Name: manifestName, Mode: 0o600, Size: int64(len(mb)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(mb)
		entries(tw)
		_ = tw.Close()
		_ = f.Close()
		return p
	}
	for name, entries := range map[string]func(*tar.Writer){
		"escape": func(tw *tar.Writer) {
			_ = tw.WriteHeader(&tar.Header{Name: ".local/bin/../../../evil", Mode: 0o600, Typeflag: tar.TypeReg})
		},
		"outside manifest": func(tw *tar.Writer) {
			_ = tw.WriteHeader(&tar.Header{Name: ".ssh/authorized_keys", Mode: 0o600, Typeflag: tar.TypeReg})
		},
		"absolute link": func(tw *tar.Writer) {
			_ = tw.WriteHeader(&tar.Header{Name: ".local/bin/x", Linkname: "/etc/passwd", Typeflag: tar.TypeSymlink})
		},
		"relative link out": func(tw *tar.Writer) {
			_ = tw.WriteHeader(&tar.Header{Name: ".local/bin/x", Linkname: "../../../../etc", Typeflag: tar.TypeSymlink})
		},
	} {
		if _, err := extractBundle(build(entries), filepath.Join(t.TempDir(), "stage"), home); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	ok := build(func(tw *tar.Writer) {
		_ = tw.WriteHeader(&tar.Header{Name: ".local/bin/agy", Linkname: homeMarker + ".local/lib/agy/agy", Typeflag: tar.TypeSymlink})
	})
	stage := filepath.Join(t.TempDir(), "stage")
	if _, err := extractBundle(ok, stage, home); err != nil {
		t.Fatal(err)
	}
	if l, _ := os.Readlink(filepath.Join(stage, ".local/bin/agy")); l != filepath.Join(home, ".local/lib/agy/agy") {
		t.Fatalf("link: %s", l)
	}
}

func TestAPI(t *testing.T) {
	d := newDevice(t, nil, false)
	h := d.m.Mount(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	do := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	if w := do("GET", "/v1/chat/sessions", ""); w.Code != http.StatusTeapot {
		t.Fatal("chat requests must pass through")
	}
	if w := do("GET", Prefix, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"plan"`) {
		t.Fatalf("status: %d %s", w.Code, w.Body)
	}
	if w := do("PUT", Prefix+"/settings", `{"free_wifi":["T3-Floor-2"],"auto":false}`); w.Code != 200 || !strings.Contains(w.Body.String(), "T3-Floor-2") {
		t.Fatalf("settings: %d %s", w.Code, w.Body)
	}
	if w := do("PUT", Prefix+"/settings", `{"free_wifi":[""]}`); w.Code != 400 {
		t.Fatalf("empty name: %d", w.Code)
	}
	if w := do("GET", Prefix+"/deb/..%2Fstatus.json", ""); w.Code == 200 {
		t.Fatal("served a file outside the package folder")
	}
	if w := do("POST", Prefix+"/tools/nope", ""); w.Code != 404 {
		t.Fatalf("unknown tool: %d", w.Code)
	}
}

func TestCommandUsesOnlyTheAgentsPath(t *testing.T) {
	// A program on this process's PATH but not the agents' must never run (it would be the
	// developer's or the app's own copy, not the device's).
	outside := t.TempDir()
	script(t, filepath.Join(outside, "claude"), "6.6.6")
	t.Setenv("PATH", outside+":"+os.Getenv("PATH"))
	d := newDevice(t, nil, true)
	out, err := d.m.output(context.Background(), d.m.environ(), "claude", "--version")
	if err == nil || strings.Contains(out, "6.6.6") {
		t.Fatalf("ran a program outside the agents' PATH: %q %v", out, err)
	}
	script(t, filepath.Join(d.home, ".local/bin/claude"), "1.2.3")
	if out, err := d.m.output(context.Background(), d.m.environ(), "claude", "--version"); err != nil || !strings.Contains(out, "1.2.3") {
		t.Fatalf("agents' program: %q %v", out, err)
	}
}

// On Android, Claude's glibc build runs from a wrapper script; its updater leaves the new
// version beside the old one, and Covey points the wrapper at it.
func TestClaudeWrapperFollowsItsUpdate(t *testing.T) {
	reg := fakeRegistry(map[string]string{"claude": "2.1.341", "claude-native": "2.1.345", "claude-stable": "2.1.332"})
	defer reg.Close()
	d := newDevice(t, reg, true)
	versions := filepath.Join(d.home, ".local/share/claude/versions")
	_ = os.MkdirAll(versions, 0o755)
	// Each version prints itself; `update` leaves the next version (2.1.345) in the folder.
	next := "#!/bin/sh\necho \"2.1.345 (Claude Code)\"\n"
	ver := "#!/bin/sh\nif [ \"$1\" = update ]; then printf '%s' '" + next + "' > \"$(dirname \"$0\")/2.1.345\"; chmod 755 \"$(dirname \"$0\")/2.1.345\"; exit 0; fi\necho \"2.1.340 (Claude Code)\"\n"
	_ = os.WriteFile(filepath.Join(versions, "2.1.340"), []byte(ver), 0o755)
	wrapper := filepath.Join(d.home, ".local/bin/claude")
	_ = os.WriteFile(wrapper, []byte("#!/bin/sh\n# Upgrade by replacing ~/.local/share/claude/versions/<version>\nunset LD_PRELOAD\nexec \"$HOME/.local/share/claude/versions/2.1.340\" \"$@\"\n"), 0o755)
	ctx := context.Background()

	c := tool(d.m.Check(ctx), "claude")
	if c.Kind != KindNative || c.Wrapper != wrapper || c.Installed != "2.1.340" || c.Latest != "2.1.345" || !c.Update {
		t.Fatalf("check: %+v", c)
	}
	if err := d.m.Update(ctx, "claude"); err != nil {
		t.Fatal(err)
	}
	c = tool(d.m.Status(), "claude")
	if c.Installed != "2.1.345" || c.State != "updated" || c.Update {
		t.Fatalf("after: %+v", c)
	}
	if b, _ := os.ReadFile(wrapper); !strings.Contains(string(b), "versions/2.1.345\"") || !strings.Contains(string(b), "unset LD_PRELOAD") {
		t.Fatalf("wrapper: %s", b)
	}
	// Older versions are freed; the previous one stays to go back to.
	_ = os.WriteFile(filepath.Join(versions, "2.1.300"), []byte("#!/bin/sh\necho 2.1.300\n"), 0o755)
	_ = os.WriteFile(filepath.Join(versions, "2.1.347"), []byte("#!/bin/sh\necho '2.1.347 (Claude Code)'\n"), 0o755)
	if err := d.m.retargetWrapper(ctx, d.m.environ(), tool(d.m.Check(ctx), "claude")); err != nil {
		t.Fatal(err)
	}
	for v, want := range map[string]bool{"2.1.300": false, "2.1.340": false, "2.1.345": true, "2.1.347": true} {
		if _, err := os.Stat(filepath.Join(versions, v)); (err == nil) != want {
			t.Errorf("%s kept=%v", v, err == nil)
		}
	}
	_ = os.Remove(filepath.Join(versions, "2.1.347"))
	_ = editFile(wrapper, func(b []byte) ([]byte, error) {
		return []byte(strings.ReplaceAll(string(b), "versions/2.1.347", "versions/2.1.345")), nil
	})
	c = tool(d.m.Check(ctx), "claude")
	// The files a paired device on the LAN gets: the version and the wrapper.
	if fp := footprint(Tools[0], c.Kind, c.Path, d.home); len(fp) != 2 || fp[0] != filepath.Join(versions, "2.1.345") || fp[1] != wrapper {
		t.Fatalf("footprint: %v", fp)
	}

	// A version that does not start: the wrapper keeps the one that works.
	_ = os.WriteFile(filepath.Join(versions, "2.1.346"), []byte("#!/bin/sh\necho 'GLIBC_2.40 not found' >&2\nexit 1\n"), 0o755)
	ts := tool(d.m.Status(), "claude")
	if err := d.m.retargetWrapper(ctx, d.m.environ(), ts); err == nil || !strings.Contains(err.Error(), "did not start") {
		t.Fatalf("broken version: %v", err)
	}
	if b, _ := os.ReadFile(wrapper); !strings.Contains(string(b), "versions/2.1.345\"") {
		t.Fatalf("not rolled back: %s", b)
	}

	// The owner's channel decides what "newest" is.
	_ = os.MkdirAll(filepath.Join(d.home, ".claude"), 0o755)
	_ = os.WriteFile(filepath.Join(d.home, ".claude/settings.json"), []byte(`{"autoUpdatesChannel":"stable"}`), 0o600)
	if c := tool(d.m.Check(ctx), "claude"); c.Latest != "2.1.332" || c.Update {
		t.Fatalf("stable channel: %+v", c)
	}
}
