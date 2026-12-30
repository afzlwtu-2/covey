// Checks per-device service policy: every route is owned by an add-on or by Core, turning one off ends open requests, and signed packages reach paired devices only.
package server

import (
	"context"
	"covey/internal/addonpack"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/features"
	"covey/internal/filesproviders"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
	"covey/protocol"
	"crypto/ed25519"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// Routes a device with no add-ons still needs: pairing, links, trust, updates and recovery.
var coreRoutes = []string{"/v1/pair", "/v1/pair/tailnet", "/v1/device", "/v1/speedtest",
	"/v1/connections/prepare", "/v1/connections/restore", "/v1/connections/commit",
	"protocol.UpdatePackagePath", "protocol.UpdateOfferPath", "protocol.IntroducePath", "protocol.RelayOfferPath",
	"protocol.AddonPackagesPath", "protocol.ServerAddonsPath"}

func TestEveryRouteHasAnOwner(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	owned, err := os.ReadFile("modules.go")
	if err != nil {
		t.Fatal(err)
	}
	pattern := regexp.MustCompile(`mux\.Handle(?:Func)?\((?:"(?:[A-Z]+ )?(/[^"]*)"|"[A-Z]+ "\+([\w.]+)|(\w+))`)
	count := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range pattern.FindAllStringSubmatch(string(raw), -1) {
			route := m[1] + m[2] + m[3]
			count++
			if slices.Contains(coreRoutes, route) || strings.HasPrefix(route, "/v1/files/") || strings.Contains(string(owned), route) {
				continue
			}
			switch route { // constants under the prefixes routeModule matches
			case "protocol.TerminalFilesPath":
				route = protocol.TerminalFilesPath
			case "managedUploadEndpoint":
				route = managedUploadEndpoint
			case "managedRemoveEndpoint":
				route = managedRemoveEndpoint
			}
			if routeModule("GET "+route) == "" {
				t.Errorf("%s: route %s belongs to no add-on and is not a Core route", name, route)
			}
		}
	}
	if count < 40 {
		t.Fatalf("only %d routes found", count)
	}
	for _, p := range []string{"/v1/share/text", "/v1/monitor", "/v1/ssh", "/v1/files/list", "/v1/chat", "/v1/chat/", "/v1/operate", "/v1/sync/control"} {
		if _, ok := features.Find(routeModule("POST " + p)); !ok {
			t.Errorf("%s names no add-on", p)
		}
	}
	// A phone that only shows another device's chats still gets its alerts and browser requests.
	if routeModule("GET /v1/operate") != "agents" || routeModule("GET /v1/chat") != "agents.host" {
		t.Error("client and host sides of Agents are mixed up")
	}
}

func TestTurningAServiceOffEndsOpenRequests(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "d"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := &Server{Store: store}
	r, stop := s.watchModule(httptest.NewRequest("GET", "/v1/files/stream", nil), "files.host")
	defer stop()
	if _, err = store.ChangeModules([]string{"voice"}, false, false, 0); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if r.Context().Err() != nil {
		t.Fatal("an unrelated change ended the request")
	}
	if _, err = store.ChangeModules([]string{"files.host"}, false, false, 0); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.Context().Done():
	case <-time.After(3 * time.Second):
		t.Fatal("request kept running")
	}
}

func TestPairedDeviceHandsOnSignedPackages(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	old := addonpack.Publisher
	addonpack.Publisher = hex.EncodeToString(pub)
	defer func() { addonpack.Publisher = old }()
	root := t.TempDir()
	device := func(name string) (*storage.Store, *auth.Identity) {
		store, err := storage.Open(filepath.Join(root, name))
		must(t, err)
		t.Cleanup(func() { _ = store.Close() })
		id, err := auth.Load(store, name)
		must(t, err)
		return store, id
	}
	host, hostID := device("host")
	guest, guestID := device("guest")
	must(t, guest.TrustOutbound(hostID.ID, "host", "paired"))
	state := filepath.Join(root, "host")
	raw, err := os.ReadFile("/bin/true")
	must(t, err)
	data, err := addonpack.Sign("linux-x86_64-core", "1", "", raw, priv)
	if err != nil {
		t.Skip("Linux x64 executable fixture")
	}
	file := filepath.Join(root, "in"+addonpack.Extension)
	must(t, os.WriteFile(file, data, 0600))
	if _, err = (addonpack.Store{State: state, Publisher: addonpack.Publisher}).Change("install", file); err != nil {
		t.Fatal(err)
	}
	must(t, host.BootstrapModules())
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv := New(host, hostID, &filesproviders.Registry{})
	srv.StateDir = state
	go func() { _ = srv.Serve(ctx, listener) }()
	provider, err := direct.NewCIDR("lo", "127.0.0.1/8")
	must(t, err)
	cl := client.New(guestID, guest, provider, transport.Candidate{DeviceID: hostID.ID, Endpoint: listener.Addr().String()})
	defer cl.Close()
	var offered protocol.AddonPackages
	if err = cl.JSON(ctx, protocol.AddonPackagesPath, nil, &offered); err == nil {
		t.Fatal("an unpaired device listed packages")
	}
	if res, err := cl.OpenAddonPackage(ctx, "linux-x86_64-core"); err == nil {
		res.Body.Close()
		t.Fatal("an unpaired device downloaded a package")
	}
	must(t, host.TrustOutbound(guestID.ID, "guest", "paired"))
	must(t, cl.JSON(ctx, protocol.AddonPackagesPath, nil, &offered))
	if len(offered.Packages) != 1 || offered.Packages[0].Bytes != int64(len(raw)) {
		t.Fatalf("%+v", offered)
	}
	res, err := cl.OpenAddonPackage(ctx, offered.Packages[0].ID)
	must(t, err)
	got, err := io.ReadAll(res.Body)
	res.Body.Close()
	must(t, err)
	if _, _, err = addonpack.Verify(got, addonpack.Publisher); err != nil || res.StatusCode != http.StatusOK {
		t.Fatal(err)
	}
	for _, id := range []string{"nothing", "..%2fstate.db", "../state.db"} {
		if res, err := cl.OpenAddonPackage(ctx, id); err == nil {
			res.Body.Close()
			t.Fatal("served", id)
		}
	}
}
