package archive

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func tree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || p == root {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		kind := "f"
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, _ := os.Readlink(p)
			kind = "l->" + target
		case info.IsDir():
			kind = "d"
		default:
			data, _ := os.ReadFile(p)
			kind = "f:" + string(data)
		}
		out = append(out, rel+" "+kind)
		return nil
	})
	sort.Strings(out)
	return out
}

func fixture(t *testing.T) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "Project")
	os.MkdirAll(filepath.Join(src, "sub", "deep"), 0o755)
	os.WriteFile(filepath.Join(src, "a.txt"), []byte("alpha"), 0o644)
	os.WriteFile(filepath.Join(src, ".env"), []byte("SECRET=1"), 0o600)
	os.WriteFile(filepath.Join(src, "sub", "deep", "b.jpg"), []byte("jpeg"), 0o644)
	os.Symlink("a.txt", filepath.Join(src, "link"))
	return src
}

func TestCreateAndExtractRoundTrip(t *testing.T) {
	for _, format := range []string{"zip", "tar", "tar.gz"} {
		t.Run(format, func(t *testing.T) {
			src := fixture(t)
			single := filepath.Join(t.TempDir(), "notes.md")
			os.WriteFile(single, []byte("# notes"), 0o644)
			out := t.TempDir()
			sum, err := Create(context.Background(), []string{src, single}, out, "Bundle", format)
			if err != nil {
				t.Fatal(err)
			}
			if sum.Files != 4 || sum.Links != 1 || filepath.Base(sum.Path) != "Bundle."+format {
				t.Fatalf("create summary %+v", sum)
			}
			again, err := Create(context.Background(), []string{src}, out, "Bundle", format)
			if err != nil || filepath.Base(again.Path) != "Bundle (2)."+format {
				t.Fatalf("second archive %v %+v", err, again)
			}
			dest := t.TempDir()
			got, err := Extract(context.Background(), sum.Path, dest)
			if err != nil {
				t.Fatal(err)
			}
			if filepath.Base(got.Path) != "Bundle" || got.Files != 4 {
				t.Fatalf("extract summary %+v", got)
			}
			want := []string{
				"Project d", "Project/.env f:SECRET=1", "Project/a.txt f:alpha", "Project/link l->a.txt",
				"Project/sub d", "Project/sub/deep d", "Project/sub/deep/b.jpg f:jpeg", "notes.md f:# notes",
			}
			if g := tree(t, got.Path); strings.Join(g, "\n") != strings.Join(want, "\n") {
				t.Fatalf("tree:\n%s", strings.Join(g, "\n"))
			}
			second, err := Extract(context.Background(), sum.Path, dest)
			if err != nil || filepath.Base(second.Path) != "Bundle (2)" {
				t.Fatalf("no-overwrite extract %v %+v", err, second)
			}
			if entries, _ := os.ReadDir(dest); len(entries) != 2 {
				t.Fatalf("staging left behind: %v", entries)
			}
		})
	}
}

func TestExtractRejectsEscapes(t *testing.T) {
	outside := t.TempDir()
	dest := t.TempDir()
	// tar with traversal, absolute paths, a link escaping the root and a write through it.
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	add := func(h *tar.Header, body string) {
		h.Size = int64(len(body))
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		tw.WriteHeader(h)
		tw.Write([]byte(body))
	}
	add(&tar.Header{Name: "../evil.txt"}, "evil")
	add(&tar.Header{Name: "/abs/evil.txt"}, "abs")
	add(&tar.Header{Name: "escape", Typeflag: tar.TypeSymlink, Linkname: outside}, "")
	add(&tar.Header{Name: "escape/planted.txt"}, "planted")
	add(&tar.Header{Name: "dev", Typeflag: tar.TypeChar}, "")
	add(&tar.Header{Name: "suid", Mode: 0o4755}, "x")
	tw.Close()
	archive := filepath.Join(t.TempDir(), "bad.tar")
	os.WriteFile(archive, buf.Bytes(), 0o644)
	sum, err := Extract(context.Background(), archive, dest)
	// Writing through the escaping link must fail or be skipped; never land outside.
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("wrote outside the extraction root: %v", entries)
	}
	if _, serr := os.Stat(filepath.Join(filepath.Dir(dest), "evil.txt")); serr == nil {
		t.Fatal("traversal escaped")
	}
	if err == nil {
		// "../evil.txt" is confined to the new folder as "evil.txt".
		if data, _ := os.ReadFile(filepath.Join(sum.Path, "evil.txt")); string(data) != "evil" {
			t.Fatalf("confined member missing: %+v", sum)
		}
		if info, err := os.Stat(filepath.Join(sum.Path, "suid")); err != nil || info.Mode()&os.ModeSetuid != 0 {
			t.Fatalf("setuid kept: %v %v", info, err)
		}
		if _, err := os.Lstat(filepath.Join(sum.Path, "dev")); err == nil {
			t.Fatal("device node created")
		}
	}
	if entries, _ := os.ReadDir(dest); err != nil && len(entries) != 0 {
		t.Fatalf("failed extraction left files: %v", entries)
	}
}

func TestExtractZipSlipAndGzip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("../../zipslip.txt")
	w.Write([]byte("slip"))
	w, _ = zw.Create("ok/file.txt")
	w.Write([]byte("ok"))
	zw.Close()
	dir := t.TempDir()
	archive := filepath.Join(dir, "in.zip")
	os.WriteFile(archive, buf.Bytes(), 0o644)
	dest := filepath.Join(dir, "dest")
	os.Mkdir(dest, 0o755)
	sum, err := Extract(context.Background(), archive, dest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "zipslip.txt")); err == nil {
		t.Fatal("zip slip escaped")
	}
	if g := strings.Join(tree(t, sum.Path), ","); g != "ok d,ok/file.txt f:ok,zipslip.txt f:slip" {
		t.Fatalf("zip tree %s", g)
	}
	var gz bytes.Buffer
	gw := gzip.NewWriter(&gz)
	gw.Name = "report.csv"
	gw.Write([]byte("a,b"))
	gw.Close()
	gzPath := filepath.Join(dir, "report.csv.gz")
	os.WriteFile(gzPath, gz.Bytes(), 0o644)
	got, err := Extract(context.Background(), gzPath, dest)
	if err != nil || filepath.Base(got.Path) != "report.csv" {
		t.Fatalf("gz %v %+v", err, got)
	}
	if data, _ := os.ReadFile(got.Path); string(data) != "a,b" {
		t.Fatalf("gz body %q", data)
	}
	if _, err := Extract(context.Background(), filepath.Join(dir, "x.7z"), dest); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("7z: %v", err)
	}
	if _, err := Create(context.Background(), []string{dir}, filepath.Join(dir, "dest"), "x", "zip"); err == nil {
		t.Fatal("archive inside its own source accepted")
	}
}
