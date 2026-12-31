// Tests exported plugin data: what goes into the file and comes back, and that a wrong, damaged or hostile file changes nothing.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPluginDataRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	dir, file := filepath.Join(tmp, "hello"), filepath.Join(tmp, "out.coveydata")
	write := func(name, text string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("settings.json", `{"greeting":"Salam"}`)
	write("deep/er/notes.txt", "mine")
	if err := os.Mkdir(filepath.Join(dir, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	m := pluginDataManifest{Format: 1, ID: "hello", Name: "Hello", Key: "aa", Version: "1.0.0"}
	files, skipped, err := exportPluginData(dir, file, m)
	if err != nil || files != 2 || skipped != 1 {
		t.Fatalf("export: %d files, %d skipped, %v", files, skipped, err)
	}
	if st, _ := os.Stat(file); st.Mode().Perm() != 0o600 {
		t.Fatalf("others can read it: %v", st.Mode())
	}
	if _, _, err = exportPluginData(dir, file, m); !errors.Is(err, os.ErrExist) {
		t.Fatalf("an existing file was replaced: %v", err)
	}
	if _, _, err = exportPluginData(dir, filepath.Join(dir, "x"), m); err == nil {
		t.Fatal("saved into the folder it exports")
	}
	accept := func(got pluginDataManifest) error {
		if got != m {
			t.Errorf("manifest %+v", got)
		}
		return nil
	}
	fresh := filepath.Join(tmp, "fresh")
	_ = os.Mkdir(fresh, 0o700)
	if n, err := unpackPluginData(file, fresh, accept); err != nil || n != 2 {
		t.Fatalf("import: %d, %v", n, err)
	}
	write("settings.json", "newer")
	if err = replaceFolder(dir, fresh); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "settings.json")); string(b) != `{"greeting":"Salam"}` {
		t.Fatalf("after the import: %s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "deep/er/notes.txt")); string(b) != "mine" {
		t.Fatalf("a file in a subfolder: %q", b)
	}
	if _, err = os.Stat(filepath.Join(dir, "empty")); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(tmp, "fresh*")); len(left) != 0 {
		t.Fatalf("left over: %v", left)
	}
	// A folder that cannot take the place leaves the data as it was.
	if err = replaceFolder(dir, filepath.Join(tmp, "missing")); err == nil {
		t.Fatal("a missing folder took the place")
	}
	if _, err = os.Stat(filepath.Join(dir, "settings.json")); err != nil {
		t.Fatal("the data is gone after a failed import")
	}
}

func TestPluginDataRefusesBadFiles(t *testing.T) {
	tmp := t.TempDir()
	info, _ := json.Marshal(pluginDataManifest{Format: 1, ID: "hello", Key: "aa", Version: "1.0.0"})
	pack := func(headers ...tar.Header) []byte {
		var b bytes.Buffer
		gz := gzip.NewWriter(&b)
		tw := tar.NewWriter(gz)
		_ = tw.WriteHeader(&tar.Header{Name: pluginDataInfo, Typeflag: tar.TypeReg, Size: int64(len(info)), Mode: 0o600})
		_, _ = tw.Write(info)
		for _, h := range headers {
			h.Mode = 0o600
			if err := tw.WriteHeader(&h); err != nil {
				t.Fatal(err)
			}
			_, _ = tw.Write(make([]byte, h.Size))
		}
		_, _ = tw.Close(), gz.Close()
		return b.Bytes()
	}
	good := pack(tar.Header{Name: "data/a", Typeflag: tar.TypeReg, Size: 5000})
	flipped := bytes.Clone(good)
	flipped[len(flipped)-6] ^= 1 // the checksum at the end
	for name, raw := range map[string][]byte{
		"parent":    pack(tar.Header{Name: "data/../../x", Typeflag: tar.TypeReg, Size: 1}),
		"absolute":  pack(tar.Header{Name: "/etc/x", Typeflag: tar.TypeReg, Size: 1}),
		"outside":   pack(tar.Header{Name: "other/x", Typeflag: tar.TypeReg, Size: 1}),
		"link":      pack(tar.Header{Name: "data/l", Typeflag: tar.TypeSymlink, Linkname: "/etc"}),
		"twice":     pack(tar.Header{Name: "data/a", Typeflag: tar.TypeReg}, tar.Header{Name: "data/a", Typeflag: tar.TypeReg}),
		"cut":       good[:len(good)/2],
		"checksum":  flipped,
		"not a tar": []byte("hello"),
	} {
		file, dir := filepath.Join(tmp, name), filepath.Join(tmp, name+".d")
		_, _ = os.WriteFile(file, raw, 0o600), os.Mkdir(dir, 0o700)
		if _, err := unpackPluginData(file, dir, func(pluginDataManifest) error { return nil }); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	file, dir := filepath.Join(tmp, "good"), filepath.Join(tmp, "good.d")
	_, _ = os.WriteFile(file, good, 0o600), os.Mkdir(dir, 0o700)
	refused := errors.New("another plugin")
	if _, err := unpackPluginData(file, dir, func(pluginDataManifest) error { return refused }); !errors.Is(err, refused) {
		t.Fatalf("not checked first: %v", err)
	}
	if n, err := unpackPluginData(file, dir, func(pluginDataManifest) error { return nil }); err != nil || n != 1 {
		t.Fatalf("the good one: %d, %v", n, err)
	}
	for _, id := range []string{"files", "../x", ""} {
		if err := pluginDataCommand(tmp, []string{"delete", id}); err == nil {
			t.Errorf("delete %q accepted", id)
		}
	}
}
