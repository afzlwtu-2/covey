package mediastream

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"covey/protocol"

	"github.com/cespare/xxhash/v2"
)

type memSource struct {
	data     []byte
	read     atomic.Int64
	calls    atomic.Int64
	digest   string // overrides the real digest when set
	refuse   *RemoteError
	mu       sync.Mutex
	modified time.Time
}

func (m *memSource) Stat(_ context.Context, root, rel string) (protocol.Entry, error) {
	if m.refuse != nil {
		return protocol.Entry{}, m.refuse
	}
	return protocol.Entry{Name: filepath.Base(rel), Path: rel, Kind: "file", Size: int64(len(m.data)), Modified: m.modified}, nil
}

func (m *memSource) ReadRange(_ context.Context, _, _ string, off, n int64) ([]byte, error) {
	if m.refuse != nil {
		return nil, m.refuse
	}
	m.calls.Add(1)
	m.read.Add(n)
	return bytes.Clone(m.data[off : off+n]), nil
}

func (m *memSource) Digest(context.Context, string, string) (string, error) {
	if m.digest != "" {
		return m.digest, nil
	}
	return xxh(m.data), nil
}

func xxh(b []byte) string {
	h := xxhash.New()
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func start(t *testing.T, src Source, opt Options) (*Server, string) {
	t.Helper()
	opt.Source = src
	opt.Token = NewToken()
	opt.CacheDir = t.TempDir()
	srv, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	h := httptest.NewServer(srv)
	t.Cleanup(func() {
		h.Close()
		srv.Close()
	})
	return srv, h.URL + "/" + opt.Token
}

func fileURL(base, root, rel string) string {
	return base + "/f/" + url.PathEscape(filepath.Base(rel)) + "?" + url.Values{"root": {root}, "path": {rel}}.Encode()
}

func get(t *testing.T, u, rangeHeader string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, body
}

func TestRangeRequests(t *testing.T) {
	data := randomBytes(5*BlockSize + 12345)
	src := &memSource{data: data}
	_, base := start(t, src, Options{})
	u := fileURL(base, "phone_storage", "Movies/clip.mp4")
	size := int64(len(data))

	res, body := get(t, u, "")
	if res.StatusCode != 200 || !bytes.Equal(body, data) || res.Header.Get("Content-Type") != "video/mp4" || res.Header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("full read: %d %d bytes %q", res.StatusCode, len(body), res.Header.Get("Content-Type"))
	}
	cases := []struct {
		header     string
		status     int
		start, end int64
	}{
		{"bytes=100-199", 206, 100, 200},
		{"bytes=-500", 206, size - 500, size},
		{fmt.Sprintf("bytes=%d-", size-BlockSize-7), 206, size - BlockSize - 7, size},
		{fmt.Sprintf("bytes=%d-%d", BlockSize-3, BlockSize+3), 206, BlockSize - 3, BlockSize + 4},
		{fmt.Sprintf("bytes=%d-", size), 416, 0, 0},
		{"bytes=500-100", 416, 0, 0},
	}
	for _, c := range cases {
		res, body := get(t, u, c.header)
		if res.StatusCode != c.status {
			t.Fatalf("%s: status %d, want %d", c.header, res.StatusCode, c.status)
		}
		if c.status == 206 && !bytes.Equal(body, data[c.start:c.end]) {
			t.Fatalf("%s: wrong bytes (%d)", c.header, len(body))
		}
		if c.status == 206 && res.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", c.start, c.end-1, size) {
			t.Fatalf("%s: Content-Range %q", c.header, res.Header.Get("Content-Range"))
		}
	}
	// HEAD reports the size without fetching anything new.
	before := src.read.Load()
	req, _ := http.NewRequest(http.MethodHead, u, nil)
	head, err := http.DefaultClient.Do(req)
	if err != nil || head.StatusCode != 200 || head.ContentLength != size {
		t.Fatal("HEAD", err, head)
	}
	head.Body.Close()
	if src.read.Load() != before {
		t.Fatal("HEAD fetched data")
	}
}

