// Wake on demand: the agent keeps its relay connections only while they are used, and a
// relay with a push gateway wakes it when a paired device dials (docs/ALERTS_AND_BATTERY_PLAN.md).
package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"covey/internal/push"
	"covey/internal/server"
	"covey/internal/storage"
)

// defaultDozeIdle is how long the device stays awake after its last generic connection or session.
const defaultDozeIdle = 5 * time.Minute

// Activity-specific wake holds keep a sleeping-capable phone (e.g. POCO/Vivo) awake while a
// paired device is actively browsing files, streaming buffered video, using a terminal, or
// running agent chats, while passive status checks (/v1/device) still yield promptly.
const (
	fileManagerWakeHold = 10 * time.Minute
	mediaStreamWakeHold = 15 * time.Minute
	terminalWakeHold    = 15 * time.Minute
	agentChatWakeHold   = 15 * time.Minute
)

// holdDurationForPath returns how long an authenticated peer request on path should keep this
// device awake after the request finishes (0 means use only the normal idle window).
func holdDurationForPath(path string) time.Duration {
	switch {
	case path == "/v1/files/range":
		return mediaStreamWakeHold
	case strings.HasPrefix(path, "/v1/files/"),
		strings.HasPrefix(path, "/v1/termux-files/"),
		strings.HasPrefix(path, "/v1/share/"):
		return fileManagerWakeHold
	case path == "/v1/ssh",
		path == "/v1/desktop",
		strings.HasPrefix(path, "/v1/terminal-files"):
		return terminalWakeHold
	case strings.HasPrefix(path, "/v1/chat"):
		return agentChatWakeHold
	default:
		return 0
	}
}

// pushTokenPath holds this device's FCM token, written by the Android app.
func pushTokenPath(state string) string { return filepath.Join(state, "push", "token") }

// readPushToken returns the saved push token, or "" when there is none or it is malformed.
func readPushToken(state string) string {
	b, err := os.ReadFile(pushTokenPath(state))
	if err != nil {
		return ""
	}
	t := strings.TrimSpace(string(b))
	if !push.ValidToken(t) {
		return ""
	}
	return t
}

// writePushToken saves (or with "" removes) the push token for the agent to register.
func writePushToken(state, token string) error {
	path := pushTokenPath(state)
	if token == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if !push.ValidToken(token) {
		return errors.New("not a push token")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(token), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// dozeIdleOverride shortens the idle time in tests.
var dozeIdleOverride time.Duration

func dozeIdle(cfg storage.RelaySettings) time.Duration {
	if dozeIdleOverride > 0 {
		return dozeIdleOverride
	}
	if cfg.DozeIdle > 0 {
		return time.Duration(cfg.DozeIdle) * time.Second
	}
	return defaultDozeIdle
}

// relayActivity counts connections that are open (relayed, direct LAN and overlay), when
// one last opened or closed, and feature-specific awake holds (file manager, video streaming,
// terminal, running agents).
type relayActivity struct {
	open      atomic.Int64
	last      atomic.Int64 // unix nanoseconds
	holdUntil atomic.Int64 // unix nanoseconds: minimum time until which the device stays awake
	kick      chan struct{}
	busyCheck atomic.Pointer[func() bool]
}

func newActivity() *relayActivity { return &relayActivity{kick: make(chan struct{}, 1)} }

// agentActivity is shared by every listener of this agent, so a LAN connection keeps the
// device awake as a relayed one does.
var agentActivity = newActivity()

func (a *relayActivity) setBusyCheck(fn func() bool) {
	if fn == nil {
		a.busyCheck.Store(nil)
		return
	}
	a.busyCheck.Store(&fn)
}

// extendHold extends the device's active wake window to at least now+d and wakes the relay
// loop so it sees the new hold.
func (a *relayActivity) extendHold(d time.Duration) {
	if a.raiseHold(d) {
		a.touch()
		a.kickBusy()
	}
}

// raiseHold moves the wake window to at least now+d without waking the relay loop and says
// whether it moved.
func (a *relayActivity) raiseHold(d time.Duration) bool {
	if d <= 0 {
		return false
	}
	target := time.Now().Add(d).UnixNano()
	for {
		cur := a.holdUntil.Load()
		if cur >= target {
			return false
		}
		if a.holdUntil.CompareAndSwap(cur, target) {
			return true
		}
	}
}

// noteActivity records an authenticated peer request and extends the wake hold for active
// user features (file manager, video streaming, terminal, agent chats).
func (a *relayActivity) noteActivity(path string) {
	a.touch()
	if d := holdDurationForPath(path); d > 0 {
		a.extendHold(d)
	}
}

// working reports whether an agent chat works now.
func (a *relayActivity) working() bool {
	fn := a.busyCheck.Load()
	return fn != nil && (*fn)()
}

func (a *relayActivity) busyNow() bool {
	if a.open.Load() > 0 || server.LiveSessions() > 0 {
		return true
	}
	if a.working() {
		// While an agent chat is actively working, keep the trailing post-turn hold fresh too.
		// No kick: the relay loop calls busyNow when kicked, and a kick here would make it spin
		// at full CPU for as long as a chat works (seen 2026-12-19: 100-130% on the laptop).
		a.raiseHold(agentChatWakeHold)
		a.touch()
		return true
	}
	if until := a.holdUntil.Load(); until > 0 && time.Now().UnixNano() < until {
		return true
	}
	return false
}

func (a *relayActivity) touch() { a.last.Store(time.Now().UnixNano()) }

// opened records a new connection and wakes a dozing relay loop.
func (a *relayActivity) opened() {
	a.open.Add(1)
	a.touch()
	a.kickBusy()
}

// kickBusy notifies the relay loop immediately when local busy work (chats, sign-ins) changes.
func (a *relayActivity) kickBusy() {
	select {
	case a.kick <- struct{}{}:
	default:
	}
}

// track counts the connections a listener accepts as activity.
func (a *relayActivity) track(l net.Listener) net.Listener {
	return activityListener{Listener: l, a: a}
}

// busyUntil is when the device may doze, given idle time after the last stream.
// Agent SSH, remote desktop, file manager, media streaming and agent chat activity holds count too:
// dozing pauses those transports on Android.
func (a *relayActivity) busyUntil(idle time.Duration) time.Time {
	now := time.Now()
	var until time.Time
	if a.busyNow() {
		until = now.Add(idle)
	}
	if h := a.holdUntil.Load(); h > 0 {
		if ht := time.Unix(0, h); ht.After(until) {
			until = ht
		}
	}
	last := time.Time{}
	if n := a.last.Load(); n != 0 {
		last = time.Unix(0, n)
	}
	if ended := server.LastSessionEnded(); ended.After(last) {
		last = ended
	}
	if !last.IsZero() {
		if t := last.Add(idle); t.After(until) {
			until = t
		}
	}
	return until
}

type activityListener struct {
	net.Listener
	a *relayActivity
}

func (l activityListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.a.opened()
	return &activityConn{Conn: c, a: l.a}, nil
}

type activityConn struct {
	net.Conn
	a    *relayActivity
	once sync.Once
}

func (c *activityConn) Close() error {
	c.once.Do(func() {
		c.a.open.Add(-1)
		c.a.touch()
		select {
		case c.a.kick <- struct{}{}:
		default:
		}
	})
	return c.Conn.Close()
}

// Unwrap lets netstats find the meter of the connection underneath (relay streams carry one).
func (c *activityConn) Unwrap() net.Conn { return c.Conn }
