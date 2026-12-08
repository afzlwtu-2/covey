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

const defaultDozeIdle = 2 * time.Minute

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

// relayActivity counts relayed streams that are open and when one last opened or closed.
type relayActivity struct {
	open atomic.Int64
	last atomic.Int64 // unix nanoseconds
}

func (a *relayActivity) touch() { a.last.Store(time.Now().UnixNano()) }

// busyUntil is when the device may doze, given idle time after the last stream.
// Agent SSH and remote desktop sessions over any transport (tsnet, WireGuard, LAN) count too:
// dozing pauses those transports on Android.
func (a *relayActivity) busyUntil(idle time.Duration) time.Time {
	if a.open.Load() > 0 || server.LiveSessions() > 0 {
		return time.Now().Add(idle)
	}
	last := time.Time{}
	if n := a.last.Load(); n != 0 {
		last = time.Unix(0, n)
	}
	if ended := server.LastSessionEnded(); ended.After(last) {
		last = ended
	}
	if last.IsZero() {
		return last
	}
	return last.Add(idle)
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
	l.a.open.Add(1)
	l.a.touch()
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
	})
	return c.Conn.Close()
}