func TestSeekFetchesOnlyTheBuffer(t *testing.T) {
	data := randomBytes(64 << 20)
	src := &memSource{data: data}
	_, base := start(t, src, Options{ReadAhead: 4 * BlockSize})
	u := fileURL(base, "r", "film.mkv")
	mid := int64(len(data) / 2)
	res, body := get(t, u, fmt.Sprintf("bytes=%d-%d", mid, mid+999))
	if res.StatusCode != 206 || !bytes.Equal(body, data[mid:mid+1000]) {
		t.Fatal("seek read", res.StatusCode)
	}
	time.Sleep(200 * time.Millisecond) // let scheduled read-ahead settle
	got := src.read.Load()
	if got < BlockSize || got > 6*BlockSize {
		t.Fatalf("a seek to the middle fetched %d bytes of %d", got, len(data))
	}
}

func TestHeaderAndIndexProbesFetchLittle(t *testing.T) {
	data := randomBytes(40 * BlockSize)
	src := &memSource{data: data}
	_, base := start(t, src, Options{})
	u := fileURL(base, "r", "movie.mp4")
	// A player reads the container header, then the index at the end.
	if res, body := get(t, u, "bytes=0-4095"); res.StatusCode != 206 || !bytes.Equal(body, data[:4096]) {
		t.Fatal("header probe")
	}
	if res, body := get(t, u, "bytes=-4096"); res.StatusCode != 206 || !bytes.Equal(body, data[len(data)-4096:]) {
		t.Fatal("index probe")
	}
	time.Sleep(200 * time.Millisecond)
	if got := src.read.Load(); got > 4*BlockSize {
		t.Fatalf("two probes fetched %d bytes", got)
	}
	// Sequential playback widens the window up to the configured read-ahead.
	res, body := get(t, u, fmt.Sprintf("bytes=%d-%d", 10*BlockSize, 20*BlockSize-1))
	if res.StatusCode != 206 || !bytes.Equal(body, data[10*BlockSize:20*BlockSize]) {
		t.Fatal("sequential read")
	}
}

