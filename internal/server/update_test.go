package server

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"devicebridge/internal/auth"
	"devicebridge/internal/client"
	"devicebridge/internal/filesproviders"
	"devicebridge/internal/storage"
	"devicebridge/internal/transport"
	"devicebridge/internal/transport/direct"
	"devicebridge/protocol"
	"github.com/cespare/xxhash/v2"
)

func TestUpdatePackageAndOffer(t *testing.T) {
	t.Setenv("DEVICEBRIDGE_APP_VERSION", "1.0.12")
	t.Setenv("DEVICEBRIDGE_APP_CODE", "1000012")
	dir := t.TempDir()
	srvStore, err := storage.Open(filepath.Join(dir, "srv"))
	must(t, err)
	defer srvStore.Close()
	srvID, err := auth.Load(srvStore, "phone-a")
	must(t, err)
	cliStore, err := storage.Open(filepath.Join(dir, "cli"))
	must(t, err)
	defer cliStore.Close()
	cliID, err := auth.Load(cliStore, "phone-b")
	must(t, err)
	must(t, srvStore.TrustOutbound(cliID.ID, "phone-b", "paired"))
	must(t, cliStore.TrustOutbound(srvID.ID, "phone-a", "paired"))

	apk := filepath.Join(dir, "base.apk")
	payload := strings.Repeat("apk!", 50_000)
	must(t, os.WriteFile(apk, []byte(payload), 0o644))
	state := filepath.Join(dir, "state")
	must(t, os.MkdirAll(state, 0o700))
	srv := New(srvStore, srvID, &filesproviders.Registry{})
	srv.StateDir = state
	srv.DisableAgentSSH = true

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx, ln) }()
	prov, err := direct.NewCIDR("lo", "127.0.0.1/8")
	must(t, err)
	cl := client.New(cliID, cliStore, prov, transport.Candidate{DeviceID: srvID.ID, Endpoint: ln.Addr().String(), Interface: "lo", Transport: prov.ID()})
	defer cl.Close()

	var dev protocol.Device
	must(t, cl.JSON(ctx, "/v1/device", nil, &dev))
	if dev.Software == nil || dev.Software.App != "1.0.12" || dev.Software.AppCode != 1000012 || dev.Software.Package {
		t.Fatalf("software: %+v", dev.Software)
	}
	if _, err := cl.OpenUpdatePackage(ctx); err == nil {
		t.Fatal("a device without a package must refuse")
	}

	srv.UpdatePackage = apk
	must(t, cl.JSON(ctx, "/v1/device", nil, &dev))
	if !dev.Software.Package {
		t.Fatal("package not advertised")
	}
	res, err := cl.OpenUpdatePackage(ctx)
	must(t, err)
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	must(t, err)
	if string(body) != payload || res.Header.Get("X-DeviceBridge-XXH64") != fmt.Sprintf("%016x", xxhash.Sum64String(payload)) {
		t.Fatalf("package: %d bytes, digest %q", len(body), res.Header.Get("X-DeviceBridge-XXH64"))
	}

	var reply map[string]bool
	if err := cl.PostJSON(ctx, protocol.UpdateOfferPath, map[string]any{"app": "1.0.11", "app_code": 1000011}, &reply); err == nil {
		t.Fatal("an older offer must be refused")
	}
	must(t, cl.PostJSON(ctx, protocol.UpdateOfferPath, map[string]any{"app": "1.0.13", "app_code": 1000013}, &reply))
	must(t, cl.PostJSON(ctx, protocol.UpdateOfferPath, map[string]any{"app": "1.0.14", "app_code": 1000014}, &reply))
	offers := ReadUpdateOffers(state)
	if len(offers) != 1 || offers[0].PeerID != cliID.ID || offers[0].App != "1.0.14" || offers[0].Name != "phone-b" {
		t.Fatalf("offers: %+v", offers)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
