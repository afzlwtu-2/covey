// Package mediastream lets this device's players stream a paired device's files over loopback HTTP with Range support, a bounded read-ahead cache and a verified "keep whole file" save.
package mediastream

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"covey/protocol"
)

// Source reads one paired device's files. Every call goes through the peer's
// own grant checks; ReadRange returns a chunk already checked against the
// peer's XXH64 header.
type Source interface {
	Stat(ctx context.Context, root, rel string) (protocol.Entry, error)
	ReadRange(ctx context.Context, root, rel string, offset, length int64) ([]byte, error)
	Digest(ctx context.Context, root, rel string) (string, error)
}

const (
	// BlockSize is the unit fetched from the peer and cached on disk. The
	// peer's range endpoint accepts up to 4 MiB.
	BlockSize = 2 << 20
	// DefaultReadAhead is how far past a player's read position blocks are
	// fetched before the player asks for them. Players keep their own buffer
	// (mpv: 30 s), so this only has to hide the link's latency and hiccups.
	DefaultReadAhead = 8 << 20
	// DefaultCacheLimit bounds the bytes a file keeps on disk while it is
	// only streamed. Keeping the whole file lifts the bound.
	DefaultCacheLimit = 512 << 20
	fetchWorkers      = 2
	fetchAttempts     = 3
)

const (
	blockMissing uint8 = iota
	blockFetching
	blockPresent
	blockFailed
)

// file is one remote file with its sparse on-disk cache. Blocks are fetched on
// demand around each open reader, or all of them while the file is kept.
type file struct {
	src        Source
	root, rel  string
	name       string
	size       int64
	modified   time.Time
	readAhead  int64
	cacheLimit int64

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	cache    *os.File
	path     string // cache file; the kept file once saved
	state    []uint8
	used     []int64
	failures []int
	tick     int64
	cached   int64
	fetched  int64
	lastErr  error
	wake     chan struct{}
	cursors  map[*reader]cursor
	lastUse  time.Time
	keep     KeepStatus
	keeping  bool
	kept     bool
	closed   bool
	workers  sync.WaitGroup
	keepDone chan struct{}
}

// KeepStatus reports a "keep whole file" save.
type KeepStatus struct {
	State string `json:"state"` // idle, downloading, verifying, saved, failed
	Done  int64  `json:"done"`
	Path  string `json:"path,omitempty"`
	XXH64 string `json:"xxh64,omitempty"`
	Error string `json:"error,omitempty"`
}

// Status is what the player and the app show for one file.
type Status struct {
	Root    string     `json:"root"`
	Path    string     `json:"path"`
	Name    string     `json:"name"`
	Size    int64      `json:"size"`
	Cached  int64      `json:"cached"`
	Fetched int64      `json:"fetched"`
	Ranges  [][2]int64 `json:"ranges"`
	Readers int        `json:"readers"`
	Keep    KeepStatus `json:"keep"`
	Error   string     `json:"error,omitempty"`
}

