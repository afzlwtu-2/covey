// Tests the Developer Mode route: the terminal grant, the switch, a missing app and forwarding to the app's developer server.
package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/devmode"
	"covey/internal/filesproviders"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
)

func TestDeveloperModeRoute(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	open := func(name string) (*storage.Store, *auth.Identity) {
		t.Helper()
		store, err := storage.Open(filepath.Join(root, name+".db"))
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
	phone, phoneID := open("phone")
	laptop, laptopID := open("laptop")
	if err := phone.TrustOutbound(laptopID.ID, "laptop", "paired"); err != nil {
		t.Fatal(err)
	}
	if err := laptop.TrustOutbound(phoneID.ID, "phone", "paired"); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	srv := New(phone, phoneID, &filesproviders.Registry{})
	srv.StateDir = state
	go func() { _ = srv.Serve(ctx, listener) }()
	provider, err := direct.NewCIDR("lo", "127.0.0.1/8")
	if err != nil {
		t.Fatal(err)
	}
	toPhone := client.New(laptopID, laptop, provider, transport.Candidate{DeviceID: phoneID.ID, Endpoint: listener.Addr().String()})
	defer toPhone.Close()
	post := func(req map[string]any, code string) map[string]any {
		t.Helper()
		var res map[string]any
		err := toPhone.PostJSON(ctx, devmode.Path, req, &res)
		if code == "" && err != nil {
			t.Fatal(err)
		}
		if code != "" && (err == nil || !strings.Contains(err.Error(), code)) {
			t.Fatalf("wanted %s, got %v", code, err)
		}
		return res
	}

	post(map[string]any{"op": "tree"}, "ssh_approval_required")
	if _, err := phone.SetAgentSSHAccess(ctx, laptopID.ID, true); err != nil {
		t.Fatal(err)
	}
	if res := post(map[string]any{"op": "status"}, ""); res["enabled"] != false {
		t.Fatalf("status %v", res)
	}
	post(map[string]any{"op": "tree"}, "developer_mode_off")
	post(map[string]any{"op": "logs"}, "developer_mode_off")
	if _, err := devmode.Set(state, true); err != nil {
		t.Fatal(err)
	}
	post(map[string]any{"op": "tree"}, "app_not_running")

	// A stand-in for the app's server answers on dev.sock.
	app, err := net.Listen("unix", filepath.Join(state, devmode.SocketFile))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	go func() {
		for {
			c, err := app.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadBytes('\n')
			var req map[string]any
			_ = json.Unmarshal(line, &req)
			if req["op"] == "tap" {
				_, _ = c.Write([]byte(`{"error":"nothing on screen matches \"x\""}` + "\n"))
			} else {
				reply, _ := json.Marshal(map[string]any{"nodes": []any{map[string]any{"id": 1, "label": "Open"}}, "op": req["op"]})
				_, _ = c.Write(append(reply, '\n'))
			}
			c.Close()
		}
	}()
	if res := post(map[string]any{"op": "tree"}, ""); res["op"] != "tree" || len(res["nodes"].([]any)) != 1 {
		t.Fatalf("tree %v", res)
	}
	post(map[string]any{"op": "tap", "text": "x"}, "nothing on screen matches")
	post(map[string]any{}, "invalid_developer_request")

	// Taking the grant away closes the route again.
	if _, err := phone.SetAgentSSHAccess(ctx, laptopID.ID, false); err != nil {
		t.Fatal(err)
	}
	post(map[string]any{"op": "tree"}, "ssh_approval_required")
}
