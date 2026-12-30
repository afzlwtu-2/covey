// Checks that a Covey without an add-on inside hands exactly that add-on's routes to its program, with the device's identity from TLS and never from a header.
package server

import (
	"context"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/ring"
	"covey/internal/storage"
	"covey/protocol"
	"encoding/base64"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"covey/internal/transport"
	"covey/internal/transport/direct"
)

// TestForwardedRoutesAreComplete compares programRoutes with what each add-on registers.
func TestForwardedRoutesAreComplete(t *testing.T) {
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	registered := map[string]int{}
	tag := regexp.MustCompile(`^//go:build !slim \|\| ([a-z]+)\n`)
	for _, name := range sources {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if m := tag.FindSubmatch(data); m != nil {
			registered[string(m[1])] += strings.Count(string(data), "mux.Handle")
		}
	}
	for id, part := range programParts {
		s := &Server{TermuxFiles: true, StateDir: t.TempDir(), ActionState: "x", SharedFiles: &os.Root{}, Sync: noSync{},
			Files: &filesproviders.Registry{}}
		mux := http.NewServeMux()
		if part.modules != nil {
			for _, m := range part.modules(s) {
				m.RegisterBackend(mux)
			}
		}
		if part.routes != nil {
			part.routes(s, mux)
		}
		for _, route := range programRoutes[id] {
			method, path, ok := strings.Cut(route, " ")
			if !ok {
				method, path = "GET", route
			}
			r, _ := http.NewRequest(method, "http://x"+path, nil)
			if _, pattern := mux.Handler(r); pattern != route {
				t.Errorf("%s does not serve %q (%q)", id, route, pattern)
			}
		}
		if registered[id] != len(programRoutes[id]) {
			t.Errorf("%s registers %d routes, %d are forwarded", id, registered[id], len(programRoutes[id]))
		}
	}
	if len(programParts) != len(programRoutes) {
		t.Errorf("%d add-ons with routes, %d forwarded", len(programParts), len(programRoutes))
	}
}

type noSync struct{}

func (noSync) Handle(context.Context, string, protocol.SyncControl) (any, error) { return nil, nil }
func (noSync) StopOwnedJobs(string) (int, error)                                 { return 0, nil }

// onePrograms runs one add-on's handler the way its program does.
type onePrograms struct {
	id        string
	transport http.RoundTripper
	installed bool
}

func (p *onePrograms) Installed(id string) bool                  { return p.installed && id == p.id }
func (p *onePrograms) Transport(string) http.RoundTripper        { return p.transport }
func (p *onePrograms) Features(context.Context, string) []string { return []string{"asked"} }

func openDevice(t *testing.T, name string) (*storage.Store, *auth.Identity) {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	id, err := auth.Load(store, name)
	if err != nil {
		t.Fatal(err)
	}
	return store, id
}

func TestForwardToProgram(t *testing.T) {
	laptop, laptopID := openDevice(t, "laptop")
	phone, phoneID := openDevice(t, "phone")
	if err := phone.TrustOutbound(laptopID.ID, "laptop", "paired"); err != nil {
		t.Fatal(err)
	}
	if err := laptop.TrustOutbound(phoneID.ID, "phone", "paired"); err != nil {
		t.Fatal(err)
	}
	var rang []ring.Event
	program := New(laptop, laptopID, &filesproviders.Registry{})
	program.Ring = func(_ context.Context, e ring.Event) error { rang = append(rang, e); return nil }
	inner := program.ProgramHandler()
	part := programParts["actions"]
	delete(programParts, "actions")
	defer func() { programParts["actions"] = part }()

	sock := filepath.Join(t.TempDir(), "s")
	private, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	inProgram := &http.Server{Handler: inner}
	go func() { _ = inProgram.Serve(private) }()
	defer inProgram.Close()
	programs := &onePrograms{id: "actions", installed: true, transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return net.Dial("unix", sock)
	}}}
	front := New(laptop, laptopID, &filesproviders.Registry{})
	front.Programs = programs
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() { _ = front.Serve(ctx, listener) }()
	lan, err := direct.NewCIDR("lo", "127.0.0.1/8")
	if err != nil {
		t.Fatal(err)
	}
	cl := client.New(phoneID, phone, lan, transport.Candidate{DeviceID: laptopID.ID, Endpoint: listener.Addr().String()})
	defer cl.Close()

	var device protocol.Device
	if err := cl.JSON(ctx, "/v1/device", nil, &device); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(device.Features, ring.Feature) {
		t.Fatal("the program's features are not offered:", device.Features)
	}
	if err := cl.PostJSON(ctx, ring.Path, ring.Request{Mode: ring.ModeNotify, Message: "hi"}, nil); err != nil {
		t.Fatal(err)
	}
	if len(rang) != 1 || rang[0].FromID != phoneID.ID || rang[0].Message != "hi" {
		t.Fatal("the program did not see who asked:", rang)
	}

	// Without the program the route answers like a service that is off, and is not offered.
	programs.installed = false
	if err := cl.PostJSON(ctx, ring.Path, ring.Request{Mode: ring.ModeNotify}, nil); err == nil || !strings.Contains(err.Error(), "service_unavailable") {
		t.Fatal(err)
	}
	if err := cl.JSON(ctx, "/v1/device", nil, &device); err != nil || slices.Contains(device.Features, ring.Feature) {
		t.Fatal(device.Features, err)
	}
	// An add-on that is off never reaches its program.
	programs.installed = true
	if _, err := laptop.ChangeModules([]string{"actions"}, false, false, 0); err != nil {
		t.Fatal(err)
	}
	if err := cl.PostJSON(ctx, ring.Path, ring.Request{Mode: ring.ModeNotify}, nil); err == nil || len(rang) != 1 {
		t.Fatal(rang, err)
	}
}

// TestProgramRefusesUnknownCallers: only a certificate the front Covey passed on is accepted.
func TestProgramRefusesUnknownCallers(t *testing.T) {
	laptop, id := openDevice(t, "laptop")
	_, stranger := openDevice(t, "stranger")
	h := New(laptop, id, &filesproviders.Registry{}).ProgramHandler()
	for name, cert := range map[string]string{"none": "", "garbage": "x", "stranger": base64.StdEncoding.EncodeToString(stranger.Certificate.Certificate[0])} {
		r, _ := http.NewRequest("POST", "http://covey"+ring.Path, strings.NewReader("{}"))
		r.Header.Set("X-Covey-Version", "1")
		if cert != "" {
			r.Header.Set(peerCertHeader, cert)
		}
		w := &statusWriter{header: http.Header{}}
		h.ServeHTTP(w, r)
		if w.status != http.StatusUnauthorized && w.status != http.StatusForbidden {
			t.Errorf("%s: %d", name, w.status)
		}
	}
}

type statusWriter struct {
	header http.Header
	status int
}

func (w *statusWriter) Header() http.Header         { return w.header }
func (w *statusWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *statusWriter) WriteHeader(code int)        { w.status = code }
