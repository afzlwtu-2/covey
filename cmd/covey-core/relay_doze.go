//go:build !slim || relay

// Wake on demand: the agent keeps its relay connections only while they are used, and a
// relay with a push gateway wakes it when a paired device dials (docs/ALERTS_AND_BATTERY_PLAN.md).
package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"covey/internal/push"
	"covey/internal/storage"
)

// defaultDozeIdle is how long the device stays awake after its last generic connection or session.
const defaultDozeIdle = 5 * time.Minute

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
