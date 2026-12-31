// Tests that the idle sweep stops only Covey's own headless browser after IdleAfter without use, never a visible one or a process that reused the PID, and that every launch asks for GPU rendering.
package browserhost

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeCmd is a started process that is reaped as soon as it ends, as launch does.
type fakeCmd struct {
	*exec.Cmd
	done chan struct{}
}

// fakeBrowser starts a sleeping process whose command line looks like a browser of dir.
func fakeBrowser(t *testing.T, dir string, flags ...string) fakeCmd {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// "; :" keeps sh in place: a lone command is exec-replaced, and its command line with it.
	args := append([]string{"-c", "sleep 60; :", "sh"}, flags...)
	cmd := fakeCmd{exec.Command("sh", args...), make(chan struct{})}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait(); close(cmd.done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-cmd.done })
	// The command line shows a moment after the start.
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if b, _ := os.ReadFile("/proc/" + strconv.Itoa(cmd.Process.Pid) + "/cmdline"); strings.Contains(string(b), "--user-data-dir=") {
			break
		}
	}
	_ = os.WriteFile(filepath.Join(dir, "pid"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	return cmd
}

func exited(cmd fakeCmd) bool {
	select {
	case <-cmd.done:
		return true
	case <-time.After(3 * time.Second):
		return false
	}
}

func TestStopIdleStopsOnlyIdleHeadlessBrowser(t *testing.T) {
	state := t.TempDir()
	dir := Options{}.dir(state)
	cmd := fakeBrowser(t, dir, "--headless=new", "--user-data-dir="+filepath.Join(dir, "profile"))
	MarkUsed(state)
	now := time.Now()
	if got := StopIdle(state, IdleAfter, now.Add(IdleAfter/2)); len(got) != 0 {
		t.Fatalf("stopped a browser used %v ago: %v", IdleAfter/2, got)
	}
	got := StopIdle(state, IdleAfter, now.Add(IdleAfter+time.Minute))
	if len(got) != 1 || got[0] != dir {
		t.Fatalf("idle browser not stopped: %v", got)
	}
	if !exited(cmd) {
		t.Fatal("idle browser still running")
	}
	if _, err := os.Stat(filepath.Join(dir, "pid")); !os.IsNotExist(err) {
		t.Fatalf("pid file kept: %v", err)
	}
}

func TestStopIdleKeepsVisibleAndForeignProcesses(t *testing.T) {
	state := t.TempDir()
	dir := Options{}.dir(state)
	// A visible window of this profile: the owner may be looking at it.
	visible := fakeBrowser(t, dir, "--user-data-dir="+filepath.Join(dir, "profile"))
	late := time.Now().Add(IdleAfter + time.Hour)
	if got := StopIdle(state, IdleAfter, late); len(got) != 0 {
		t.Fatalf("stopped a visible browser: %v", got)
	}
	// A headless process of another profile that reused the PID.
	acc := Options{Accounts: true}.dir(state)
	foreign := fakeBrowser(t, acc, "--headless=new", "--user-data-dir=/elsewhere/profile")
	if got := StopIdle(state, IdleAfter, late); len(got) != 0 {
		t.Fatalf("stopped a foreign process: %v", got)
	}
	for _, c := range []fakeCmd{visible, foreign} {
		if err := c.Process.Signal(syscall.Signal(0)); err != nil {
			t.Fatalf("process %d was signalled: %v", c.Process.Pid, err)
		}
	}
}

func TestLaunchArgsUseTheGPU(t *testing.T) {
	for _, headless := range []bool{true, false} {
		joined := strings.Join(launchArgs("/s/browser/profile", headless, true, false, nil), " ")
		for _, f := range gpuFlags {
			if !strings.Contains(joined, f) {
				t.Errorf("headless=%v: %s missing from %s", headless, f, joined)
			}
		}
		if strings.Contains(joined, "--headless") != headless || !strings.HasSuffix(joined, "about:blank") {
			t.Errorf("headless=%v: %s", headless, joined)
		}
	}
}
