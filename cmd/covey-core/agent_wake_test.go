// Tests the agent wake markers: the status interval and the inotify wake on touch.
package main

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestStatusIntervalFollowsTheApp(t *testing.T) {
	if statusInterval(time.Time{}) != statusSlowInterval {
		t.Fatal("idle agent should update once a minute")
	}
	if statusInterval(time.Now().Add(statusFastWindow)) != statusFastInterval {
		t.Fatal("visible app should get 2 s updates")
	}
}

func TestTouchAgentWakeWakesTheWatcher(t *testing.T) {
	state := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wake := watchDir(ctx, agentWakeDir(state, agentWakeRelay))
	touchAgentWake(state, agentWakeRelay)
	select {
	case <-wake:
	case <-time.After(3 * time.Second):
		t.Fatal("no wake after touching the marker")
	}
	if st, err := os.Stat(agentWakeDir(state, agentWakeUI)); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("wake dir %v %v", st, err)
	}
}
