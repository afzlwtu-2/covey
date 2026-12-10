// Tests that a rewritten Termux ~/.tmux.conf reaches a tmux server that is already running.
package bootstrap

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestReloadRunningTmuxSourcesRewrittenConfig(t *testing.T) {
	system, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	root := t.TempDir()
	prefix, home := filepath.Join(root, "usr"), filepath.Join(root, "home")
	tmpDir := filepath.Join(prefix, "tmp")
	for _, dir := range []string{filepath.Join(prefix, "bin"), home, tmpDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(system, filepath.Join(prefix, "bin", "tmux")); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(home, ".tmux.conf")
	write := func(value string) {
		t.Helper()
		if err := os.WriteFile(conf, []byte("set -g @covey_reload_test "+value+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tmux := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(system, append([]string{"-f", conf}, args...)...)
		cmd.Env = []string{"HOME=" + home, "TMUX_TMPDIR=" + tmpDir, "PATH=" + os.Getenv("PATH"), "TERM=xterm-256color"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	// Without a server it must not start one.
	write("1")
	reloadRunningTmux(prefix, home, tmpDir)
	if _, err := os.Stat(filepath.Join(tmpDir, "tmux-"+strconv.Itoa(os.Getuid()), "default")); err == nil {
		t.Fatal("reload started a tmux server")
	}

	tmux("new-session", "-d", "-s", "reload")
	// Same private environment as tmux() above: without it kill-server inherits $TMUX or the
	// default socket and kills the developer's own tmux server, leaking this test's one.
	t.Cleanup(func() {
		cmd := exec.Command(system, "-f", conf, "kill-server")
		cmd.Env = []string{"HOME=" + home, "TMUX_TMPDIR=" + tmpDir, "PATH=" + os.Getenv("PATH"), "TERM=xterm-256color"}
		_ = cmd.Run()
	})
	if got := tmux("show", "-gv", "@covey_reload_test"); got != "1" {
		t.Fatalf("initial option = %q", got)
	}
	write("2")
	reloadRunningTmux(prefix, home, tmpDir)
	if got := tmux("show", "-gv", "@covey_reload_test"); got != "2" {
		t.Fatalf("option after reload = %q, want 2", got)
	}
}
