// Tests that the idle sweep stops only Covey's own headless browser after IdleAfter without use, never a visible one or a process that reused the PID, and that headless launches get a CPU-capped systemd scope.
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

// fakeBrowser starts a sleeping process whose command line looks like a browser of dir.
func fakeBrowser(t *testing.T, dir string, flags ...string) *exec.Cmd {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"-c", "sleep 60", "sh"}, flags...)
	cmd := exec.Command("sh", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	_ = os.WriteFile(filepath.Join(dir, "pid"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	return cmd
}

func exited(cmd *exec.Cmd) bool {
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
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
	for _, c := range []*exec.Cmd{visible, foreign} {
		if err := c.Process.Signal(syscall.Signal(0)); err != nil {
			t.Fatalf("process %d was signalled: %v", c.Process.Pid, err)
		}
	}
}

func TestScopedCapsHeadlessBrowser(t *testing.T) {
	if _, err := exec.LookPath("systemd-run"); err != nil {
		t.Skip("no systemd-run")
	}
	bin, args := scoped("/s/browser", "/usr/bin/chromium", []string{"--headless=new", "about:blank"}, []string{"XDG_RUNTIME_DIR=/run/user/1"})
	joined := strings.Join(args, " ")
	if filepath.Base(bin) != "systemd-run" || !strings.Contains(joined, "--scope") ||
		!strings.Contains(joined, "CPUWeight="+strconv.Itoa(cpuWeight)) || !strings.Contains(joined, "CPUQuota="+strconv.Itoa(cpuQuota())+"%") ||
		!strings.HasSuffix(joined, "-- /usr/bin/chromium --headless=new about:blank") {
		t.Fatalf("scoped: %s %s", bin, joined)
	}
	if b, a := scoped("/s/browser", "/usr/bin/chromium", []string{"x"}, nil); b != "/usr/bin/chromium" || len(a) != 1 {
		t.Fatalf("without a user manager: %s %v", b, a)
	}
}
