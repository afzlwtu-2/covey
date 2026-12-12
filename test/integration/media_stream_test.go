package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/mediastream"
	"covey/internal/server"
	"covey/internal/transport"

	"github.com/cespare/xxhash/v2"
)

// countingSource records how many file bytes crossed the peer link.
type countingSource struct {
	mediastream.PeerSource
	read atomic.Int64
}

func (c *countingSource) ReadRange(ctx context.Context, root, rel string, off, n int64) ([]byte, error) {
	data, err := c.PeerSource.ReadRange(ctx, root, rel, off, n)
	c.read.Add(int64(len(data)))
	return data, err
}

// TestStreamPeerFileWithRangesAndKeep plays a paired device's file through the
// loopback stream server over real mTLS: ranges, a seek that fetches only a
// buffer, grant and path refusals, keep-whole-file with XXH64, and revocation.
func TestStreamPeerFileWithRangesAndKeep(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, host := open(t, "host")
	cs, laptop := open(t, "laptop")
	srcDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(srcDir, "Videos"), 0o755); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 24<<20+4321)
	rand.Read(data)
	if err := os.WriteFile(filepath.Join(srcDir, "Videos", "clip.mp4"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	np, err := filesproviders.NewNative("media", srcDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { np.Close() })
	reg := &filesproviders.Registry{}
	if err := reg.Register(np); err != nil {
		t.Fatal(err)
	}
	if err := s.Export("media", srcDir); err != nil {
		t.Fatal(err)
	}
	h := httptest.NewUnstartedServer(server.New(s, host, reg).Handler())
	h.TLS = host.ServerTLS()
	h.StartTLS()
	t.Cleanup(h.Close)
	addr := strings.TrimPrefix(h.URL, "https://")
	c := client.New(laptop, cs, &fakeTransport{address: addr}, transport.Candidate{DeviceID: host.ID, Endpoint: addr})
	t.Cleanup(c.Close)
	inv, err := host.Invite(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkInviteManual(inv.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RequestPair(ctx, inv, laptop.Name); err != nil {
		t.Fatal(err)
	}
	if err := s.Approve(laptop.ID, []string{"media"}, time.Hour, 1<<30); err != nil {
		t.Fatal(err)
	}
	if err := c.FinishPair(ctx); err != nil {
		t.Fatal(err)
	}

	src := &countingSource{PeerSource: mediastream.PeerSource{Client: c}}
	keepDir := t.TempDir()
	token := mediastream.NewToken()
	srv, err := mediastream.New(mediastream.Options{Source: src, Token: token, CacheDir: t.TempDir(), KeepDir: keepDir, ReadAhead: 4 << 20})
	if err != nil {
		t.Fatal(err)
	}
	loop := httptest.NewServer(srv)
	t.Cleanup(func() {
		loop.Close()
		srv.Close()
	})
	base := loop.URL + "/" + token
	q := url.Values{"root": {"media"}, "path": {"Videos/clip.mp4"}}
	fileURL := base + "/f/clip.mp4?" + q.Encode()
	get := func(u, rng string) (int, []byte) {
		req, _ := http.NewRequest(http.MethodGet, u, nil)
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, body
	}

	// A seek to the middle reads the requested bytes plus a bounded buffer.
	mid := int64(len(data) / 2)
	status, body := get(fileURL, fmt.Sprintf("bytes=%d-%d", mid, mid+65535))
	if status != 206 || !bytes.Equal(body, data[mid:mid+65536]) {
		t.Fatal("middle range", status, len(body))
	}
	time.Sleep(300 * time.Millisecond)
	seekBytes := src.read.Load()
	if seekBytes > 8<<20 {
		t.Fatalf("seek fetched %d of %d bytes", seekBytes, len(data))
	}
	t.Logf("seek to %d fetched %d bytes of %d", mid, seekBytes, len(data))
	status, body = get(fileURL, "bytes=-1000")
	if status != 206 || !bytes.Equal(body, data[len(data)-1000:]) {
		t.Fatal("suffix range", status)
	}
	if status, _ = get(fileURL, fmt.Sprintf("bytes=%d-", len(data)+10)); status != 416 {
		t.Fatal("unsatisfiable range", status)
	}

	// Path escapes never leave this device; the peer refuses them too.
	if status, _ = get(base+"/f/x?root=media&path=..%2F..%2Fetc%2Fpasswd", ""); status != 400 {
		t.Fatal("path escape", status)
	}
	var re *mediastream.RemoteError
	if _, err := src.PeerSource.ReadRange(ctx, "media", "../outside", 0, 1); !errors.As(err, &re) || re.Status != 400 {
		t.Fatal("peer accepted an escape", err)
	}
	// A root the owner did not grant is refused by the peer.
	if status, body = get(base+"/f/a?root=secret&path=a.mp4", ""); status != 403 {
		t.Fatal("ungranted root", status, string(body))
	}

	// Keep whole file: fills the rest, checks XXH64 against the peer, saves.
	res, err := http.Post(base+"/keep?"+q.Encode(), "", nil)
	if err != nil || res.StatusCode != 202 {
		t.Fatal("keep", err)
	}
	res.Body.Close()
	var st mediastream.Status
	for deadline := time.Now().Add(30 * time.Second); ; {
		res, err := http.Get(base + "/status?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		json.NewDecoder(res.Body).Decode(&st)
		res.Body.Close()
		if st.Keep.State == "saved" || st.Keep.State == "failed" || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	h64 := xxhash.New()
	h64.Write(data)
	want := hex.EncodeToString(h64.Sum(nil))
	if st.Keep.State != "saved" || st.Keep.XXH64 != want {
		t.Fatalf("keep %+v, want XXH64 %s", st.Keep, want)
	}
	saved, err := os.ReadFile(filepath.Join(keepDir, "clip.mp4"))
	if err != nil || !bytes.Equal(saved, data) {
		t.Fatal("saved copy differs", err)
	}
	if total := src.read.Load(); total > int64(len(data))+8<<20 {
		t.Fatalf("keep refetched cached blocks: %d bytes for a %d byte file", total, len(data))
	}

	// Revocation ends access for files not yet open.
	os.WriteFile(filepath.Join(srcDir, "Videos", "other.mp4"), data[:1000], 0o644)
	if err := s.Revoke(laptop.ID); err != nil {
		t.Fatal(err)
	}
	if status, _ = get(base+"/f/o?root=media&path=Videos%2Fother.mp4", ""); status != 403 {
		t.Fatal("revoked peer streamed", status)
	}
}
