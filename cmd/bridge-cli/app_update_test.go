package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cespare/xxhash/v2"
)

type tarEntry struct {
	name string
	body string
	typ  byte
	mode int64
}

func bundleArchive(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: e.mode, Size: int64(len(e.body))}
		if e.typ == tar.TypeDir || e.typ == tar.TypeSymlink {
			hdr.Size = 0
			hdr.Linkname = e.body
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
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

func versionJSON(v string) string {
	return fmt.Sprintf(`{"app_name":"devicebridge","version":%q,"build_number":"1","package_name":"devicebridge"}`, v)
}

func goodBundle(t *testing.T, version string) []byte {
	return bundleArchive(t, []tarEntry{
		{name: "devicebridge/", typ: tar.TypeDir, mode: 0o755},
		{name: "devicebridge/devicebridge", body: "app " + version, typ: tar.TypeReg, mode: 0o755},
		{name: "devicebridge/bridge-agent", body: "agent " + version, typ: tar.TypeReg, mode: 0o755},
		{name: "devicebridge/bridge-cli", body: "cli " + version, typ: tar.TypeReg, mode: 0o755},
		{name: "devicebridge/data/flutter_assets/version.json", body: versionJSON(version), typ: tar.TypeReg, mode: 0o644},
	})
}

func installedBundle(t *testing.T, root, version string) string {
	t.Helper()
	dir := filepath.Join(root, "app")
	for name, body := range map[string]string{
		"devicebridge":                     "app old",
		"data/flutter_assets/version.json": versionJSON(version),
	} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// releaseServer serves /releases/latest and the release assets like GitHub.
func releaseServer(t *testing.T, version string, archive []byte, sum string) {
	t.Helper()
	asset, err := linuxBundleAsset(runtime.GOARCH)
	if err != nil {
		t.Skip(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases/tag/v"+version, http.StatusFound)
	})
	mux.HandleFunc("/releases/download/v"+version+"/CHECKSUMS.xxh64", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "0123456789abcdef  other.apk\n%s  %s\n", sum, asset)
	})
	mux.HandleFunc("/releases/download/v"+version+"/"+asset, func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, asset, time.Time{}, bytes.NewReader(archive))
	})
	mux.HandleFunc("/v"+version+"/app/assets/CHANGELOG.md", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "## %s\n\n- Linux updates\n", version)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	oldBase, oldRaw := updateBase, updateRawBase
	updateBase, updateRawBase = srv.URL, srv.URL
	t.Cleanup(func() { updateBase, updateRawBase = oldBase, oldRaw })
}

func TestLinuxUpdateInstallsVerifiedBundle(t *testing.T) {
	archive := goodBundle(t, "1.0.18")
	releaseServer(t, "1.0.18", archive, fmt.Sprintf("%016x", xxhash.Sum64(archive)))
	root := t.TempDir()
	dir := installedBundle(t, root, "1.0.11")
	ctx := context.Background()
	check, err := checkLinuxUpdate(ctx, http.DefaultClient, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if check.Installed != "1.0.11" || check.Available == nil || check.Available.Version != "1.0.18" || !check.Installable {
		t.Fatalf("check %+v %+v", check, check.Available)
	}
	if check.Available.Bytes != int64(len(archive)) || !strings.Contains(check.Available.Changelog, "Linux updates") {
		t.Fatalf("release %+v", check.Available)
	}
	if err := installLinuxBundle(ctx, http.DefaultClient, dir, *check.Available); err != nil {
		t.Fatal(err)
	}
	if v, _ := bundleVersion(dir); v != "1.0.18" {
		t.Fatalf("installed %s", v)
	}
	if v, _ := bundleVersion(dir + ".previous"); v != "1.0.11" {
		t.Fatalf("previous %s", v)
	}
	if info, err := os.Stat(filepath.Join(dir, "bridge-agent")); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("agent %v %v", info, err)
	}
	leftovers, _ := filepath.Glob(filepath.Join(root, ".covey-update-*"))
	if len(leftovers) != 0 {
		t.Fatalf("staging left behind: %v", leftovers)
	}
	again, err := checkLinuxUpdate(ctx, http.DefaultClient, dir, "")
	if err != nil || again.Available != nil {
		t.Fatalf("after install: %+v %v", again, err)
	}

	// The agent service binaries in STATE/bin follow the bundle.
	state := t.TempDir()
	bin := filepath.Join(state, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "bridge-agent"), []byte("agent old"), 0o755); err != nil {
		t.Fatal(err)
	}
	updated, err := refreshAgentBinaries(state, dir)
	if err != nil || len(updated) != 1 || updated[0] != "bridge-agent" {
		t.Fatalf("agent refresh %v %v", updated, err)
	}
	if data, _ := os.ReadFile(filepath.Join(bin, "bridge-agent")); string(data) != "agent 1.0.18" {
		t.Fatalf("agent binary %q", data)
	}
}

func TestLinuxUpdateRejectsBadChecksum(t *testing.T) {
	archive := goodBundle(t, "1.0.18")
	releaseServer(t, "1.0.18", archive, "0000000000000000")
	dir := installedBundle(t, t.TempDir(), "1.0.11")
	check, err := checkLinuxUpdate(context.Background(), http.DefaultClient, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	err = installLinuxBundle(context.Background(), http.DefaultClient, dir, *check.Available)
	if err == nil || !strings.Contains(err.Error(), "XXH64") {
		t.Fatalf("expected an XXH64 failure, got %v", err)
	}
	if v, _ := bundleVersion(dir); v != "1.0.11" {
		t.Fatalf("installed bundle changed to %s", v)
	}
}

func TestUnpackBundleRejectsUnsafeEntries(t *testing.T) {
	for name, entries := range map[string][]tarEntry{
		"escape":   {{name: "devicebridge/../evil", body: "x", typ: tar.TypeReg, mode: 0o644}},
		"outside":  {{name: "other/file", body: "x", typ: tar.TypeReg, mode: 0o644}},
		"symlink":  {{name: "devicebridge/lib", body: "/etc", typ: tar.TypeSymlink, mode: 0o777}},
		"absolute": {{name: "/devicebridge/x", body: "x", typ: tar.TypeReg, mode: 0o644}},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			archive := filepath.Join(root, "a.tar.gz")
			if err := os.WriteFile(archive, bundleArchive(t, entries), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := unpackBundle(archive, filepath.Join(root, "out")); err == nil {
				t.Fatal("unsafe archive unpacked")
			}
			if _, err := os.Stat(filepath.Join(root, "evil")); err == nil {
				t.Fatal("wrote outside the destination")
			}
		})
	}
}

func TestUpdateHelpers(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"1.0.18", "1.0.17", 1}, {"1.0.9", "1.0.10", -1}, {"1.1", "1.1.0", 0}, {"2.0.0", "0", 1}} {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Errorf("compare(%s,%s)=%d", c.a, c.b, got)
		}
	}
	sum, err := checksumFor("AbCdEf0123456789 *covey-linux-x86_64.tar.gz\n", "covey-linux-x86_64.tar.gz")
	if err != nil || sum != "abcdef0123456789" {
		t.Fatalf("%s %v", sum, err)
	}
	if _, err := checksumFor("abcdef0123456789  covey-linux-x86_64.tar.gz.bak\n", "covey-linux-x86_64.tar.gz"); err == nil {
		t.Fatal("matched a different asset")
	}
	if ok, reason := bundleInstallable("/src/app/build/linux/x64/release/bundle"); ok || reason == "" {
		t.Fatal("a missing bundle should not be installable")
	}
}
