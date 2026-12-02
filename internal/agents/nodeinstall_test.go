package agents

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type tarEntry struct {
	name, link string
	body       string
	typ        byte
	mode       int64
}

func makeTarGz(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Typeflag: typ, Mode: e.mode, Linkname: e.link, Size: int64(len(e.body))}
		if typ != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := io.WriteString(tw, e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// nodeDist serves a fake nodejs.org/dist with one v22 LTS release.
func nodeDist(t *testing.T, archive []byte, sumOverride string) *httptest.Server {
	t.Helper()
	sum := sha256.Sum256(archive)
	hexSum := hex.EncodeToString(sum[:])
	if sumOverride != "" {
		hexSum = sumOverride
	}
	name := "node-v22.9.0-linux-x64.tar.gz"
	mux := http.NewServeMux()
	mux.HandleFunc("/index.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"version":"v23.1.0","lts":false},{"version":"v22.9.0","lts":"Jod"},{"version":"v20.1.0","lts":"Iron"}]`)
	})
	mux.HandleFunc("/v22.9.0/SHASUMS256.txt", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s  %s\n", hexSum, name)
	})
	mux.HandleFunc("/v22.9.0/"+name, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(archive) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

var goodNode = []tarEntry{
	{name: "node-v22.9.0-linux-x64/", typ: tar.TypeDir, mode: 0o755},
	{name: "node-v22.9.0-linux-x64/bin/", typ: tar.TypeDir, mode: 0o755},
	{name: "node-v22.9.0-linux-x64/bin/node", body: "#!/bin/sh\necho v22.9.0\n", mode: 0o755},
	{name: "node-v22.9.0-linux-x64/lib/node_modules/npm/bin/npm-cli.js", body: "x", mode: 0o644},
	{name: "node-v22.9.0-linux-x64/bin/npm", typ: tar.TypeSymlink, link: "../lib/node_modules/npm/bin/npm-cli.js"},
}

func TestInstallNodeVerifiesAndUnpacks(t *testing.T) {
	srv := nodeDist(t, makeTarGz(t, goodNode), "")
	dest := filepath.Join(t.TempDir(), "node")
	var log bytes.Buffer
	if err := installNode(context.Background(), srv.URL, "x64", dest, &log); err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	st, err := os.Stat(filepath.Join(dest, "bin", "node"))
	if err != nil || st.Mode()&0o111 == 0 {
		t.Fatalf("bin/node: %v %v", st, err)
	}
	if target, err := os.Readlink(filepath.Join(dest, "bin", "npm")); err != nil || target != "../lib/node_modules/npm/bin/npm-cli.js" {
		t.Fatalf("npm link: %q %v", target, err)
	}
	if !strings.Contains(log.String(), "v22.9.0") {
		t.Fatalf("log: %s", log.String())
	}
}

func TestInstallNodeRefusesBadArchives(t *testing.T) {
	cases := map[string]struct {
		archive []byte
		sum     string
		want    string
	}{
		"wrong checksum": {archive: nil, sum: strings.Repeat("0", 64), want: "published checksum"},
		"path escape": {archive: makeTarGz(t, []tarEntry{
			{name: "node-v22.9.0-linux-x64/", typ: tar.TypeDir, mode: 0o755},
			{name: "node-v22.9.0-linux-x64/../../evil", body: "x", mode: 0o644},
		}), want: "escapes"},
		"link escape": {archive: makeTarGz(t, []tarEntry{
			{name: "node-v22.9.0-linux-x64/", typ: tar.TypeDir, mode: 0o755},
			{name: "node-v22.9.0-linux-x64/bin", typ: tar.TypeSymlink, link: "../../../etc"},
		}), want: "leaves the folder"},
		"no node binary": {archive: makeTarGz(t, []tarEntry{
			{name: "node-v22.9.0-linux-x64/readme", body: "x", mode: 0o644},
		}), want: "no bin/node"},
	}
	for name, c := range cases {
		archive := c.archive
		if archive == nil {
			archive = makeTarGz(t, goodNode)
		}
		srv := nodeDist(t, archive, c.sum)
		parent := t.TempDir()
		dest := filepath.Join(parent, "node")
		err := installNode(context.Background(), srv.URL, "x64", dest, io.Discard)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
		if _, e := os.Stat(dest); e == nil {
			t.Errorf("%s: left a Node install behind", name)
		}
		if _, e := os.Stat(filepath.Join(parent, "evil")); e == nil {
			t.Errorf("%s: wrote outside the folder", name)
		}
	}
}

func TestPrivateNodeComesFirstOnThePath(t *testing.T) {
	r := newSetupRig(t, "linux", npmProviders)
	fakeBin(t, r.bin, "node", "echo v18.0.0")
	if got := envValue(r.m.launchEnv(), "PATH"); strings.Contains(got, filepath.Join("tools", "node")+string(os.PathSeparator)) {
		t.Fatalf("no private Node yet: %s", got)
	}
	fakeBin(t, r.m.nodeBin(), "node", "echo v22.9.0")
	got := envValue(r.m.launchEnv(), "PATH")
	if !strings.HasPrefix(got, r.m.nodeBin()+string(os.PathListSeparator)) {
		t.Fatalf("private Node must lead the PATH: %s", got)
	}
}

func TestAutoSetupPicksAgentsByPlatform(t *testing.T) {
	// A computer that already has the Claude and Codex tools gets their adapters.
	r := newSetupRig(t, "linux", npmProviders)
	toolsEnv(r)
	fakeBin(t, r.bin, "node", "echo v22.3.0")
	fakeBin(t, r.bin, "npm", "exit 0")
	fakeBin(t, r.bin, "claude", "exit 0")
	fakeBin(t, r.bin, "codex", "exit 0")
	on := true
	if _, err := r.m.UpdateSetup(context.Background(), SetupUpdate{Enabled: &on, Auto: true}); err != nil {
		t.Fatal(err)
	}
	var installed []string
	for _, id := range []string{"claude", "codex"} {
		r.waitJob(t, id)
		installed = append(installed, id)
	}
	if !slices.Equal(installed, []string{"claude", "codex"}) {
		t.Fatal(installed)
	}
	for _, p := range r.m.Setup(context.Background()).Providers {
		if (p.ID == "qwen" || p.ID == "gemini") && p.Job != nil {
			t.Fatalf("%s must not install by itself on a computer: %+v", p.ID, p.Job)
		}
	}
	// A choice the user already made is never overridden.
	r2 := newSetupRig(t, "linux", npmProviders)
	toolsEnv(r2)
	fakeBin(t, r2.bin, "node", "echo v22.3.0")
	fakeBin(t, r2.bin, "npm", "exit 0")
	fakeBin(t, r2.bin, "claude", "exit 0")
	if _, err := r2.m.UpdateSetup(context.Background(), SetupUpdate{Enabled: &on, Providers: map[string]bool{"claude": false}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r2.m.UpdateSetup(context.Background(), SetupUpdate{Auto: true}); err != nil {
		t.Fatal(err)
	}
	for _, p := range r2.m.Setup(context.Background()).Providers {
		if p.ID == "claude" && (p.Enabled || p.Job != nil) {
			t.Fatalf("auto setup overrode the user's choice: %+v", p)
		}
	}
}

func TestAutoSetupOnAPhoneTakesQwenWhenTermuxIsReady(t *testing.T) {
	r := newSetupRig(t, "android", npmProviders)
	toolsEnv(r)
	fakeBin(t, r.bin, "apt-get", "exit 0")
	fakeBin(t, r.bin, "node", "echo v22.3.0")
	fakeBin(t, r.bin, "npm", "exit 0")
	on := true
	if _, err := r.m.UpdateSetup(context.Background(), SetupUpdate{Enabled: &on, Auto: true}); err != nil {
		t.Fatal(err)
	}
	r.waitJob(t, "qwen")
	for _, p := range r.m.Setup(context.Background()).Providers {
		if p.ID != "qwen" && p.Job != nil {
			t.Fatalf("only qwen installs by itself on Android: %s", p.ID)
		}
	}
}

// toolsEnv gives a rig the environment the install fakes expect.
func toolsEnv(r *setupRig) {
	r.m.opts.Env = func() []string {
		return []string{"PATH=" + r.bin, "HOME=" + r.bin, "COVEY_TEST_TOOLS=" + r.m.toolsBin()}
	}
}