func newFile(parent context.Context, src Source, entry protocol.Entry, root, rel, cachePath string, readAhead, cacheLimit int64) (*file, error) {
	cache, err := os.OpenFile(cachePath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if err = cache.Truncate(entry.Size); err != nil {
		cache.Close()
		os.Remove(cachePath)
		return nil, err
	}
	blocks := int((entry.Size + BlockSize - 1) / BlockSize)
	ctx, cancel := context.WithCancel(parent)
	f := &file{
		src: src, root: root, rel: rel, name: entry.Name, size: entry.Size, modified: entry.Modified,
		readAhead: max(readAhead, BlockSize), cacheLimit: max(cacheLimit, readAhead+2*BlockSize),
		ctx: ctx, cancel: cancel, cache: cache, path: cachePath,
		state: make([]uint8, blocks), used: make([]int64, blocks), failures: make([]int, blocks),
		wake: make(chan struct{}), cursors: map[*reader]cursor{}, lastUse: time.Now(),
		keep: KeepStatus{State: "idle"},
	}
	for range fetchWorkers {
		f.workers.Add(1)
		go f.worker()
	}
	return f, nil
}

func (f *file) blocks() int { return len(f.state) }

// broadcastLocked wakes every waiting reader and worker.
func (f *file) broadcastLocked() {
	close(f.wake)
	f.wake = make(chan struct{})
}

// cursor is a reader's current block and its read-ahead window in blocks.
// The window starts at one block, so a player probing headers or the index
// at the end fetches little. It doubles, up to the configured read-ahead,
// each time a sequential reader reaches a block that is not cached yet: a
// fast link keeps a small buffer, a slow one gets a deeper one.
type cursor struct{ block, ahead int }

// nextLocked picks the block a worker should fetch: each reader's current
// block first, then read-ahead by distance, then (when keeping) the rest.
func (f *file) nextLocked() int {
	cursors := make([]cursor, 0, len(f.cursors))
	for _, c := range f.cursors {
		cursors = append(cursors, c)
	}
	slices.SortFunc(cursors, func(a, b cursor) int { return a.block - b.block })
	most := 0
	for _, c := range cursors {
		most = max(most, c.ahead)
	}
	for d := 0; d <= most; d++ {
		for _, c := range cursors {
			if k := c.block + d; d <= c.ahead && k < f.blocks() && f.state[k] == blockMissing {
				return k
			}
		}
	}
	if f.keeping {
		for k, s := range f.state {
			if s == blockMissing {
				return k
			}
		}
	}
	return -1
}

func (f *file) worker() {
	defer f.workers.Done()
	for {
		f.mu.Lock()
		k := -1
		for {
			if f.ctx.Err() != nil {
				f.mu.Unlock()
				return
			}
			if k = f.nextLocked(); k >= 0 {
				f.state[k] = blockFetching
				break
			}
			wake := f.wake
			f.mu.Unlock()
			select {
			case <-wake:
			case <-f.ctx.Done():
				return
			}
			f.mu.Lock()
		}
		f.mu.Unlock()
		err := f.fetch(k)
		f.mu.Lock()
		if err == nil {
			f.state[k] = blockPresent
			f.failures[k] = 0
			f.cached += f.blockLen(k)
			f.tick++
			f.used[k] = f.tick
			f.evictLocked()
		} else if f.ctx.Err() != nil {
			f.state[k] = blockMissing
		} else {
			f.lastErr = err
			f.failures[k]++
			if f.failures[k] >= fetchAttempts || permanent(err) {
				f.state[k] = blockFailed
			} else {
				f.state[k] = blockMissing
			}
		}
		f.broadcastLocked()
		f.mu.Unlock()
		if err != nil && f.ctx.Err() == nil && !permanent(err) {
			// A brief pause keeps a broken route from spinning.
			select {
			case <-time.After(300 * time.Millisecond):
			case <-f.ctx.Done():
			}
		}
	}
}

// permanent reports peer refusals that a retry cannot fix.
func permanent(err error) bool {
	var re *RemoteError
	return errors.As(err, &re) && re.Status >= 400 && re.Status < 500
}

func (f *file) blockLen(k int) int64 {
	start := int64(k) * BlockSize
	return min(BlockSize, f.size-start)
}

func (f *file) fetch(k int) error {
	start, n := int64(k)*BlockSize, f.blockLen(k)
	data, err := f.src.ReadRange(f.ctx, f.root, f.rel, start, n)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.fetched += int64(len(data))
	f.mu.Unlock()
	if int64(len(data)) != n {
		return errors.New("range size mismatch; the remote file changed")
	}
	_, err = f.cache.WriteAt(data, start)
	return err
}

// evictLocked frees the least recently used blocks outside every reader's
// window once the cache passes its bound. A kept file keeps everything.
func (f *file) evictLocked() {
	if f.keeping || f.kept || f.cached <= f.cacheLimit {
		return
	}
	protected := func(k int) bool {
		for _, c := range f.cursors {
			if k >= c.block-1 && k <= c.block+c.ahead {
				return true
			}
		}
		return false
	}
	var candidates []int
	for k, s := range f.state {
		if s == blockPresent && !protected(k) {
			candidates = append(candidates, k)
		}
	}
	slices.SortFunc(candidates, func(a, b int) int { return int(f.used[a] - f.used[b]) })
	for _, k := range candidates {
		if f.cached <= f.cacheLimit {
			return
		}
		f.state[k] = blockMissing
		f.cached -= f.blockLen(k)
		punchHole(f.cache, int64(k)*BlockSize, f.blockLen(k))
	}
}

// waitBlock blocks until block k is cached, failed, or ctx ends.
func (f *file) waitBlock(ctx context.Context, r *reader, k int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return errors.New("stream closed")
	}
	maxAhead := int((f.readAhead + BlockSize - 1) / BlockSize)
	if c, ok := f.cursors[r]; ok && (k == c.block || k == c.block+1) {
		if k == c.block+1 && f.state[k] != blockPresent {
			// The reader caught up with the read-ahead: widen it.
			c.ahead = min(max(c.ahead*2, 1), maxAhead)
		}
		f.cursors[r] = cursor{k, c.ahead}
	} else {
		f.cursors[r] = cursor{k, 1}
	}
	f.lastUse = time.Now()
	if f.state[k] == blockFailed {
		// A new request retries a block that failed earlier.
		f.state[k] = blockMissing
		f.failures[k] = 0
	}
	f.broadcastLocked()
	for {
		switch f.state[k] {
		case blockPresent:
			f.tick++
			f.used[k] = f.tick
			return nil
		case blockFailed:
			if f.lastErr != nil {
				return f.lastErr
			}
			return errors.New("remote read failed")
		}
		if f.closed {
			return errors.New("stream closed")
		}
		wake := f.wake
		f.mu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
			f.mu.Lock()
			return ctx.Err()
		case <-f.ctx.Done():
			f.mu.Lock()
			return errors.New("stream closed")
		}
		f.mu.Lock()
	}
}

