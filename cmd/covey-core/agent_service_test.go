// Tests agent-service status, ensure, restart, start, and stop against a stubbed systemctl runner so the host service is never touched.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func captureOutput(t *testing.T, fn func() error) (map[string]any, error) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	runErr := fn()
	_ = w.Close()
	os.Stdout = orig
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	if runErr != nil {
		return nil, runErr
	}
	var out map[string]any
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		t.Fatalf("bad JSON %q: %v", buf.String(), err)
	}
	return out, nil
}

func TestAgentServiceRestartStartStop(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux-only systemd user service")
	}
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)

	// Without unit file installed, restart reports an error cleanly.
	out, err := captureOutput(t, func() error { return agentServiceCommand([]string{"restart"}) })
	if err != nil || out["installed"] != false || !strings.Contains(out["error"].(string), "not installed") {
		t.Fatalf("missing unit restart: out=%v err=%v", out, err)
	}

	// Create a dummy unit file and stub systemctl.
	unitDir := filepath.Join(cfg, "systemd", "user")
	if err := os.MkdirAll(unitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unitDir, agentUnit), []byte("[Unit]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	running := true
	var calls []string
	prev := runSystemctl
	runSystemctl = func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if name == "loginctl" {
			return []byte("yes\n"), nil
		}
		if len(args) >= 2 && args[0] == "--user" {
			switch args[1] {
			case "is-active":
				if running {
					return nil, nil
				}
				return nil, errors.New("inactive")
			case "is-enabled":
				return []byte("enabled\n"), nil
			case "stop":
				running = false
				return nil, nil
			case "start", "restart":
				running = true
				return nil, nil
			case "reset-failed":
				return nil, nil
			}
		}
		return nil, nil
	}
	defer func() { runSystemctl = prev }()

	out, err = captureOutput(t, func() error { return agentServiceCommand([]string{"restart"}) })
	if err != nil || out["restarted"] != true || out["running"] != true {
		t.Fatalf("restart: out=%v err=%v", out, err)
	}
	if !strings.Contains(strings.Join(calls, "\n"), "systemctl --user restart "+agentUnit) {
		t.Fatalf("expected systemctl restart call, got %v", calls)
	}

	out, err = captureOutput(t, func() error { return agentServiceCommand([]string{"stop"}) })
	if err != nil || out["stopped"] != true || out["running"] != false {
		t.Fatalf("stop: out=%v err=%v", out, err)
	}

	out, err = captureOutput(t, func() error { return agentServiceCommand([]string{"start"}) })
	if err != nil || out["started"] != true || out["running"] != true {
		t.Fatalf("start: out=%v err=%v", out, err)
	}

	if err := agentServiceCommand([]string{"bogus"}); err == nil {
		t.Fatal("expected error for unknown action")
	}
}
