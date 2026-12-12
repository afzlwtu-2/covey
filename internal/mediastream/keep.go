// "Keep whole file": fills a streamed file's missing blocks while it plays, checks it with XXH64 against the peer and saves it without overwriting anything.
package mediastream

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/cespare/xxhash/v2"
)

// startKeep begins filling the file for a save into dir. It returns at once;
// the status reports progress. A second call while saving changes nothing.
func (f *file) startKeep(dir string) KeepStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return KeepStatus{State: "failed", Error: "stream closed"}
	}
	if f.keeping || f.keep.State == "saved" {
		return f.keep
	}
	for k, s := range f.state {
		if s == blockFailed {
			f.state[k], f.failures[k] = blockMissing, 0
		}
	}
	f.keeping = true
	f.keep = KeepStatus{State: "downloading", Done: f.cached}
	f.keepDone = make(chan struct{})
	f.broadcastLocked()
	go f.runKeep(dir, f.keepDone)
	return f.keep
}

func (f *file) runKeep(dir string, done chan struct{}) {
	defer close(done)
	path, digest, err := f.keepWhole(dir)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keeping = false
	if err != nil {
		f.keep = KeepStatus{State: "failed", Done: f.cached, Error: err.Error()}
	} else {
		f.keep = KeepStatus{State: "saved", Done: f.size, Path: path, XXH64: digest}
	}
	f.broadcastLocked()
}

func (f *file) keepWhole(dir string) (string, string, error) {
	// Wait until every block is cached.
	f.mu.Lock()
	for {
		missing, failed := 0, 0
		for _, s := range f.state {
			switch s {
			case blockFailed:
				failed++
			case blockMissing, blockFetching:
				missing++
			}
		}
		if failed > 0 {
			err := f.lastErr
			f.mu.Unlock()
			if err == nil {
				err = errors.New("remote read failed")
			}
			return "", "", err
		}
		if missing == 0 {
			break
		}
		if f.closed {
			f.mu.Unlock()
			return "", "", errors.New("stream closed")
		}
		f.keep.Done = f.cached
		wake := f.wake
		f.mu.Unlock()
		select {
		case <-wake:
		case <-f.ctx.Done():
			return "", "", errors.New("stream closed")
		}
		f.mu.Lock()
	}
	f.keep = KeepStatus{State: "verifying", Done: f.size}
	f.mu.Unlock()

	if err := f.cache.Sync(); err != nil {
		return "", "", err
	}
	local, err := digestAt(f.ctx, f.cache, f.size)
	if err != nil {
		return "", "", err
	}
	ctx := f.ctx
	entry, err := f.src.Stat(ctx, f.root, f.rel)
	if err != nil {
		return "", "", err
	}
	if entry.Kind != "file" || entry.Size != f.size || !entry.Modified.Equal(f.modified) {
		return "", "", errors.New("the remote file changed while it was saved; open it again")
	}
	remote, err := f.src.Digest(ctx, f.root, f.rel)
	if err != nil {
		return "", "", fmt.Errorf("source XXH64: %w", err)
	}
	if !strings.EqualFold(remote, local) {
		return "", "", fmt.Errorf("XXH64 mismatch: source %s, saved %s", remote, local)
	}
	path, err := f.publish(dir, local)
	if err != nil {
		return "", "", err
	}
	return path, local, nil
}

// digestAt hashes the first size bytes of f with XXH64 (xxhsum -H1).
func digestAt(ctx context.Context, f *os.File, size int64) (string, error) {
	h := xxhash.New()
	buf := make([]byte, 1<<20)
	for off := int64(0); off < size; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := f.ReadAt(buf[:min(int64(len(buf)), size-off)], off)
		h.Write(buf[:n])
		off += int64(n)
		if err != nil && !(err == io.EOF && off == size) {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// publish moves the verified cache into dir under the file's name, or a
// numbered variant, never replacing an existing entry. Across filesystems it
// copies into a hidden sibling, rechecks XXH64 and then moves that.
func (f *file) publish(dir, digest string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", errors.New("the save folder must be an absolute path")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := safeName(f.name)
	f.mu.Lock()
	src := f.path
	f.mu.Unlock()
	if err := f.cache.Chmod(0o644); err != nil {
		return "", err
	}
	if dst, err := placeNoReplace(src, dir, name); err == nil {
		f.mu.Lock()
		f.path, f.kept = dst, true
		f.mu.Unlock()
		return dst, nil
	} else if !errors.Is(err, errCrossDevice) {
		return "", err
	}
	raw := make([]byte, 8)
	rand.Read(raw)
	stage := filepath.Join(dir, ".covey-keep-"+hex.EncodeToString(raw))
	out, err := os.OpenFile(stage, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	ok := false
	defer func() {
		if !ok {
			out.Close()
			os.Remove(stage)
		}
	}()
	if _, err = io.Copy(out, io.NewSectionReader(f.cache, 0, f.size)); err != nil {
		return "", err
	}
	if err = out.Sync(); err != nil {
		return "", err
	}
	copied, err := digestAt(f.ctx, out, f.size)
	if err != nil {
		return "", err
	}
	if copied != digest {
		return "", errors.New("XXH64 mismatch after copying into the save folder")
	}
	if err = out.Close(); err != nil {
		return "", err
	}
	dst, err := placeNoReplace(stage, dir, name)
	if err != nil {
		return "", err
	}
	ok = true
	return dst, nil
}

var errCrossDevice = errors.New("cross-device move")

// placeNoReplace moves src to dir/name, "name (1).ext", … taking the first
// free name. It never replaces an existing entry.
func placeNoReplace(src, dir, name string) (string, error) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 0; i < 1000; i++ {
		candidate := name
		if i > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		dst := filepath.Join(dir, candidate)
		err := moveNoReplace(src, dst)
		if err == nil {
			return dst, nil
		}
		if errors.Is(err, os.ErrExist) {
			continue
		}
		return "", err
	}
	return "", errors.New("no free name in the save folder")
}

// safeName keeps a peer-supplied name to one path element.
func safeName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r == 0 || r == '/' {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		return "covey-file"
	}
	return name
}
