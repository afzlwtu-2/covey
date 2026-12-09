package bootstrap

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The copied binary keeps the test away from any real tmux on the host:
// recovery only matches processes whose executable is this exact file.
func TestRecoverUnresponsiveTmuxRestartsFrozenServer(t *testing.T) {
	system, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "tmux")
	src, err := os.Open(system)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := os.OpenFile(bin, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	src.Close()
	dst.Close()
	sockets := filepath.Join(dir, "sock")
	if err := os.Mkdir(sockets, 0o700); err != nil {
		t.Fatal(err)
	}
	env := []string{"TMUX_TMPDIR=" + sockets, "PATH=/usr/bin:/bin", "HOME=" + dir, "TERM=xterm"}
	args := []string{"-f", "/dev/null"}
	tmux := func(extra ...string) *exec.Cmd {
		cmd := exec.Command(bin, append(append([]string{}, args...), extra...)...)
		cmd.Env, cmd.Dir = env, dir
		return cmd
	}
	if out, err := tmux("new-session", "-d", "-s", "main").CombinedOutput(); err != nil {
		t.Fatalf("start server: %v %s", err, out)
	}
	t.Cleanup(func() { _ = tmux("kill-server").Run() })
	if recoverUnresponsiveTmux(bin, args, env, dir, sockets) {
		t.Fatal("a healthy server was treated as frozen")
	}
	out, err := tmux("display-message", "-p", "#{pid}").Output()
	if err != nil {
		t.Fatal(err)
	}
	server, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	if server <= 1 {
		t.Fatalf("server pid %q", out)
	}
	if err := syscall.Kill(server, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(server, syscall.SIGKILL) })
	started := time.Now()
	if !recoverUnresponsiveTmux(bin, args, env, dir, sockets) {
		t.Fatal("frozen server not detected")
	}
	if elapsed := time.Since(started); elapsed > tmuxProbeTimeout+3*time.Second {
		t.Fatalf("recovery took %v", elapsed)
	}
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(server, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		var status syscall.WaitStatus
		syscall.Wait4(server, &status, syscall.WNOHANG, nil)
	}
	if data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(server), "stat")); err == nil && !strings.Contains(string(data), ") Z ") {
		t.Fatalf("frozen server still alive: %s", data)
	}
	if out, err := tmux("new-session", "-d", "-s", "main").CombinedOutput(); err != nil {
		t.Fatalf("fresh server did not start: %v %s", err, out)
	}
	if !tmuxResponsive(bin, args, env, dir) {
		t.Fatal("fresh server unresponsive")
	}
}

func TestStableTermuxAdapterSurvivesNativeDirChanges(t *testing.T) {
	root := t.TempDir()
	termRoot := filepath.Join(root, "terminal")
	oldLib := filepath.Join(root, "app-old", "lib")
	newLib := filepath.Join(root, "app-new", "lib")
	for _, d := range []string{oldLib, newLib} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(oldLib, "libcovey_termux_adapt.so"), []byte("v1"), 0o755)
	stable := stableTermuxAdapter(termRoot, filepath.Join(oldLib, "libcovey_termux_adapt.so"))
	if stable != filepath.Join(termRoot, "files", "covey-lib", "libcovey_termux_adapt.so") {
		t.Fatalf("stable path %s", stable)
	}
	before, _ := os.Stat(stable)
	if got := stableTermuxAdapter(termRoot, filepath.Join(oldLib, "libcovey_termux_adapt.so")); got != stable {
		t.Fatal(got)
	}
	if after, _ := os.Stat(stable); !os.SameFile(before, after) {
		t.Fatal("unchanged adapter was rewritten")
	}
	// An app update moves the native directory and ships a new adapter.
	os.RemoveAll(oldLib)
	os.WriteFile(filepath.Join(newLib, "libcovey_termux_adapt.so"), []byte("v2"), 0o755)
	if got := stableTermuxAdapter(termRoot, filepath.Join(newLib, "libcovey_termux_adapt.so")); got != stable {
		t.Fatal(got)
	}
	if data, _ := os.ReadFile(stable); string(data) != "v2" {
		t.Fatalf("adapter not refreshed: %q", data)
	}
	if info, _ := os.Stat(stable); info.Mode().Perm()&0o111 == 0 {
		t.Fatal("adapter not executable")
	}
	if got := stableTermuxAdapter(termRoot, stable); got != stable {
		t.Fatal("stable source not kept")
	}
	if got := stableTermuxAdapter(termRoot, filepath.Join(root, "missing.so")); got != filepath.Join(root, "missing.so") {
		t.Fatal("missing source should fall back to itself")
	}
}
