// Tests of separately installed add-on programs with the test binary as the program: start on demand, staying while it works, idle stop, and waiting after a crash.
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"covey/internal/auth"
	"covey/internal/storage"
)

// programTestRole is the add-on's program: files in the state folder make it crash or work.
func programTestRole(state string) int {
	exists := func(name string) bool { _, err := os.Stat(filepath.Join(state, name)); return err == nil }
	if exists("test-crash") {
		return 3
	}
	if len(os.Args) < 3 || os.Args[1] != "agent-program" {
		fmt.Fprintln(os.Stderr, "unexpected arguments", os.Args)
		return 2
	}
	svc := agentServices["actions"]
	svc.busy = func() bool { return exists("test-busy") }
	agentServices = map[string]agentService{"actions": svc}
	if err := agentProgram(os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func testProgramHost(t *testing.T) (*programHost, string) {
	t.Helper()
	state := filepath.Join(t.TempDir(), "state")
	s, err := storage.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	id, err := auth.Load(s, "host")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ChangeModules([]string{"actions"}, true, false, 0); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(state, "addons-v1", "active.json")
	if err = os.MkdirAll(filepath.Dir(active), 0o700); err == nil {
		err = os.WriteFile(active, []byte("{}"), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(active)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("COVEY_TEST_ROLE", "program")
	t.Setenv("COVEY_TEST_STATE", state)
	builtIn["actions"] = false
	idle := programIdle
	ctx, cancel := context.WithCancel(context.Background())
	env := &agentEnv{ctx: ctx, state: state, store: s, id: id, route: func() (string, string) { return "lo", "127.0.0.1/8" }}
	h := newProgramHost(ctx, env, []string{"--state", state})
	h.paths = map[string]string{"actions": exe}
	h.stamp = fmt.Sprint(st.ModTime().UnixNano(), st.Size(), st.Sys().(*syscall.Stat_t).Ino)
	t.Cleanup(func() {
		cancel()
		h.procs["actions"].stop()
		builtIn["actions"], programIdle = true, idle
	})
	return h, state
}

func askProgram(h *programHost) error {
	req, _ := http.NewRequest(http.MethodGet, "http://program/v1/nothing", nil)
	res, err := h.Transport("actions").RoundTrip(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	h.http["actions"].CloseIdleConnections()
	if res.StatusCode < 400 {
		return fmt.Errorf("a request without a paired device got %s", res.Status)
	}
	return nil
}

func TestProgramStartsOnDemandAndStopsIdle(t *testing.T) {
	h, state := testProgramHost(t)
	p := h.procs["actions"]
	if p.running() != "" {
		t.Fatal("runs without a request")
	}
	if err := askProgram(h); err != nil {
		t.Fatal(err)
	}
	eventually(t, "connection closed", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.conns == 0 })
	p.review(false)
	if p.running() == "" {
		t.Fatal("stopped before it was idle")
	}

	programIdle = 0
	busy := filepath.Join(state, "test-busy")
	if err := os.WriteFile(busy, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p.review(false)
	eventually(t, "its refusal", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return !p.asking })
	if p.running() == "" {
		t.Fatal("stopped during its work")
	}
	if err := os.Remove(busy); err != nil {
		t.Fatal(err)
	}
	p.review(false)
	eventually(t, "idle stop", func() bool { return p.running() == "" })
	if err := askProgram(h); err != nil {
		t.Fatal("start after an idle stop: ", err)
	}
}

func TestCrashingProgramWaitsBeforeItsNextStart(t *testing.T) {
	h, state := testProgramHost(t)
	p := h.procs["actions"]
	crash := filepath.Join(state, "test-crash")
	if err := os.WriteFile(crash, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := askProgram(h); err == nil {
		t.Fatal("a crashed program answered")
	}
	eventually(t, "its end", func() bool { return p.running() == "" })
	p.mu.Lock()
	first := p.retry
	p.mu.Unlock()
	if first < programFirstRetry {
		t.Fatalf("starts again after %s", first)
	}
	if err := askProgram(h); err == nil || p.running() != "" {
		t.Fatal("started again at once")
	}
	if err := os.Remove(crash); err != nil {
		t.Fatal(err)
	}
	time.Sleep(first)
	if err := askProgram(h); err != nil {
		t.Fatal("start after the wait: ", err)
	}
}
