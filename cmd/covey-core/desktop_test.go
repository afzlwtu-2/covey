//go:build linux && !android

package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/remotedesk"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"
)

// TestRemoteDesktopEndToEnd pairs two identities, serves the agent over
// mTLS on loopback and streams the GStreamer test pattern through
// /v1/desktop, checking the access level gate and the covey-rd/1 session.
type desktopFixture struct {
	ctx  context.Context
	ss   *storage.Store
	cs   *storage.Store
	cid  *auth.Identity
	prov transport.Provider
	cand transport.Candidate
}

func newDesktopFixture(t *testing.T) desktopFixture {
	t.Helper()
	if _, err := remotedesk.Pick("test-pattern-v1"); err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	dir := filepath.Join(t.TempDir(), "server")
	ss, err := storage.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	sid, err := auth.Load(ss, "server")
	if err != nil {
		t.Fatal(err)
	}
	cd := filepath.Join(t.TempDir(), "client")
	cs, err := storage.Open(cd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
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
	t.Cleanup(func() { ln.Close() })
	srv := server.New(ss, sid, &filesproviders.Registry{})
	srv.StateDir = dir
	go srv.Serve(ctx, ln)
	cand := transport.Candidate{DeviceID: sid.ID, Endpoint: ln.Addr().String(), Transport: "lan", Direct: true}
	prov, err := direct.NewCIDR("lo", "127.0.0.1/8")
	if err != nil {
		t.Fatal(err)
	}

	return desktopFixture{ctx: ctx, ss: ss, cs: cs, cid: cid, prov: prov, cand: cand}
}

func TestRemoteDesktopEndToEnd(t *testing.T) {
	fx := newDesktopFixture(t)
	ctx, ss, cs, cid, prov, cand := fx.ctx, fx.ss, fx.cs, fx.cid, fx.prov, fx.cand
	// No grant: the host refuses before starting any capture.
	_, err := client.DialDesktop(ctx, cid, cs, prov, cand, "test-pattern-v1")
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

// TestRemoteDesktopAttach runs the app-facing attach mode: frames and
// status on stdout, JSON input lines on stdin.
func TestRemoteDesktopAttach(t *testing.T) {
	fx := newDesktopFixture(t)
	if err := fx.ss.SetDesktopAccess(fx.ctx, fx.cid.ID, storage.DesktopControl); err != nil {
		t.Fatal(err)
	}
	conn, err := client.DialDesktop(fx.ctx, fx.cid, fx.cs, fx.prov, fx.cand, "test-pattern-v1")
	if err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- desktopAttach(conn, map[string]string{"--width": "640", "--height": "360", "--fps": "30", "--mode": "touch"}, inR, outW)
		outW.Close()
	}()
	out := remotedesk.NewSplitConn(outR, nil)
	var hello remotedesk.Hello
	var cfg remotedesk.Config
	if err := out.ReadJSON(remotedesk.MsgHello, &hello); err != nil {
		t.Fatal(err)
	}
	if err := out.ReadJSON(remotedesk.MsgConfig, &cfg); err != nil {
		t.Fatal(err)
	}
	if !hello.Control || cfg.InputMode != "touch" || cfg.Width != 640 {
		t.Fatalf("hello=%+v cfg=%+v", hello, cfg)
	}
	_, _ = io.WriteString(inW, `{"t":"input","kind":"touch","id":1,"action":0,"x":100,"y":200}`+"\n"+`{"t":"decode_ms","decode_ms":12}`+"\n")
	var video, status int
	deadline := time.Now().Add(10 * time.Second)
	for status == 0 || video < 10 {
		if time.Now().After(deadline) {
			t.Fatalf("video=%d status=%d", video, status)
		}
		kind, p, err := out.Read()
		if err != nil {
			t.Fatal(err)
		}
		switch kind {
		case remotedesk.MsgVideo:
			video++
		case msgStatus:
			var st attachStatus
			if json.Unmarshal(p, &st) != nil || st.Frames == 0 {
				t.Fatalf("bad status %s", p)
			}
			status++
		}
	}
	// A paused viewer gets no video (statuses keep coming), and the resume brings it back.
	_, _ = io.WriteString(inW, `{"t":"pause"}`+"\n")
	video, status = 0, 0
	for status < 3 {
		kind, _, err := out.Read()
		if err != nil {
			t.Fatal(err)
		}
		switch kind {
		case remotedesk.MsgVideo:
			video++
		case msgStatus:
			status++
		}
	}
	if video > 2 { // one or two may already be on their way to stdout
		t.Fatalf("paused viewer got %d frames", video)
	}
	_, _ = io.WriteString(inW, `{"t":"resume"}`+"\n")
	deadline = time.Now().Add(10 * time.Second)
	for video = 0; video < 3; {
		if time.Now().After(deadline) {
			t.Fatal("no video after resume")
		}
		kind, _, err := out.Read()
		if err != nil {
			t.Fatal(err)
		}
		if kind == remotedesk.MsgVideo {
			video++
		}
	}
	_, _ = io.WriteString(inW, `{"t":"bye"}`+"\n")
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("attach did not end after bye")
	}
}

// TestRemoteDesktopAttachRender decodes in the CLI (Linux viewer path):
// stdout carries frame notifications instead of video.
func TestRemoteDesktopAttachRender(t *testing.T) {
	fx := newDesktopFixture(t)
	if err := fx.ss.SetDesktopAccess(fx.ctx, fx.cid.ID, storage.DesktopView); err != nil {
		t.Fatal(err)
	}
	conn, err := client.DialDesktop(fx.ctx, fx.cid, fx.cs, fx.prov, fx.cand, "test-pattern-v1")
	if err != nil {
		t.Fatal(err)
	}
	shm := filepath.Join(t.TempDir(), "view.shm")
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() {
		_ = desktopAttach(conn, map[string]string{"--width": "640", "--height": "360", "--fps": "30", "--render": "shm:" + shm}, inR, outW)
		outW.Close()
	}()
	out := remotedesk.NewSplitConn(outR, nil)
	frames := 0
	deadline := time.Now().Add(10 * time.Second)
	for frames < 5 {
		if time.Now().After(deadline) {
			t.Fatal("no frame notifications")
		}
		kind, p, err := out.Read()
		if err != nil {
			t.Fatal(err)
		}
		if kind == remotedesk.MsgVideo {
			t.Fatal("raw video reached stdout in render mode")
		}
		if kind == msgFrame {
			var f map[string]int
			if json.Unmarshal(p, &f) != nil || f["width"] != 640 || f["height"] != 360 {
				t.Fatalf("frame %s", p)
			}
			frames++
		}
	}
	_, _ = io.WriteString(inW, `{"t":"bye"}`+"\n")
}