func (f *file) dropReader(r *reader) {
	f.mu.Lock()
	delete(f.cursors, r)
	f.lastUse = time.Now()
	f.mu.Unlock()
}

func (f *file) status() Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := Status{Root: f.root, Path: f.rel, Name: f.name, Size: f.size, Cached: f.cached, Fetched: f.fetched, Readers: len(f.cursors), Keep: f.keep, Ranges: [][2]int64{}}
	if f.keeping {
		st.Keep.Done = f.cached
	}
	if f.lastErr != nil {
		st.Error = f.lastErr.Error()
	}
	for k := 0; k < f.blocks(); k++ {
		if f.state[k] != blockPresent {
			continue
		}
		start, end := int64(k)*BlockSize, int64(k)*BlockSize+f.blockLen(k)
		if n := len(st.Ranges); n > 0 && st.Ranges[n-1][1] == start {
			st.Ranges[n-1][1] = end
		} else {
			st.Ranges = append(st.Ranges, [2]int64{start, end})
		}
	}
	return st
}

// idle reports whether nothing reads or keeps this file.
func (f *file) idle() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.cursors) == 0 && !f.keeping
}

// close stops fetching and removes the cache unless it became the kept file.
func (f *file) close() {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	f.closed = true
	f.cancel()
	f.broadcastLocked()
	done := f.keepDone
	f.mu.Unlock()
	f.workers.Wait()
	if done != nil {
		<-done
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cache.Close()
	if !f.kept {
		os.Remove(f.path)
	}
}

// reader is one HTTP response's view of the file; http.ServeContent drives it.
type reader struct {
	f   *file
	ctx context.Context
	pos int64
}

func (r *reader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += r.pos
	case io.SeekEnd:
		offset += r.f.size
	default:
		return 0, errors.New("invalid whence")
	}
	if offset < 0 {
		return 0, errors.New("negative position")
	}
	r.pos = offset
	return offset, nil
}

func (r *reader) Read(p []byte) (int, error) {
	if r.pos >= r.f.size {
		return 0, io.EOF
	}
	k := int(r.pos / BlockSize)
	if err := r.f.waitBlock(r.ctx, r, k); err != nil {
		return 0, err
	}
	end := int64(k)*BlockSize + r.f.blockLen(k)
	n := int(min(int64(len(p)), end-r.pos))
	n, err := r.f.cache.ReadAt(p[:n], r.pos)
	r.pos += int64(n)
	if err == io.EOF && n > 0 {
		err = nil
	}
	return n, err
}
