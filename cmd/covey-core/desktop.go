//go:build !slim || desktop

package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/netgw"
	"covey/internal/remotedesk"
	"covey/internal/storage"
	"covey/internal/transport"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"time"
)

// desktopDialArgs carries the global connection flags.
type desktopDialArgs struct {
	state, iface, cidr, controlSocket, tailnetMode, wgBackend string
	wgTunnelOnly                                              bool
	transport, endpoint                                       string
}

// desktopCommand implements:
//
//	desktop backends                 local capture backends and availability
//	desktop connect PEER [--backend ID]
//	                                 stdio proxy for the app's viewer: after the
//	                                 upgrade, covey-rd/1 frames pass through unchanged
//	desktop attach PEER [--width W] [--height H] [--fps F] [--kbps K] [--mode mouse|touch|view]
//	                                 app viewer: this process runs the protocol; stdout
//	                                 carries covey-rd/1 frames (Hello, Config, Video,
//	                                 Status, Bye) for the native decoder and stdin
//	                                 takes JSON lines (input, keyframe, decode_ms, bye)
//	desktop view PEER [--backend ID] [--width W] [--height H] [--fps F] [--kbps K]
//	                                 test viewer that decodes with GStreamer
func desktopCommand(s *storage.Store, id *auth.Identity, d desktopDialArgs, a []string) error {
	if len(a) < 2 {
		return errors.New("usage: desktop backends | desktop connect PEER | desktop view PEER")
	}
	if a[1] == "backends" {
		return output(remotedesk.Backends())
	}
	if len(a) < 3 || (a[1] != "connect" && a[1] != "view" && a[1] != "attach") {
		return errors.New("usage: desktop connect|attach|view PEER [--backend ID]")
	}
	opts := map[string]string{}
	for i := 3; i+1 < len(a); i += 2 {
		opts[a[i]] = a[i+1]
	}
	peer, ok := matchAgentSSHPeer(s, a[2])
	if !ok {
		if p, err := s.Peer(a[2]); err == nil && p.Status == "paired" {
			peer, ok = p, true
		}
	}
	if !ok {
		return errors.New("paired device not found")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	backend := opts["--backend"]
	dial := func(ctx context.Context, id *auth.Identity, st *storage.Store, p transport.Provider, c transport.Candidate) (net.Conn, error) {
		return client.DialDesktop(ctx, id, st, p, c, backend)
	}
	conn, _, err := dialAgentStream(netgw.WithFeature(ctx, "desktop"), dial, s, id, peer.ID, d.state, d.iface, d.cidr, d.controlSocket,
		d.tailnetMode, d.wgBackend, d.wgTunnelOnly, d.transport, d.endpoint)
	if err != nil {
		return err
	}
	defer conn.Close()
	if a[1] == "attach" {
		return desktopAttach(conn, opts, os.Stdin, os.Stdout)
	}
	if a[1] == "connect" {
		done := make(chan struct{}, 2)
		go func() { _, _ = io.Copy(conn, os.Stdin); done <- struct{}{} }()
		go func() { _, _ = io.Copy(os.Stdout, conn); done <- struct{}{} }()
		<-done
		return nil
	}
	return desktopView(conn, opts)
}

func atoiOr(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}

// desktopView decodes the stream with GStreamer in its own window and
// reports delivery feedback, which drives the host's bitrate.
func desktopView(conn net.Conn, opts map[string]string) error {
	c := remotedesk.NewConn(conn)
	if err := c.WriteJSON(remotedesk.MsgHello, remotedesk.Hello{Version: remotedesk.Version, Role: "viewer", Codecs: []string{"h264"}}); err != nil {
		return err
	}
	cfg := remotedesk.Config{
		Width: atoiOr(opts["--width"], 0), Height: atoiOr(opts["--height"], 0),
		FPS: atoiOr(opts["--fps"], 60), MaxKbps: atoiOr(opts["--kbps"], 20000), InputMode: "view",
	}
	if err := c.WriteJSON(remotedesk.MsgConfig, cfg); err != nil {
		return err
	}
	var hello remotedesk.Hello
	if err := c.ReadJSON(remotedesk.MsgHello, &hello); err != nil {
		return err
	}
	if err := c.ReadJSON(remotedesk.MsgConfig, &cfg); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "remote desktop: %s %dx%d via %s (%s), %d kbps\n", hello.Backend, hello.ScreenWidth, hello.ScreenHeight, cfg.Encoder, hello.OS, cfg.Kbps)

	sink := opts["--sink"]
	if sink == "" {
		sink = "autovideosink sync=false"
	}
	gst := exec.Command("gst-launch-1.0", "-q", "fdsrc", "fd=0", "!", "h264parse", "!", "decodebin", "!", "videoconvert", "!")
	gst.Args = append(gst.Args, splitArgs(sink)...)
	in, err := gst.StdinPipe()
	if err != nil {
		return err
	}
	gst.Stderr = os.Stderr
	if err := gst.Start(); err != nil {
		return fmt.Errorf("start GStreamer viewer: %w", err)
	}
	defer func() { _ = in.Close(); _ = gst.Wait() }()

	var received, frames atomic.Int64
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				_ = c.WriteJSON(remotedesk.MsgFeedback, remotedesk.Feedback{ReceivedBytes: received.Load(), Frames: frames.Load()})
			}
		}
	}()
	limit := atoiOr(opts["--frames"], 0)
	for {
		kind, p, err := c.Read()
		if err != nil {
			return err
		}
		switch kind {
		case remotedesk.MsgVideo:
			f, err := remotedesk.DecodeVideo(p)
			if err != nil {
				return err
			}
			received.Add(int64(len(f.Data)))
			n := frames.Add(1)
			if _, err := in.Write(f.Data); err != nil {
				return err
			}
			if limit > 0 && n >= int64(limit) {
				_ = c.WriteJSON(remotedesk.MsgBye, remotedesk.Bye{Reason: "viewer closed"})
				return output(map[string]any{"frames": n, "bytes": received.Load(), "encoder": cfg.Encoder, "backend": hello.Backend})
			}
		case remotedesk.MsgBye:
			var bye remotedesk.Bye
			_ = json.Unmarshal(p, &bye)
			return errors.New(bye.Reason)
		}
	}
}

// splitArgs splits a GStreamer element description on spaces.
func splitArgs(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == ' ' {
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			continue
		}
		cur += string(r)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}