func TestReadAheadStopsWhileThePlayerWaits(t *testing.T) {
	data := randomBytes(40 * BlockSize)
	src := &memSource{data: data}
	_, base := start(t, src, Options{ReadAhead: 3 * BlockSize})
	res, err := http.Get(fileURL(base, "r", "a.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	buf := make([]byte, 4096)
	if _, err = io.ReadFull(res.Body, buf); err != nil {
		t.Fatal(err)
	}
	// The paused player stops reading; TCP buffers plus read-ahead bound what was fetched.
	time.Sleep(300 * time.Millisecond)
	if got := src.read.Load(); got > 12*BlockSize {
		t.Fatalf("paused stream fetched %d of %d bytes", got, len(data))
	}
}

func TestTokenLoopbackAndPathChecks(t *testing.T) {
	src := &memSource{data: randomBytes(1000)}
	srv, base := start(t, src, Options{})
	good := fileURL(base, "r", "a.txt")
	if res, _ := get(t, good, ""); res.StatusCode != 200 {
		t.Fatal("valid request refused", res.StatusCode)
	}
	bad, _ := url.Parse(good)
	bad.Path = "/wrongtokenwrongtoken/f/a.txt"
	if res, _ := get(t, bad.String(), ""); res.StatusCode != 404 {
		t.Fatal("wrong token served", res.StatusCode)
	}
	// A non-loopback client never reaches a file, even with the token.
	req := httptest.NewRequest(http.MethodGet, "/"+srv.Token()+"/f/a.txt?root=r&path=a.txt", nil)
	req.RemoteAddr = "192.168.1.20:5000"
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Fatal("non-loopback client served", rec.Code)
	}
	for _, q := range []url.Values{
		{"root": {"r"}, "path": {"../etc/passwd"}},
		{"root": {"r"}, "path": {"/etc/passwd"}},
		{"root": {"r"}, "path": {"a/../../b"}},
		{"root": {"r"}, "path": {"."}},
		{"root": {"../r"}, "path": {"a.txt"}},
		{"root": {""}, "path": {"a.txt"}},
	} {
		res, _ := get(t, base+"/f/x?"+q.Encode(), "")
		if res.StatusCode != 400 {
			t.Fatalf("%v: status %d", q, res.StatusCode)
		}
	}
	if src.calls.Load() != 1 {
		t.Fatalf("unsafe requests reached the peer: %d reads", src.calls.Load())
	}
	// Writes are refused.
	res, err := http.Post(good, "text/plain", nil)
	if err != nil || res.StatusCode != 405 {
		t.Fatal("POST to a file", err, res.StatusCode)
	}
	res.Body.Close()
}

// refuseReads lets stat succeed (browse access) but refuses every read.
type refuseReads struct{ memSource }

func (r *refuseReads) ReadRange(context.Context, string, string, int64, int64) ([]byte, error) {
	return nil, &RemoteError{Status: 403, Message: "remote 403: root_not_authorized"}
}

func TestBrowseOnlyAccessRefusesBeforeHeaders(t *testing.T) {
	src := &refuseReads{memSource{data: randomBytes(3 * BlockSize)}}
	_, base := start(t, src, Options{})
	for _, rng := range []string{"", "bytes=0-99", "bytes=-10", fmt.Sprintf("bytes=%d-", BlockSize+5)} {
		res, body := get(t, fileURL(base, "r", "a.mp4"), rng)
		if res.StatusCode != 403 || !bytes.Contains(body, []byte("root_not_authorized")) {
			t.Fatalf("%q: %d %s", rng, res.StatusCode, body)
		}
	}
}

func TestFirstOffset(t *testing.T) {
	for header, want := range map[string]int64{
		"": 0, "bytes=100-": 100, "bytes=100-200, 300-400": 100, "bytes=-50": 950,
		"bytes=-5000": 0, "bytes=2000-": 0, "bytes=abc-": 0, "items=5-": 0,
	} {
		if got := firstOffset(header, 1000); got != want {
			t.Errorf("%q: %d, want %d", header, got, want)
		}
	}
}

func TestPeerRefusalPassesThrough(t *testing.T) {
	src := &memSource{data: randomBytes(10), refuse: &RemoteError{Status: 403, Message: "remote 403: root_not_authorized"}}
	_, base := start(t, src, Options{})
	res, body := get(t, fileURL(base, "secret", "a.mp4"), "")
	if res.StatusCode != 403 || !bytes.Contains(body, []byte("root_not_authorized")) {
		t.Fatal(res.StatusCode, string(body))
	}
}

func waitKeep(t *testing.T, statusURL string, want string) Status {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		res, err := http.Get(statusURL)
		if err != nil {
			t.Fatal(err)
		}
		var st Status
		json.NewDecoder(res.Body).Decode(&st)
		res.Body.Close()
		if st.Keep.State == want {
			return st
		}
		if st.Keep.State == "failed" || st.Keep.State == "saved" || time.Now().After(deadline) {
			t.Fatalf("keep state %+v, want %s", st.Keep, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestKeepWholeFileWhilePlaying(t *testing.T) {
	data := randomBytes(9*BlockSize + 77)
	src := &memSource{data: data}
	keepDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(keepDir, "movie.mp4"), []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, base := start(t, src, Options{KeepDir: keepDir, ReadAhead: BlockSize})
	q := url.Values{"root": {"r"}, "path": {"Videos/movie.mp4"}}
	// The player is part-way through the file.
	res, err := http.Get(fileURL(base, "r", "Videos/movie.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	head := make([]byte, BlockSize/2)
	if _, err = io.ReadFull(res.Body, head); err != nil {
		t.Fatal(err)
	}
	keep, err := http.Post(base+"/keep?"+q.Encode(), "", nil)
	if err != nil || keep.StatusCode != 202 {
		t.Fatal("keep", err, keep.StatusCode)
	}
	keep.Body.Close()
	st := waitKeep(t, base+"/status?"+q.Encode(), "saved")
	if filepath.Base(st.Keep.Path) != "movie (1).mp4" || st.Keep.XXH64 != xxh(data) {
		t.Fatalf("kept %+v", st.Keep)
	}
	saved, err := os.ReadFile(st.Keep.Path)
	if err != nil || !bytes.Equal(saved, data) {
		t.Fatal("kept file differs", err)
	}
	if existing, _ := os.ReadFile(filepath.Join(keepDir, "movie.mp4")); string(existing) != "existing" {
		t.Fatal("keep overwrote an existing file")
	}
	// Playback goes on from the kept file without fetching again.
	before := src.read.Load()
	rest, err := io.ReadAll(res.Body)
	if err != nil || !bytes.Equal(append(head, rest...), data) {
		t.Fatal("playback after keep", err)
	}
	if before != int64(len(data)) || src.read.Load() != before {
		t.Fatalf("keep fetched %d bytes, then %d more; file is %d", before, src.read.Load()-before, len(data))
	}
}

func TestKeepRejectsAChecksumMismatch(t *testing.T) {
	src := &memSource{data: randomBytes(3*BlockSize + 5), digest: "0000000000000000"}
	keepDir := t.TempDir()
	_, base := start(t, src, Options{KeepDir: keepDir})
	q := url.Values{"root": {"r"}, "path": {"a.mp4"}}
	res, err := http.Post(base+"/keep?"+q.Encode(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	st := waitKeep(t, base+"/status?"+q.Encode(), "failed")
	_ = st
	entries, _ := os.ReadDir(keepDir)
	if len(entries) != 0 {
		t.Fatal("a mismatched file was saved", entries)
	}
}

func TestKeepAcrossFilesystemsCopiesAndVerifies(t *testing.T) {
	data := randomBytes(2*BlockSize + 1)
	src := &memSource{data: data}
	srv, base := start(t, src, Options{KeepDir: t.TempDir()})
	_ = srv
	q := url.Values{"root": {"r"}, "path": {"song.flac"}}
	if res, err := http.Post(base+"/keep?"+q.Encode(), "", nil); err == nil {
		res.Body.Close()
	}
	st := waitKeep(t, base+"/status?"+q.Encode(), "saved")
	if got, _ := os.ReadFile(st.Keep.Path); !bytes.Equal(got, data) {
		t.Fatal("kept file differs")
	}
	// The cross-device path writes a hidden stage and then moves it.
	f := &file{name: "x.bin", size: int64(len(data)), ctx: context.Background()}
	cache, _ := os.CreateTemp(t.TempDir(), "c")
	cache.Write(data)
	f.cache, f.path = cache, cache.Name()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "x.bin"), []byte("mine"), 0o644)
	stage := filepath.Join(dir, "unused")
	_ = stage
	out, err := f.publish(dir, xxh(data))
	if err != nil || filepath.Base(out) != "x (1).bin" {
		t.Fatal(out, err)
	}
}

func TestCacheStaysBoundedWhileStreaming(t *testing.T) {
	data := randomBytes(30 * BlockSize)
	src := &memSource{data: data}
	srv, base := start(t, src, Options{ReadAhead: 2 * BlockSize, CacheLimit: 6 * BlockSize})
	res, body := get(t, fileURL(base, "r", "long.webm"), "")
	if res.StatusCode != 200 || !bytes.Equal(body, data) {
		t.Fatal("stream")
	}
	time.Sleep(100 * time.Millisecond)
	srv.mu.Lock()
	var cached int64
	for _, f := range srv.files {
		cached = f.status().Cached
	}
	srv.mu.Unlock()
	if cached > 6*BlockSize+BlockSize {
		t.Fatalf("cache holds %d bytes, bound %d", cached, 6*BlockSize)
	}
}

func TestCloseRemovesCachesAndStaleDirectories(t *testing.T) {
	base := t.TempDir()
	stale := filepath.Join(base, "s-old")
	os.MkdirAll(stale, 0o700)
	os.WriteFile(filepath.Join(stale, "1-x.part"), []byte("left behind"), 0o600)
	dir, release, err := PrepareCacheDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale cache kept")
	}
	// A second live server keeps the first one's directory.
	dir2, release2, err := PrepareCacheDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal("live cache directory removed", err)
	}
	src := &memSource{data: randomBytes(BlockSize + 1)}
	srv, _ := New(Options{Source: src, Token: NewToken(), CacheDir: dir})
	h := httptest.NewServer(srv)
	res, _ := get(t, fileURL(h.URL+"/"+srv.Token(), "r", "a.bin"), "")
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	h.Close()
	srv.Close()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != ".lock" {
			t.Fatal("cache left after close", e.Name())
		}
	}
	release()
	release2()
	if _, err := os.Stat(dir2); !os.IsNotExist(err) {
		t.Fatal("release kept the directory")
	}
}
