package integration

import (
	"bytes"
	"context"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/transfer"
	"covey/internal/transport"
	"covey/protocol"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeTransport exercises a stream provider whose identifier is unrelated to LAN.
type fakeTransport struct{ address string }

func (*fakeTransport) ID() string { return "test-stream-v1" }
func (*fakeTransport) Capabilities() transport.Capabilities {
	return transport.Capabilities{Version: 1, Streams: true}
}
func (*fakeTransport) DiscoverCandidates(context.Context) ([]transport.Candidate, error) {
	return nil, nil
}
func (*fakeTransport) Probe(_ context.Context, c transport.Candidate) (transport.Candidate, error) {
	return c, nil
}
func (p *fakeTransport) Dial(ctx context.Context, _ transport.Candidate) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp", p.address)
}
func (*fakeTransport) Listen(context.Context, string) (net.Listener, error) { return nil, nil }
func (*fakeTransport) NetworkCost(transport.Candidate) transport.NetworkCost {
	return transport.NetworkCost{Known: true}
}
func (*fakeTransport) Close() error { return nil }

type seekReader struct{ *bytes.Reader }

func (seekReader) Close() error { return nil }

type fakeFiles struct{ data []byte }

func (*fakeFiles) ID() string { return "memory" }
func (*fakeFiles) Scope() filesproviders.Scope {
	return filesproviders.Scope{Version: 1, RootID: "memory", Read: true}
}
func (*fakeFiles) List(context.Context, string, string, int) (protocol.Listing, error) {
	return protocol.Listing{Entries: []protocol.Entry{{Name: "hello.txt", Path: "hello.txt", Kind: "file"}}}, nil
}
func (f *fakeFiles) Stat(_ context.Context, p string) (protocol.Entry, error) {
	if p == "." {
		return protocol.Entry{Kind: "directory"}, nil
	}
	return protocol.Entry{Name: "hello.txt", Path: p, Kind: "file", Size: int64(len(f.data))}, nil
}
func (f *fakeFiles) OpenRead(context.Context, string) (io.ReadSeekCloser, error) {
	return seekReader{bytes.NewReader(f.data)}, nil
}
func (*fakeFiles) OpenWriteStaged(context.Context, string) (filesproviders.StagedWrite, error) {
	return nil, filesproviders.ErrReadOnly
}
func (*fakeFiles) Close() error { return nil }
func open(t *testing.T, name string) (*storage.Store, *auth.Identity) {
	t.Helper()
	s, err := storage.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	id, err := auth.Load(s, name)
	if err != nil {
		t.Fatal(err)
	}
	return s, id
}

