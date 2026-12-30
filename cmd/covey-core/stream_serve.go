//go:build !slim || media

// stream-serve: a loopback HTTP server that streams one paired device's files to this device's players with Range requests and a bounded read-ahead cache.
package main

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"covey/internal/client"
	"covey/internal/mediastream"
	"covey/internal/netgw"
	"covey/internal/transport/relay"
	"covey/protocol"
)

// streamIdle ends a server nobody used for this long (no requests, nothing kept).
const streamIdle = 15 * time.Minute

// runStreamServe creates a Unified Network Gateway client for peerID so video/audio streaming
// automatically wakes a sleeping peer in the background if it dozed while playback ran from
// the read-ahead buffer, and upgrades back to direct LAN once the awakened peer answers there.
func (c *command) runStreamServe(ctx context.Context, state, peerID string, a []string) error {
	var upgradeRunning atomic.Bool
	var cl *client.Client
	preferred := ""
	if c.selectedTransport != "" && c.selectedTransport != "lan" {
		preferred = c.selectedTransport
	}
	dial := func(dctx context.Context) (net.Conn, error) {
		iface, cidr := currentLAN(state, c.ifaceName, c.cidrVal)
		conn, ep, err := dialAgentStream(
			netgw.WithFeature(dctx, "files"),
			rawPeerDial,
			c.state,
			c.identity,
			peerID,
			state,
			iface,
			cidr,
			c.controlSocket,
			c.tailnetMode,
			c.wgBackend,
			c.wgTunnelOnly,
			preferred,
			c.endpoint,
		)
		if err != nil {
			return nil, err
		}
		if ep == relay.EndpointHost && preferred == "" && cl != nil && upgradeRunning.CompareAndSwap(false, true) {
			go func() {
				defer upgradeRunning.Store(false)
				lanNow := func() (string, string) { return currentLAN(state, c.ifaceName, c.cidrVal) }
				if waitForDirect(ctx, c.state, c.identity, peerID, state, lanNow, nil) {
					// Next Range request will dial direct LAN instead of staying on relay.
					cl.Close()
				}
			}()
		}
		return conn, nil
	}
	cl = client.NewGateway(c.identity, c.state, peerID, dial)
	defer cl.Close()
	var device protocol.Device
	if err := cl.JSON(ctx, "/v1/device", nil, &device); err != nil {
		return err
	}
	if device.ID != peerID || device.Version != 1 {
		return errors.New("authenticated identity mismatch")
	}
	return streamServeCommand(ctx, state, cl, peerID, a)
}

// streamServeCommand runs `stream-serve PEER [KEEP_DIR]` over a gateway-backed
// peer connection (auto-waking sleeping peers and recovering dropped links).
// It prints {"port","token","peer"} and serves until stdin closes, the app is
// gone, or it has been idle for streamIdle.
func streamServeCommand(ctx context.Context, state string, cl *client.Client, peerID string, a []string) error {
	if len(a) < 2 || len(a) > 3 {
		return errors.New("stream-serve PEER [KEEP_DIR]")
	}
	keepDir := ""
	if len(a) == 3 && a[2] != "-" {
		if !filepath.IsAbs(a[2]) {
			return errors.New("KEEP_DIR must be an absolute path")
		}
		keepDir = filepath.Clean(a[2])
	}
	cacheDir, release, err := mediastream.PrepareCacheDir(filepath.Join(state, "media-stream"))
	if err != nil {
		return err
	}
	defer release()
	srv, err := mediastream.New(mediastream.Options{
		Source:   mediastream.PeerSource{Client: cl},
		Token:    mediastream.NewToken(),
		CacheDir: cacheDir,
		KeepDir:  keepDir,
	})
	if err != nil {
		return err
	}
	token := srv.Token()
	defer srv.Close()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	hs := &http.Server{Handler: srv, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	go hs.Serve(smallSendBuffer{ln.(*net.TCPListener)})
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		hs.Shutdown(sctx)
	}()
	if err := output(map[string]any{"port": ln.Addr().(*net.TCPAddr).Port, "token": token, "peer": peerID}); err != nil {
		return err
	}
	stdinDone := make(chan struct{})
	go func() {
		lines := bufio.NewScanner(os.Stdin)
		for lines.Scan() {
		}
		close(stdinDone)
	}()
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-stdinDone:
			return nil
		case <-tick.C:
			if srv.Idle(streamIdle) {
				return nil
			}
		}
	}
}

// smallSendBuffer caps each player connection's kernel send buffer, so a
// paused player holds back the peer reads after a little data instead of
// letting loopback autotuning queue megabytes nobody watches.
type smallSendBuffer struct{ *net.TCPListener }

func (l smallSendBuffer) Accept() (net.Conn, error) {
	c, err := l.AcceptTCP()
	if err != nil {
		return nil, err
	}
	_ = c.SetWriteBuffer(256 << 10)
	return c, nil
}
