// What Covey itself needs to know about SSH: whether the owner allows it and this device's host key.
package server

import (
	"context"
	"covey/internal/hostkeys"
	"os"
	"runtime"
	"strings"

	"golang.org/x/crypto/ssh"
)

// runsAsLinuxRoot: a root service offers no shells (Android's root is the app's own opt-in).
func runsAsLinuxRoot() bool { return runtime.GOOS == "linux" && os.Geteuid() == 0 }

func (s *Server) agentSSHEnabled(ctx context.Context) bool {
	if s.DisableAgentSSH || runsAsLinuxRoot() {
		return false
	}
	policy, err := s.Store.NetworkPolicy(ctx, nil)
	return err == nil && policy["network_agent_ssh"]
}

// sshHostKey is this device's SSH host key in authorized_keys form, read once (every Covey SSH
// server presents it); empty when no state directory holds one.
func (s *Server) sshHostKey() string {
	s.hostKeyOnce.Do(func() {
		if s.StateDir == "" {
			return
		}
		signers, err := hostkeys.LoadOrCreate(s.StateDir)
		if err != nil || len(signers) == 0 {
			return
		}
		s.hostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signers[0].PublicKey())))
	})
	return s.hostKey
}
