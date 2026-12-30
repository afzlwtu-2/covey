// Checks who may read and change a Server Agent's services, and that an ordinary device refuses.
package server

import (
	"context"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
	"covey/protocol"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestServerServicesNeedTerminalAccess(t *testing.T) {
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		t.Skip("no device may open a shell on an agent running as root")
	}
	device := func(name string) (*storage.Store, *auth.Identity) {
		store, err := storage.Open(filepath.Join(t.TempDir(), name))
		must(t, err)
		t.Cleanup(func() { _ = store.Close() })
		id, err := auth.Load(store, name)
		must(t, err)
		return store, id
	}
	host, hostID := device("server")
	guest, guestID := device("laptop")
	must(t, guest.TrustOutbound(hostID.ID, "server", "paired"))
	if _, err := host.StartBareServer(); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv := New(host, hostID, &filesproviders.Registry{})
	isServer := false
	srv.ServerAgent = func() bool { return isServer }
	go func() { _ = srv.Serve(ctx, listener) }()
	provider, err := direct.NewCIDR("lo", "127.0.0.1/8")
	must(t, err)
	cl := client.New(guestID, guest, provider, transport.Candidate{DeviceID: hostID.ID, Endpoint: listener.Addr().String()})
	defer cl.Close()
	wants := []string{"files"}
	refused := func(code string, req protocol.ServerAddonsRequest) {
		t.Helper()
		err := cl.PostJSON(ctx, protocol.ServerAddonsPath, req, nil)
		if err == nil || !strings.Contains(err.Error(), code) {
			t.Fatalf("want %s, got %v", code, err)
		}
		if inv, err := host.Modules(); err != nil || len(inv.Enabled) != 0 {
			t.Fatal("a refused request changed services", inv, err)
		}
	}
	add := protocol.ServerAddonsRequest{Wants: &wants}
	refused("unpaired_device", add)
	must(t, host.TrustOutbound(guestID.ID, "laptop", "paired"))
	refused("not_a_server_agent", add)
	isServer = true
	refused("server_addons_denied", add) // no access set
	_, err = host.SetPeerAccess(ctx, guestID.ID, []string{"files:read", "sync"})
	must(t, err)
	refused("server_addons_denied", add)
	_, err = host.SetPeerAccess(ctx, guestID.ID, []string{"ssh"})
	must(t, err)
	refused("unknown_server_addon", protocol.ServerAddonsRequest{On: []string{"vaults"}})
	var out protocol.ServerAddons
	must(t, cl.PostJSON(ctx, protocol.ServerAddonsPath, add, &out))
	if a := out.Addons[slices.IndexFunc(out.Addons, func(a protocol.ServerAddon) bool { return a.ID == "files.host" })]; a.ID != "files.host" || !a.On || len(a.UsedBy) != 1 || a.UsedBy[0] != "laptop" {
		t.Fatalf("%+v", out)
	}
	var read protocol.ServerAddons
	must(t, cl.JSON(ctx, protocol.ServerAddonsPath, nil, &read))
	on := map[string]bool{}
	for _, a := range read.Addons {
		on[a.ID] = a.On
	}
	if !on["files.receive"] || on["sync"] {
		t.Fatalf("%+v", read)
	}
}
