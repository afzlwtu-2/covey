// Pins each paired device's SSH host key, learned over its mTLS identity, in Covey's known_hosts under the alias every route uses (db.ID), so ssh never asks and never warns when the route changes.
package main

import (
	"os"
	"path/filepath"
	"strings"

	"covey/internal/storage"

	"golang.org/x/crypto/ssh"
)

// sshHostAlias is the known_hosts name of a paired device on every route.
func sshHostAlias(peer string) string { return "db." + peer }

// recordPeerSSHHostKey saves the key a verified device reported and writes it into Covey's
// known_hosts, replacing whatever that alias held (a key first accepted on trust).
func recordPeerSSHHostKey(s *storage.Store, state, peer, key string) {
	key = strings.TrimSpace(key)
	if state == "" || peer == "" || key == "" {
		return
	}
	if _, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key)); err != nil {
		return
	}
	file := coveyKnownHosts(state)
	changed, err := s.RecordPeerSSHHostKey(peer, key)
	if err != nil || (!changed && knownHostsHas(file, sshHostAlias(peer), key)) {
		return
	}
	_ = pinKnownHost(file, sshHostAlias(peer), key)
}

func knownHostsHas(file, alias, key string) bool {
	data, err := os.ReadFile(file)
	return err == nil && strings.Contains("\n"+string(data), "\n"+alias+" "+key+"\n")
}

// pinKnownHost makes alias name exactly key in file: other entries for alias go, the rest stay.
func pinKnownHost(file, alias, key string) error {
	data, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var out strings.Builder
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" {
			continue
		}
		if fields := strings.Fields(line); len(fields) > 0 && !strings.HasPrefix(fields[0], "#") && namesHost(fields[0], alias) {
			continue
		}
		out.WriteString(line + "\n")
	}
	out.WriteString(alias + " " + key + "\n")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".known_hosts-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(out.String()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// namesHost reports whether a known_hosts host field (comma-separated) names alias.
func namesHost(field, alias string) bool {
	for _, h := range strings.Split(field, ",") {
		if h == alias {
			return true
		}
	}
	return false
}
