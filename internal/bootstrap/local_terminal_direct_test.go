// Checks that a paired device's own tmux workspace is not wrapped in a second, local tmux.
package bootstrap

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestDirectRemoteCommandHasNoLocalTmux(t *testing.T) {
	shell, args, err := directRemoteCommand("/usr/bin/ssh", []string{"-tt", "db.x"})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(args, "tmux") || shell == "tmux" {
		t.Fatalf("nested tmux: %s %q", shell, args)
	}
	if args[0] != "-c" || args[1] != reconnectSSHInPane || !slices.Equal(args[len(args)-3:], []string{"/usr/bin/ssh", "-tt", "db.x"}) {
		t.Fatalf("unexpected command: %s %q", shell, args)
	}
}

// A LAN route seen when the tab opened must not pin reconnects to that network.
func TestAgentSSHCommandDoesNotPinLAN(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	peer := strings.Repeat("ab", 32)
	_, args, err := agentSSHCommand(t.TempDir(), t.TempDir(), RemoteTerminalTarget{
		Peer: peer, Transport: "lan", Endpoint: "10.157.130.46:8731", Interface: "wlan0", CIDR: "10.157.130.186/24",
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := strings.Join(args, " ")
	if strings.Contains(cmd, "--transport") || !strings.Contains(cmd, "--endpoint") {
		t.Fatalf("LAN pinned or hint dropped: %s", cmd)
	}
	_, args, _ = agentSSHCommand(t.TempDir(), t.TempDir(), RemoteTerminalTarget{Peer: peer, Transport: "relay"})
	if strings.Contains(strings.Join(args, " "), "--transport") {
		t.Fatalf("relay pinned: %q", args)
	}
	_, args, _ = agentSSHCommand(t.TempDir(), t.TempDir(), RemoteTerminalTarget{Peer: peer, Transport: "tailnet", Endpoint: "100.1.2.3:8731"})
	if !strings.Contains(strings.Join(args, " "), "'--transport' 'tailnet'") {
		t.Fatalf("explicit overlay route dropped: %q", args)
	}
}
