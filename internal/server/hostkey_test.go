// Tests that a device reports its one SSH host key to paired devices.
package server

import (
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/sshserver"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
	"covey/protocol"

	"golang.org/x/crypto/ssh"
)

// The key in /v1/device is the one Covey's SSH servers present, so a paired device can pin it
// before its first ssh instead of trusting whatever answers.
func TestDeviceReportsSSHHostKey(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "srv")
	srvStore, err := storage.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer srvStore.Close()
	srvID, _ := auth.Load(srvStore, "phone")
	cliStore, err := storage.Open(filepath.Join(dir, "cli"))
	if err != nil {
		t.Fatal(err)
	}
	defer cliStore.Close()
	cliID, _ := auth.Load(cliStore, "laptop")
	_ = srvStore.TrustOutbound(cliID.ID, "laptop", "paired")
	_ = cliStore.TrustOutbound(srvID.ID, "phone", "paired")
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := New(srvStore, srvID, &filesproviders.Registry{})
	srv.StateDir = state
	go func() { _ = srv.Serve(ctx, ln) }()
	prov, _ := direct.NewCIDR("lo", "127.0.0.1/8")
	cl := client.New(cliID, cliStore, prov, transport.Candidate{DeviceID: srvID.ID, Endpoint: ln.Addr().String(), Transport: prov.ID()})
	defer cl.Close()
	var dev protocol.Device
	if err := cl.JSON(ctx, "/v1/device", nil, &dev); err != nil {
		t.Fatal(err)
	}
	signers, err := sshserver.LoadOrCreateHostKeys(state)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signers[0].PublicKey())))
	if dev.SSHHostKey != want {
		t.Fatalf("ssh_host_key %q, want %q", dev.SSHHostKey, want)
	}
}
