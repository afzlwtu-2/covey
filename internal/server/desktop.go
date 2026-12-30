//go:build !slim || desktop

package server

import (
	"context"
	"covey/internal/features"
	"covey/internal/remotedesk"
	"covey/internal/storage"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	desktopBusy  atomic.Bool
	desktopAvail struct {
		sync.Mutex
		at     time.Time
		ok     bool
		reason string
	}
)

// desktopAvailable caches whether any capture backend works; /v1/device is
// polled, and probing the portal and GStreamer each time would be wasteful.
// When none works, reason is why the most general one (the last tried, such as
// the Wayland portal after root capture) cannot run, for the viewer to show.
func desktopAvailable() (ok bool, reason string) {
	desktopAvail.Lock()
	defer desktopAvail.Unlock()
	ttl := 30 * time.Second
	if runtime.GOOS == "android" && !desktopAvail.ok {
		// The phone's check is one local socket dial; a viewer should see sharing that was
		// just turned on without waiting half a minute.
		ttl = 3 * time.Second
	}
	if time.Since(desktopAvail.at) < ttl {
		return desktopAvail.ok, desktopAvail.reason
	}
	desktopAvail.ok, desktopAvail.reason = false, ""
	for _, b := range remotedesk.Backends() {
		if b.ID == "test-pattern-v1" {
			continue
		}
		if b.Available {
			desktopAvail.ok, desktopAvail.reason = true, ""
			break
		}
		desktopAvail.reason = b.Reason
	}
	desktopAvail.at = time.Now()
	return desktopAvail.ok, desktopAvail.reason
}

// DesktopFeatures are the capabilities of this device's screen now, and why it cannot be shown.
func DesktopFeatures() []string {
	ok, reason := desktopAvailable()
	var out []string
	if ok {
		out = append(out, remotedesk.Feature)
	} else if runtime.GOOS == "android" {
		out = append(out, remotedesk.OffFeature)
	}
	if reason != "" {
		out = append(out, desktopReasonPrefix+reason)
	}
	return out
}

func desktopReasons() []string {
	if _, reason := desktopAvailable(); reason != "" {
		return []string{desktopReasonPrefix + reason}
	}
	return nil
}

func desktopRank(level string) int {
	switch level {
	case storage.DesktopControl:
		return 2
	case storage.DesktopView:
		return 1
	}
	return 0
}

func (s *Server) desktop(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		fail(w, http.StatusForbidden, "unpaired_device")
		return
	}
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), remotedesk.Upgrade) {
		fail(w, http.StatusUpgradeRequired, "upgrade_required")
		return
	}
	peer := peerID(r)
	level, err := s.Store.DesktopAccess(r.Context(), peer)
	if err != nil || level == storage.DesktopNone {
		fail(w, http.StatusForbidden, "desktop_access_required")
		return
	}
	remotedesk.StateDir = s.StateDir
	name := r.Header.Get("X-Covey-Desktop-Backend")
	if name == "" {
		// A headless host or test agent can pin its backend.
		name = os.Getenv("COVEY_DESKTOP_BACKEND")
	}
	backend, err := remotedesk.Pick(name)
	if err != nil {
		failMessage(w, http.StatusServiceUnavailable, "desktop_unavailable", err.Error())
		return
	}
	// One session at a time: each one may raise an approval dialog on the
	// host, and two encoders would compete for the GPU and the uplink.
	// A viewer that reconnects right away may arrive while the previous
	// session is still releasing its encoder: wait briefly for it.
	for wait := 0; !desktopBusy.CompareAndSwap(false, true); wait++ {
		if wait >= 40 || r.Context().Err() != nil {
			fail(w, http.StatusConflict, "desktop_busy")
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer desktopBusy.Store(false)
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		fail(w, http.StatusInternalServerError, "hijack_failed")
		return
	}
	defer conn.Close()
	defer HoldSession()()
	_ = conn.SetDeadline(time.Time{})
	if _, err := io.WriteString(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+remotedesk.Upgrade+"\r\nX-Covey-Version: 1\r\n\r\n"); err != nil {
		return
	}
	if err := rw.Flush(); err != nil {
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	// Revoking the device or lowering its level ends the session.
	granted := desktopRank(level)
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				now, err := s.Store.DesktopAccess(ctx, peer)
				if err != nil || desktopRank(now) < granted {
					cancel()
					_ = conn.Close()
					return
				}
			}
		}
	}()
	var rx, tx *atomic.Int64
	if s.Stats != nil {
		rx, tx = &s.Stats.BytesReceived, &s.Stats.BytesSent
	}
	wrapped := &hijackedSSHConn{Conn: conn, r: rw.Reader, rx: rx, tx: tx}
	_ = remotedesk.Serve(ctx, remotedesk.NewConn(wrapped), remotedesk.HostOptions{
		Backend: backend,
		Control: level == storage.DesktopControl,
	})
}

func init() {
	programParts["desktop"] = programPart{
		routes: func(s *Server, mux *http.ServeMux) {
			mux.HandleFunc("POST "+desktopEndpoint, s.desktop)
		},
		features: func(_ context.Context, _ *Server, on features.Inventory) []string {
			if !on.Has("desktop") {
				return desktopReasons()
			}
			return DesktopFeatures()
		},
	}
}
