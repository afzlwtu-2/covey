//go:build linux && !android

package main

import (
	"context"
	"devicebridge/internal/auth"
	"devicebridge/internal/client"
	"devicebridge/internal/filesproviders"
	"devicebridge/internal/remotedesk"
	"devicebridge/internal/server"
	"devicebridge/internal/storage"
	"devicebridge/internal/transport"
	"devicebridge/internal/transport/direct"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"
)

// TestRemoteDesktopEndToEnd pairs two identities, serves the agent over
// mTLS on loopback and streams the GStreamer test pattern through
// /v1/desktop, checking the access level gate and the db-rd/1 session.
func TestRemoteDesktopEndToEnd(t *testing.T) {
	if _, err := remotedesk.Pick("test-pattern-v1"); err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dir := filepath.Join(t.TempDir(), "server")
	ss, err := storage.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	sid, err := auth.Load(ss, "server")
	if err != nil {
		t.Fatal(err)
	}
	cd := filepath.Join(t.TempDir(), "client")
	cs, err := storage.Open(cd)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	cid, err := auth.Load(cs, "client")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		s  *storage.Store
		id string
	}{{ss, cid.ID}, {cs, sid.ID}} {
		if _, err = r.s.DB.Exec("INSERT INTO peers(id,name,status,expires) VALUES(?,?,?,0)", r.id, "fixture", "paired"); err != nil {
			t.Fatal(err)
		}
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srv := server.New(ss, sid, &filesproviders.Registry{})
	srv.StateDir = dir
	go srv.Serve(ctx, ln)
	cand := transport.Candidate{DeviceID: sid.ID, Endpoint: ln.Addr().String(), Transport: "lan", Direct: true}
	prov, err := direct.NewCIDR("lo", "127.0.0.1/8")
	if err != nil {
		t.Fatal(err)
	}

	// No grant: the host refuses before starting any capture.
	_, err = client.DialDesktop(ctx, cid, cs, prov, cand, "test-pattern-v1")
	var rej *client.AgentSSHError
	if !errors.As(err, &rej) || rej.Code != "desktop_access_required" {
		t.Fatalf("expected desktop_access_required, got %v", err)
	}
	if err := ss.SetDesktopAccess(ctx, cid.ID, storage.DesktopView); err != nil {
		t.Fatal(err)
	}
	conn, err := client.DialDesktop(ctx, cid, cs, prov, cand, "test-pattern-v1")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := remotedesk.NewConn(conn)
	_ = c.WriteJSON(remotedesk.MsgHello, remotedesk.Hello{Version: remotedesk.Version, Role: "viewer", Codecs: []string{"h264"}})
	_ = c.WriteJSON(remotedesk.MsgConfig, remotedesk.Config{Width: 640, Height: 360, FPS: 30, MaxKbps: 3000, InputMode: "mouse"})
	var hello remotedesk.Hello
	var cfg remotedesk.Config
	if err := c.ReadJSON(remotedesk.MsgHello, &hello); err != nil {
		t.Fatal(err)
	}
	if err := c.ReadJSON(remotedesk.MsgConfig, &cfg); err != nil {
		t.Fatal(err)
	}
	if hello.Control || cfg.InputMode != "view" || hello.Backend != "test-pattern-v1" {
		t.Fatalf("view grant gave control: hello=%+v cfg=%+v", hello, cfg)
	}
	var frames, bytes int
	for frames < 30 {
		kind, p, err := c.Read()
		if err != nil {
			t.Fatal(err)
		}
		if kind != remotedesk.MsgVideo {
			continue
		}
		f, _ := remotedesk.DecodeVideo(p)
		if frames == 0 && !f.Key {
			t.Fatal("stream did not start with a keyframe")
		}
		frames++
		bytes += len(f.Data)
		if frames%10 == 0 {
			_ = c.WriteJSON(remotedesk.MsgFeedback, remotedesk.Feedback{ReceivedBytes: int64(bytes), Frames: int64(frames)})
		}
	}
	t.Logf("%d frames, %d bytes via %s", frames, bytes, cfg.Encoder)

	// Revoking the grant ends the live session within about a second.
	if err := ss.SetDesktopAccess(ctx, cid.ID, storage.DesktopNone); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		if _, _, err := c.Read(); err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("session survived revocation")
		}
	}
}
