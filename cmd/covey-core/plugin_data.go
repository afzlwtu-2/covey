// The `plugin-data` commands: export a plugin's own folder (settings and everything it saved) to one file, import such a file here or on another device, and delete the folder. The plugin is stopped meanwhile, so nothing is copied half written.
package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"covey/internal/addonpack"
	"covey/internal/netgw/socket"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	pluginDataSuffix = ".coveydata"
	pluginDataInfo   = "covey-plugin-data.json"
	pluginDataDir    = "data/"
	maxPluginData    = 32 << 30
	maxPluginFiles   = 1_000_000
	// holdWait is how long stopping a program may take: it is killed after programStopWait.
	holdWait = programStopWait + 7*time.Second
)

// pluginDataManifest is the first entry of an export.
type pluginDataManifest struct {
	Format  int    `json:"covey_plugin_data"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Key     string `json:"key"` // who signed the plugin
	Version string `json:"version"`
	Created int64  `json:"created"` // Unix seconds
}

// pluginDataCommand: plugin-data export ID FILE | import ID FILE | delete ID. A folder as FILE of
// an export gets a file named after the plugin and the time.
func pluginDataCommand(state string, a []string) error {
	op := ""
	if len(a) > 0 {
		op = a[0]
	}
	switch {
	case (op == "export" || op == "import") && len(a) == 3, op == "delete" && len(a) == 2:
	default:
		return errors.New("plugin-data export PLUGIN FILE|FOLDER | import PLUGIN FILE | delete PLUGIN")
	}
	id := a[1]
	if !addonpack.IsPlugin(id) || !filepath.IsLocal(id) || strings.ContainsAny(id, `/\`) {
		return fmt.Errorf("%q is not a plugin", id)
	}
	ctx := context.Background()
	switch op {
	case "delete":
		release, err := holdPlugin(ctx, state, id)
		if err != nil {
			return err
		}
		defer release()
		if err = os.RemoveAll(pluginData(state, id)); err != nil {
			return err
		}
		return output(map[string]string{"deleted": id})
	case "export":
		e, _, err := installedPlugin(state, id)
		if err != nil {
			return err
		}
		file, err := filepath.Abs(a[2])
		if err != nil {
			return err
		}
		if st, err := os.Stat(file); err == nil && st.IsDir() {
			file = filepath.Join(file, id+"-"+time.Now().Format("20060102-150405")+pluginDataSuffix)
		}
		release, err := holdPlugin(ctx, state, id)
		if err != nil {
			return err
		}
		defer release()
		files, skipped, err := exportPluginData(pluginData(state, id), file, pluginDataManifest{Format: 1, ID: id, Name: e.Name, Key: pluginKey(e),
			Version: e.Version, Created: time.Now().Unix()})
		if err != nil {
			return err
		}
		return output(map[string]any{"path": file, "files": files, "skipped": skipped})
	}
	e, _, err := installedPlugin(state, id)
	if err != nil {
		return err
	}
	// Everything is unpacked and checked first; the plugin only stops for the exchange.
	base := filepath.Dir(pluginData(state, id))
	if err = os.MkdirAll(base, 0o700); err != nil {
		return err
	}
	fresh, err := os.MkdirTemp(base, ".import-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(fresh)
	files, err := unpackPluginData(a[2], fresh, func(m pluginDataManifest) error {
		switch {
		case m.ID != id:
			return fmt.Errorf("this is the data of %s, not of %s", dataOwner(m), e.Name)
		case m.Key != pluginKey(e):
			return fmt.Errorf("this is the data of another plugin that is also called %s: it comes from a different repository", id)
		case addonpack.Older(e.Version, m.Version):
			return fmt.Errorf("this data is from %s %s; update the plugin first (%s is installed)", e.Name, m.Version, e.Version)
		}
		return nil
	})
	if err != nil {
		return err
	}
	release, err := holdPlugin(ctx, state, id)
	if err != nil {
		return err
	}
	defer release()
	if err = replaceFolder(pluginData(state, id), fresh); err != nil {
		return err
	}
	return output(map[string]any{"imported": id, "files": files})
}

func dataOwner(m pluginDataManifest) string {
	if m.Name != "" {
		return m.Name
	}
	return m.ID
}

// replaceFolder puts fresh in the place of dir. When that fails, dir is as it was.
func replaceFolder(dir, fresh string) error {
	old := fresh + ".old"
	err := os.Rename(dir, old)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	had := err == nil
	if err = os.Rename(fresh, dir); err != nil {
		if had {
			err = errors.Join(err, os.Rename(old, dir))
		}
		return err
	}
	return os.RemoveAll(old)
}

// exportPluginData writes dir into a new private file. Only folders and regular files go along;
// skipped counts the others (links, sockets).
func exportPluginData(dir, file string, m pluginDataManifest) (files, skipped int, err error) {
	if inside, err := filepath.Rel(dir, file); err == nil && filepath.IsLocal(inside) {
		return 0, 0, errors.New("save the export outside the plugin's own folder")
	}
	out, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, 0, err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(file)
		}
	}()
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	info, _ := json.Marshal(m)
	if err = tw.WriteHeader(&tar.Header{Name: pluginDataInfo, Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(info))}); err != nil {
		return
	}
	if _, err = tw.Write(info); err != nil {
		return
	}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir && errors.Is(err, fs.ErrNotExist) {
				return nil // it never saved anything
			}
			return err
		}
		if path == dir {
			return nil
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			skipped++
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		h := &tar.Header{Name: pluginDataDir + filepath.ToSlash(rel), Mode: int64(st.Mode().Perm()), ModTime: st.ModTime(), Typeflag: tar.TypeReg, Size: st.Size()}
		if d.IsDir() {
			h.Name, h.Typeflag, h.Size = h.Name+"/", tar.TypeDir, 0
			return tw.WriteHeader(h)
		}
		if err = tw.WriteHeader(h); err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		if _, err = io.CopyN(tw, in, h.Size); err != nil {
			return fmt.Errorf("%s changed while it was read: %w", rel, err)
		}
		files++
		return nil
	})
	if err != nil {
		return
	}
	if err = tw.Close(); err == nil {
		err = gz.Close()
	}
	if err == nil {
		err = out.Sync()
	}
	return
}

// unpackPluginData checks an export and unpacks it into dir, an empty folder.
func unpackPluginData(file, dir string, check func(pluginDataManifest) error) (files int, err error) {
	notOurs := errors.New("this file is not a plugin's exported data, or it is damaged")
	in, err := os.Open(file)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	gz, err := gzip.NewReader(bufio.NewReader(in))
	if err != nil {
		return 0, notOurs
	}
	tr := tar.NewReader(gz)
	h, err := tr.Next()
	var m pluginDataManifest
	if err != nil || h.Name != pluginDataInfo || json.NewDecoder(io.LimitReader(tr, 64<<10)).Decode(&m) != nil || m.Format < 1 {
		return 0, notOurs
	}
	if m.Format != 1 {
		return 0, errors.New("this export was made by a newer Covey; update Covey first")
	}
	if err = check(m); err != nil {
		return 0, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	total := int64(0)
	for n := 0; ; n++ {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil || n >= maxPluginFiles {
			return 0, notOurs
		}
		name, ok := strings.CutPrefix(strings.TrimSuffix(h.Name, "/"), pluginDataDir)
		if !ok || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\x00") || h.Size < 0 {
			return 0, notOurs
		}
		if total += h.Size; total > maxPluginData {
			return 0, errors.New("this export is too large")
		}
		mode := fs.FileMode(h.Mode) & 0o700
		switch h.Typeflag {
		case tar.TypeDir:
			if err = root.Mkdir(name, mode|0o700); err != nil {
				return 0, err
			}
		case tar.TypeReg:
			f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode|0o600)
			if err != nil {
				return 0, err
			}
			_, err = io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return 0, err
			}
			_ = root.Chtimes(name, h.ModTime, h.ModTime)
			files++
		default:
			return 0, notOurs
		}
	}
	// The checksum of the whole file stands at its end.
	if _, err = io.Copy(io.Discard, gz); err != nil {
		return 0, notOurs
	}
	return files, nil
}

// pluginDataSize is how much a plugin has saved.
func pluginDataSize(state, id string) (total int64) {
	_ = filepath.WalkDir(pluginData(state, id), func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if st, err := d.Info(); err == nil {
				total += st.Size()
			}
		}
		return nil
	})
	return total
}

// holdPlugin stops the plugin in the running Covey and keeps it stopped until release.
func holdPlugin(ctx context.Context, state, id string) (release func(), err error) {
	ctx, cancel := context.WithTimeout(ctx, holdWait)
	defer cancel()
	var d socket.Dialer
	c, err := d.DialContext(ctx, "unix", doorPath(state))
	if err != nil {
		return func() {}, nil // Covey does not run, and so neither does the plugin
	}
	deadline, _ := ctx.Deadline()
	_ = c.SetDeadline(deadline)
	var reply doorReply
	if err = json.NewEncoder(c).Encode(doorRequest{Hold: id}); err == nil {
		err = json.NewDecoder(io.LimitReader(c, 64<<10)).Decode(&reply)
	}
	if err == nil && reply.Error != "" {
		err = errors.New(reply.Error)
	}
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("the plugin could not be stopped: %w", err)
	}
	return func() { c.Close() }, nil
}

// holdFor stops the plugin until the command that asked closes its connection, or Covey ends.
func (h *programHost) holdFor(id string, c io.ReadWriter) {
	p := h.proc(id)
	if p != nil && p.plugin {
		if !p.hold() {
			_ = json.NewEncoder(c).Encode(doorReply{Error: "another command is working with its data"})
			return
		}
		defer p.release()
	}
	if json.NewEncoder(c).Encode(doorReply{}) == nil {
		_, _ = io.Copy(io.Discard, c)
	}
}

// hold ends the program and lets nothing start it before release; false when it is held already.
func (p *programProc) hold() bool {
	p.mu.Lock()
	if p.held {
		p.mu.Unlock()
		return false
	}
	p.held = true
	p.mu.Unlock()
	p.stop()
	return true
}

func (p *programProc) release() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.held = false
	p.cond.Broadcast()
}
