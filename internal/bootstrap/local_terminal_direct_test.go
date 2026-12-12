// Checks that a paired device's own tmux workspace is not wrapped in a second, local tmux.
package bootstrap

import (
	"slices"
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