func TestMutualPairBrowsePullAndRevocation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, host := open(t, "laptop")
	cs, phone := open(t, "phone")
	reg := &filesproviders.Registry{}
	data := []byte("hello from a transport-independent filesystem\n")
	if err := reg.Register(&fakeFiles{data: data}); err != nil {
		t.Fatal(err)
	}
	if err := s.Export("memory", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	h := httptest.NewUnstartedServer(server.New(s, host, reg).Handler())
	h.TLS = host.ServerTLS()
	h.StartTLS()
	t.Cleanup(h.Close)
	address := strings.TrimPrefix(h.URL, "https://")
	p := &fakeTransport{address: address}
	c := client.New(phone, cs, p, transport.Candidate{DeviceID: host.ID, Endpoint: address})
	t.Cleanup(c.Close)
	var roots []protocol.Root
	// Bypass the client's own local policy to test the server boundary itself.
	raw, err := http.NewRequestWithContext(ctx, "GET", h.URL+"/v1/files/roots", nil)
	if err != nil {
		t.Fatal(err)
	}
	raw.Header.Set("X-Covey-Version", "1")
	response, err := c.HTTP.Do(raw)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 403 {
		t.Fatalf("server allowed unpaired certificate: %d", response.StatusCode)
	}
	raw.Header.Set("X-Covey-Version", "99")
	response, err = c.HTTP.Do(raw)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 426 {
		t.Fatal("unsupported protocol was not rejected")
	}
	if c.JSON(ctx, "/v1/files/roots", nil, &roots) == nil {
		t.Fatal("unpaired request allowed")
	}
	inv, err := host.Invite(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkInviteManual(inv.Token); err != nil { // these tests approve the roots by hand
		t.Fatal(err)
	}
	status, err := c.RequestPair(ctx, inv, phone.Name)
	if err != nil || status.Status != "pending" {
		t.Fatal(status, err)
	}
	if c.FinishPair(ctx) == nil {
		t.Fatal("pair completed without server approval")
	}
	if err = s.Approve(phone.ID, []string{"memory"}, time.Hour, 10000); err != nil {
		t.Fatal(err)
	}
	if err = c.FinishPair(ctx); err != nil {
		t.Fatal(err)
	}
	if err = c.JSON(ctx, "/v1/files/roots", nil, &roots); err != nil || len(roots) != 1 {
		t.Fatal(roots, err)
	}
	var listing protocol.Listing
	if err = c.JSON(ctx, "/v1/files/list", url.Values{"root": {"memory"}, "path": {"."}}, &listing); err != nil || len(listing.Entries) != 1 {
		t.Fatal(listing, err)
	}
	var manifest protocol.Manifest
	if err = c.JSON(ctx, "/v1/files/manifest", url.Values{"root": {"memory"}, "path": {"."}}, &manifest); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "received")
	if _, err = transfer.Pull(ctx, c, host.ID, manifest, dest, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "hello.txt"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("pull mismatch", err)
	}
	if err = c.JSON(ctx, "/v1/files/list", url.Values{"root": {"memory"}, "path": {"../escape"}}, &listing); err == nil {
		t.Fatal("traversal allowed")
	}
	if err = c.JSON(ctx, "/v1/files/list", url.Values{"root": {"secret"}}, &listing); err == nil {
		t.Fatal("unauthorized root allowed")
	}
	// Same persistent TLS connection must enforce revocation on every operation.
	if err = s.Revoke(phone.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = c.ReadRange(ctx, "memory", "hello.txt", 0, 1); err == nil {
		t.Fatal("revoked peer continued reading")
	}
}
func TestPinnedTLSAndPersistentIdentity(t *testing.T) {
	t.Parallel()
	s, host := open(t, "host")
	reloaded, err := auth.Load(s, "")
	if err != nil || reloaded.ID != host.ID {
		t.Fatal("identity not persistent", err)
	}
	cs, phone := open(t, "phone")
	reg := &filesproviders.Registry{}
	h := httptest.NewUnstartedServer(server.New(s, host, reg).Handler())
	h.TLS = host.ServerTLS()
	h.StartTLS()
	t.Cleanup(h.Close)
	addr := strings.TrimPrefix(h.URL, "https://")
	c := client.New(phone, cs, &fakeTransport{address: addr}, transport.Candidate{DeviceID: strings.Repeat("f", 64), Endpoint: addr})
	defer c.Close()
	inv, err := host.Invite(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkInviteManual(inv.Token); err != nil { // these tests approve the roots by hand
		t.Fatal(err)
	}
	inv.ID = strings.Repeat("f", 64)
	if _, err = c.RequestPair(context.Background(), inv, "phone"); err == nil {
		t.Fatal("wrong server pin accepted")
	}
}

func TestStreamingTarPullOverMTLS(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, host := open(t, "host")
	cs, phone := open(t, "phone")
	srcDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(srcDir, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		p := filepath.Join(srcDir, "sub", "item-"+string(rune('a'+i))+".txt")
		if err := os.WriteFile(p, []byte("tar integration payload\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	np, err := filesproviders.NewNative("tree", srcDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { np.Close() })
	reg := &filesproviders.Registry{}
	if err := reg.Register(np); err != nil {
		t.Fatal(err)
	}
	if err := s.Export("tree", srcDir); err != nil {
		t.Fatal(err)
	}
	h := httptest.NewUnstartedServer(server.New(s, host, reg).Handler())
	h.TLS = host.ServerTLS()
	h.StartTLS()
	t.Cleanup(h.Close)
	addr := strings.TrimPrefix(h.URL, "https://")
	c := client.New(phone, cs, &fakeTransport{address: addr}, transport.Candidate{DeviceID: host.ID, Endpoint: addr})
	t.Cleanup(c.Close)
	inv, err := host.Invite(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkInviteManual(inv.Token); err != nil { // these tests approve the roots by hand
		t.Fatal(err)
	}
	if _, err := c.RequestPair(ctx, inv, phone.Name); err != nil {
		t.Fatal(err)
	}
	if err := s.Approve(phone.ID, []string{"tree"}, time.Hour, 10<<20); err != nil {
		t.Fatal(err)
	}
	if err := c.FinishPair(ctx); err != nil {
		t.Fatal(err)
	}
	var manifest protocol.Manifest
	if err := c.JSON(ctx, "/v1/files/manifest", url.Values{"root": {"tree"}, "path": {"."}}, &manifest); err != nil {
		t.Fatal(err)
	}
	if !transfer.ShouldUseTar(manifest) {
		t.Fatal("expected ShouldUseTar=true")
	}
	stream, codec, err := c.OpenTar(ctx, "tree", ".", "adaptive")
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "pulled-tree")
	receipt, err := transfer.PullTar(ctx, stream, codec, host.ID, manifest, dest, nil)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Files != 20 || receipt.Mode != "tar" || receipt.MiBPerSecond <= 0 {
		t.Fatalf("unexpected tar receipt: %+v", receipt)
	}
	got, err := os.ReadFile(filepath.Join(dest, "sub", "item-a.txt"))
	if err != nil || string(got) != "tar integration payload\n" {
		t.Fatalf("extracted file mismatch: %v", err)
	}
}

type failingSource struct {
	inner     transfer.Source
	failAfter int
	calls     int
}

func (f *failingSource) ReadRange(ctx context.Context, root, p string, o, n int64) ([]byte, error) {
	f.calls++
	if f.calls > f.failAfter {
		return nil, io.ErrUnexpectedEOF
	}
	return f.inner.ReadRange(ctx, root, p, o, n)
}

func TestTransferDisruptionResumesOverAlternateRoute(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, host := open(t, "host")
	cs, phone := open(t, "phone")
	big := make([]byte, transfer.ChunkSize+4096)
	for i := range big {
		big[i] = byte(i % 251)
	}
	reg := &filesproviders.Registry{}
	if err := reg.Register(&fakeFiles{data: big}); err != nil {
		t.Fatal(err)
	}
	if err := s.Export("memory", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	h := httptest.NewUnstartedServer(server.New(s, host, reg).Handler())
	h.TLS = host.ServerTLS()
	h.StartTLS()
	t.Cleanup(h.Close)
	addr := strings.TrimPrefix(h.URL, "https://")
	c1 := client.New(phone, cs, &fakeTransport{address: addr}, transport.Candidate{DeviceID: host.ID, Endpoint: addr})
	t.Cleanup(c1.Close)
	inv, err := host.Invite(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkInviteManual(inv.Token); err != nil { // these tests approve the roots by hand
		t.Fatal(err)
	}
	if _, err := c1.RequestPair(ctx, inv, phone.Name); err != nil {
		t.Fatal(err)
	}
	if err := s.Approve(phone.ID, []string{"memory"}, time.Hour, 10<<20); err != nil {
		t.Fatal(err)
	}
	if err := c1.FinishPair(ctx); err != nil {
		t.Fatal(err)
	}
	var manifest protocol.Manifest
	if err := c1.JSON(ctx, "/v1/files/manifest", url.Values{"root": {"memory"}, "path": {"."}}, &manifest); err != nil {
		t.Fatal(err)
	}

	dest := filepath.Join(t.TempDir(), "resumed.bin")
	dropping := &failingSource{inner: c1, failAfter: 1}
	_, initialErr := transfer.Pull(ctx, dropping, host.ID, manifest, dest, nil)
	if initialErr == nil {
		t.Fatal("expected mid-transfer disruption")
	}
	resumeOffset := make(chan string, 1)
	resumeHandler := server.New(s, host, reg).Handler()
	alternate := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/files/stream" {
			select {
			case resumeOffset <- r.URL.Query().Get("offset"):
			default:
			}
		}
		resumeHandler.ServeHTTP(w, r)
	}))
	alternate.TLS = host.ServerTLS()
	alternate.StartTLS()
	t.Cleanup(alternate.Close)
	alternateAddr := strings.TrimPrefix(alternate.URL, "https://")

	var switchedTo string
	var opens, waiting int
	receipt, usedRoute, err := transfer.RecoverPull(
		ctx,
		[]transfer.Route{
			{
				Name: "tailnet",
				Open: func(ctx context.Context) (transfer.Source, string, func(), error) {
					opens++
					if opens == 1 {
						return nil, "", nil, io.ErrUnexpectedEOF
					}
					c2 := client.New(phone, cs, &fakeTransport{address: alternateAddr}, transport.Candidate{DeviceID: host.ID, Endpoint: alternateAddr})
					var device protocol.Device
					if err := c2.JSON(ctx, "/v1/device", nil, &device); err != nil {
						c2.Close()
						return nil, "", nil, err
					}
					return c2, alternateAddr, c2.Close, nil
				},
			},
		},
		host.ID,
		manifest,
		dest,
		initialErr,
		transfer.ChunkSize,
		nil,
		func(event transfer.RecoveryEvent) {
			if event.State == "waiting" {
				waiting++
			}
			if event.State == "resuming" {
				switchedTo = event.Transport
			}
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if waiting != 1 || opens != 2 || usedRoute != "tailnet" || switchedTo != "tailnet" || receipt.Bytes != int64(len(big)) {
		t.Fatalf("unexpected resume outcome: route=%s switched=%s receipt=%+v", usedRoute, switchedTo, receipt)
	}
	select {
	case offset := <-resumeOffset:
		if offset != strconv.Itoa(transfer.ChunkSize) {
			t.Fatalf("alternate route requested offset %s instead of %d", offset, transfer.ChunkSize)
		}
	default:
		t.Fatal("alternate endpoint received no resumed file stream")
	}
	got, err := os.ReadFile(filepath.Join(dest, "hello.txt"))
	if err != nil || !bytes.Equal(got, big) {
		t.Fatalf("resumed file mismatch: %v", err)
	}
}

// A valid invitation is the owner's approval: scanning it pairs both sides at once, with no
// second approval on the inviting device. Services start off; once on, the exported roots work.
func TestInvitationPairsBothSidesWithoutSecondApproval(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, host := open(t, "laptop")
	cs, phone := open(t, "phone")
	if err := s.Export("memory", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	reg := &filesproviders.Registry{}
	if err := reg.Register(&fakeFiles{data: []byte("hello\n")}); err != nil {
		t.Fatal(err)
	}
	h := httptest.NewUnstartedServer(server.New(s, host, reg).Handler())
	h.TLS = host.ServerTLS()
	h.StartTLS()
	t.Cleanup(h.Close)
	address := strings.TrimPrefix(h.URL, "https://")
	c := client.New(phone, cs, &fakeTransport{address: address}, transport.Candidate{DeviceID: host.ID, Endpoint: address})
	t.Cleanup(c.Close)

	inv, err := host.Invite(s)
	if err != nil {
		t.Fatal(err)
	}
	status, err := c.RequestPair(ctx, inv, phone.Name)
	if err != nil || status.Status != "paired" {
		t.Fatalf("pair status %+v err=%v, want paired at once", status, err)
	}
	if p, err := s.Peer(phone.ID); err != nil || p.Status != "paired" {
		t.Fatalf("inviting device records %+v %v", p, err)
	}
	if p, err := cs.Peer(host.ID); err != nil || p.Status != "paired" {
		t.Fatalf("scanning device records %+v %v", p, err)
	}
	if err = c.FinishPair(ctx); err != nil {
		t.Fatalf("finishing needs no approval: %v", err)
	}
	// Both sides start with every service off; the owner turns on what the device needs.
	for side, store := range map[string]*storage.Store{"inviting": s, "scanning": cs} {
		peer := phone.ID
		if side == "scanning" {
			peer = host.ID
		}
		if acc, err := store.PeerAccess(ctx, peer); err != nil || !acc.Explicit || len(acc.Resources) != 0 {
			t.Fatalf("%s device access %+v %v, want explicit and empty", side, acc, err)
		}
	}
	var roots []protocol.Root
	if err = c.JSON(ctx, "/v1/files/roots", nil, &roots); err == nil && len(roots) != 0 {
		t.Fatalf("roots listed before files were turned on: %v", roots)
	}
	if _, err = s.SetPeerAccess(ctx, phone.ID, []string{"files:browse"}); err != nil {
		t.Fatal(err)
	}
	if err = c.JSON(ctx, "/v1/files/roots", nil, &roots); err != nil || len(roots) != 1 {
		t.Fatalf("roots %v err=%v", roots, err)
	}
	// The token is single-use.
	other := client.New(phone, cs, &fakeTransport{address: address}, transport.Candidate{DeviceID: host.ID, Endpoint: address})
	t.Cleanup(other.Close)
	if _, err = other.RequestPair(ctx, inv, phone.Name); err == nil {
		t.Fatal("a used invitation paired again")
	}
}

// A phone paired with a laptop and a tablet can introduce them to each other: neither needs an
// invitation, and the tablet gets no more on the laptop than the phone has there.
func TestIntroductionPairsTwoDevicesThroughAThirdWithoutAnInvitation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ls, laptop := open(t, "laptop")
	ps, phone := open(t, "phone")
	xs, tablet := open(t, "tablet")
	reg := func() *filesproviders.Registry {
		r := &filesproviders.Registry{}
		if err := r.Register(&fakeFiles{data: []byte("x")}); err != nil {
			t.Fatal(err)
		}
		return r
	}
	pair := func(s *storage.Store, id, name string) {
		if _, err := s.DB.Exec("INSERT INTO peers(id,name,status,expires) VALUES(?,?,'paired',0)", id, name); err != nil {
			t.Fatal(err)
		}
	}
	// Direct pairings: phone–laptop and phone–tablet, in both directions.
	pair(ls, phone.ID, "phone")
	pair(ps, laptop.ID, "laptop")
	pair(xs, phone.ID, "phone")
	pair(ps, tablet.ID, "tablet")
	for _, s := range []*storage.Store{ls, xs} {
		if _, err := s.SetPeerAccess(ctx, phone.ID, []string{"files:read", "share:text", "introduce"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ls.Export("memory", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := ls.DB.Exec("INSERT INTO grants(peer,root,browse,read,expires,quota) VALUES(?,?,1,1,?,?)", phone.ID, "memory", time.Now().Add(time.Hour).Unix(), 1<<20); err != nil {
		t.Fatal(err)
	}
	serve := func(s *storage.Store, id *auth.Identity) string {
		h := httptest.NewUnstartedServer(server.New(s, id, reg()).Handler())
		h.TLS = id.ServerTLS()
		h.StartTLS()
		t.Cleanup(h.Close)
		return strings.TrimPrefix(h.URL, "https://")
	}
	laptopAddr, tabletAddr := serve(ls, laptop), serve(xs, tablet)
	dial := func(from *auth.Identity, fs *storage.Store, to *auth.Identity, addr string) *client.Client {
		c := client.New(from, fs, &fakeTransport{address: addr}, transport.Candidate{DeviceID: to.ID, Endpoint: addr})
		t.Cleanup(c.Close)
		return c
	}
	// The tablet is not yet known to the laptop.
	if _, err := ls.Peer(tablet.ID); err == nil {
		t.Fatal("tablet unexpectedly known")
	}
	pl := dial(phone, ps, laptop, laptopAddr)
	px := dial(phone, ps, tablet, tabletAddr)
	want := []string{"files:read", "ssh", "introduce", "share:text"}
	res, err := pl.Introduce(ctx, protocol.IntroduceRequest{Action: "add", Peer: protocol.IntroducedPeer{ID: tablet.ID, Name: "tablet"}, Access: want})
	if err != nil || res.Status != "introduced" {
		t.Fatalf("introduce on laptop: %+v %v", res, err)
	}
	if slices.Contains(res.Access, "ssh") || slices.Contains(res.Access, "introduce") {
		t.Fatalf("the tablet got more than the phone holds on the laptop: %v", res.Access)
	}
	if res, err = px.Introduce(ctx, protocol.IntroduceRequest{Action: "add", Peer: protocol.IntroducedPeer{ID: laptop.ID, Name: "laptop"}, Access: want}); err != nil || res.Status != "introduced" {
		t.Fatalf("introduce on tablet: %+v %v", res, err)
	}
	// Now the tablet reaches the laptop directly with no invitation.
	tl := dial(tablet, xs, laptop, laptopAddr)
	var roots []protocol.Root
	if err = tl.JSON(ctx, "/v1/files/roots", nil, &roots); err != nil || len(roots) != 1 {
		t.Fatalf("tablet cannot use the laptop: roots=%v err=%v", roots, err)
	}
	// And the laptop reaches the tablet.
	lt := dial(laptop, ls, tablet, tabletAddr)
	var device protocol.Device
	if err = lt.JSON(ctx, "/v1/device", nil, &device); err != nil || device.ID != tablet.ID {
		t.Fatalf("laptop cannot reach the tablet: %+v %v", device, err)
	}
	// The tablet cannot introduce anyone: it was not given that right.
	if _, err = tl.Introduce(ctx, protocol.IntroduceRequest{Action: "add", Peer: protocol.IntroducedPeer{ID: strings.Repeat("a", 64), Name: "stranger"}}); err == nil {
		t.Fatal("an introduced device introduced a stranger")
	}
	// A device without the grant cannot introduce either: the phone's grant is on the laptop only.
	if _, err = ls.SetPeerAccess(ctx, phone.ID, []string{"files:read"}); err != nil {
		t.Fatal(err)
	}
	if _, err = pl.Introduce(ctx, protocol.IntroduceRequest{Action: "add", Peer: protocol.IntroducedPeer{ID: strings.Repeat("b", 64), Name: "other"}}); err == nil {
		t.Fatal("introduction accepted after the grant was withdrawn")
	}
	// Taking an introduction back works only for the device that made it (the grant is gone now).
	if _, err = xs.SetPeerAccess(ctx, phone.ID, []string{"introduce"}); err != nil {
		t.Fatal(err)
	}
	if res, err = px.Introduce(ctx, protocol.IntroduceRequest{Action: "remove", Peer: protocol.IntroducedPeer{ID: laptop.ID}}); err != nil || res.Status != "removed" {
		t.Fatalf("remove: %+v %v", res, err)
	}
	if _, err = xs.Peer(laptop.ID); err == nil {
		t.Fatal("introduction not taken back")
	}
}
