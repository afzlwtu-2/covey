// Tests broken Termux mirror repair, universal model LAN sync, and architecture-safe Covey artifact sync.
package toolupdate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type fakePeerSource struct {
	peers  []Peer
	client *http.Client
}

func (f fakePeerSource) Peers() []Peer              { return f.peers }
func (f fakePeerSource) Client(string) *http.Client { return f.client }

type rewriteTransport struct {
	base   http.RoundTripper
	target string
}

func (r rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = "http"
	clone.URL.Host = strings.TrimPrefix(r.target, "http://")
	return r.base.RoundTrip(clone)
}

func TestRepairBrokenTermuxMirror(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "usr")
	aptDir := filepath.Join(prefix, "etc", "apt")
	if err := os.MkdirAll(aptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sources := filepath.Join(aptDir, "sources.list")
	orig := "deb https://linux.domainesia.com/applications/termux/termux-main stable main\n"
	if err := os.WriteFile(sources, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if !repairBrokenTermuxMirror([]string{"PREFIX=" + prefix}) {
		t.Fatal("expected broken mirror to be repaired")
	}
	got, err := os.ReadFile(sources)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "https://packages-cf.termux.dev/apt/termux-main") {
		t.Fatalf("unexpected sources.list: %s", got)
	}
	if _, err := os.Stat(sources + ".covey-bak"); err != nil {
		t.Fatalf("expected backup file: %v", err)
	}
	// Second run should be a no-op.
	if repairBrokenTermuxMirror([]string{"PREFIX=" + prefix}) {
		t.Fatal("expected Cloudflare mirror to need no repair")
	}
}

func TestUniversalModelAndArtifactLANSync(t *testing.T) {
	// Source device holds a universal speech model (Parakeet) + mismatched arch artifact.
	srcRoot := t.TempDir()
	srcState := filepath.Join(srcRoot, "covey")
	srcModel := filepath.Join(srcRoot, "speech", "parakeet-tdt-0.6b-v3")
	if err := os.MkdirAll(srcModel, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcModel, "model.tflite"), []byte("universal-model-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcModel, "verified"), []byte("abc123"), 0o600); err != nil {
		t.Fatal(err)
	}
	srcMgr := New(srcState, func() []string { return nil }, "/bin/sh")
	srv := httptest.NewServer(srcMgr.Mount(http.NotFoundHandler()))
	defer srv.Close()

	// Receiver device has no speech model yet.
	dstRoot := t.TempDir()
	dstState := filepath.Join(dstRoot, "covey")
	dstMgr := New(dstState, func() []string { return nil }, "/bin/sh")
	dstMgr.Peers = fakePeerSource{
		peers:  []Peer{{ID: "peer-src", Name: "Source"}},
		client: &http.Client{Transport: rewriteTransport{base: srv.Client().Transport, target: srv.URL}},
	}
	var gotArtifact *OfferArtifact
	dstMgr.OnCoveyArtifact = func(_ Peer, art OfferArtifact, _ string) {
		c := art
		gotArtifact = &c
	}

	offer := srcMgr.Offer()
	if len(offer.Models) != 1 || offer.Models[0].Arch != "any" || offer.Models[0].ID != "parakeet-tdt-0.6b-v3" {
		t.Fatalf("unexpected models offer: %+v", offer.Models)
	}
	// Add a fake mismatched-arch artifact to ensure receiver refuses it.
	wrongArch := "arm64"
	if runtime.GOARCH == "arm64" {
		wrongArch = "amd64"
	}
	offer.Covey = append(offer.Covey, OfferArtifact{
		Kind: "core", OS: runtime.GOOS, Arch: wrongArch, Version: "9.9.9", Size: 2 << 20, XXH64: "deadbeef",
	})

	dstMgr.syncPeerUniversalAndCovey(context.Background(), Peer{ID: "peer-src", Name: "Source"}, offer)

	// Universal speech model must have synced into dstRoot/speech/parakeet-tdt-0.6b-v3.
	b, err := os.ReadFile(filepath.Join(dstRoot, "speech", "parakeet-tdt-0.6b-v3", "model.tflite"))
	if err != nil || string(b) != "universal-model-bytes" {
		t.Fatalf("expected synced model, got %q err=%v", string(b), err)
	}
	// Mismatched-arch Covey artifact must have been ignored.
	if gotArtifact != nil {
		t.Fatalf("mismatched arch artifact should not have been accepted: %+v", gotArtifact)
	}
}

type countingPeerSource struct {
	peers  []Peer
	client *http.Client
	calls  int
}

func (c *countingPeerSource) Peers() []Peer {
	c.calls++
	return c.peers
}
func (c *countingPeerSource) Client(string) *http.Client { return c.client }

func TestDesktopRunDoesNotPollPeersInBackground(t *testing.T) {
	src := New(filepath.Join(t.TempDir(), "src"), func() []string { return nil }, "/bin/sh")
	srv := httptest.NewServer(src.Mount(http.NotFoundHandler()))
	defer srv.Close()

	mgr := New(filepath.Join(t.TempDir(), "dst"), func() []string { return nil }, "/bin/sh")
	mgr.Android = false
	peers := &countingPeerSource{
		peers:  []Peer{{ID: "poco", Name: "POCO"}},
		client: &http.Client{Transport: rewriteTransport{base: srv.Client().Transport, target: srv.URL}},
	}
	mgr.Peers = peers

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		mgr.Run(ctx)
	}()
	mgr.TriggerLANSync()
	cancel()
	<-done

	if peers.calls != 0 {
		t.Fatalf("desktop background Run polled peers %d times, want 0", peers.calls)
	}
}
