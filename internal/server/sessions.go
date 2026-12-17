// Counts live Agent SSH and remote desktop sessions in this agent, whatever transport carries
// them, so wake on demand never dozes (and pauses tsnet or WireGuard) under an open session.
package server

import (
	"sync/atomic"
	"time"
)

var (
	liveSessions     atomic.Int64
	lastSessionEnded atomic.Int64
	onSessionEnded   atomic.Pointer[func()]
)

// SetOnSessionEnded registers a callback run whenever an SSH or desktop session closes.
func SetOnSessionEnded(fn func()) {
	if fn == nil {
		onSessionEnded.Store(nil)
		return
	}
	onSessionEnded.Store(&fn)
}

// LiveSessions is the number of open Agent SSH and remote desktop sessions.
func LiveSessions() int64 { return liveSessions.Load() }

// LastSessionEnded is when the most recent session closed (zero if none has).
func LastSessionEnded() time.Time {
	if n := lastSessionEnded.Load(); n != 0 {
		return time.Unix(0, n)
	}
	return time.Time{}
}

// HoldSession marks a session open until the returned function runs.
func HoldSession() func() {
	liveSessions.Add(1)
	return func() {
		lastSessionEnded.Store(time.Now().UnixNano())
		liveSessions.Add(-1)
		if fn := onSessionEnded.Load(); fn != nil {
			(*fn)()
		}
	}
}
