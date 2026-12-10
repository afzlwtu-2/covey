// Tests which processes make Covey's Android terminal count as using the network.
package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTerminalNetworkBusy(t *testing.T) {
	const usr = "/data/data/com.termux/files/usr/bin/"
	const core = "/data/app/~~x/com.termux-y/lib/arm64/libcovey_core.so"
	cases := []struct {
		name  string
		procs [][3]string // pid, parent, exe
		want  bool
	}{
		{"shells and tmux only", [][3]string{{"10", "1", usr + "tmux"}, {"11", "10", usr + "fish"}}, false},
		{"Covey's own agent", [][3]string{{"5", "1", core}, {"10", "1", usr + "tmux"}}, false},
		{"ssh through Covey's proxy", [][3]string{{"10", "1", usr + "tmux"}, {"11", "10", usr + "fish"},
			{"12", "11", usr + "ssh"}, {"13", "12", usr + "bash"}, {"14", "13", core}}, false},
		{"plain ssh", [][3]string{{"10", "1", usr + "tmux"}, {"11", "10", usr + "fish"}, {"12", "11", usr + "ssh"}}, true},
		{"a download", [][3]string{{"10", "1", usr + "tmux"}, {"11", "10", usr + "fish"}, {"12", "11", usr + "curl"}}, true},
		{"node (an agent CLI)", [][3]string{{"11", "1", usr + "fish"}, {"12", "11", usr + "node"}}, true},
	}
	for _, c := range cases {
		proc := t.TempDir()
		for _, p := range c.procs {
			dir := filepath.Join(proc, p[0])
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			_ = os.Symlink(p[2], filepath.Join(dir, "exe"))
			_ = os.WriteFile(filepath.Join(dir, "stat"), []byte(p[0]+" ("+filepath.Base(p[2])+") S "+p[1]+" 0 0"), 0o600)
		}
		_ = os.MkdirAll(filepath.Join(proc, "self"), 0o700)
		if got := terminalNetworkBusyIn(proc); got != c.want {
			t.Errorf("%s: busy = %v, want %v", c.name, got, c.want)
		}
	}
	if !terminalNetworkBusyIn(filepath.Join(t.TempDir(), "missing")) {
		t.Error("an unreadable /proc must count as busy")
	}
}
