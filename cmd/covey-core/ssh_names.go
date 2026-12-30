package main

import (
	"bytes"
	"context"
	gwsocket "covey/internal/netgw/socket"
	"covey/internal/selfexe"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"covey/internal/auth"
	"covey/internal/storage"
)

// SSH names: `ssh NAME`, `ssh NAME.covey` and `covey ssh NAME` reach a paired device through
// the Covey agent (mTLS over any route the device allows), with no Tailscale or DNS.

type sshNameOwner struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Self     bool   `json:"self,omitempty"`
	Explicit bool   `json:"explicit"`
}

type sshNameConflict struct {
	Name   string         `json:"name"`
	Owners []sshNameOwner `json:"owners"`
}

type sshNamesPeer struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	SSHName    string   `json:"ssh_name,omitempty"`
	Source     string   `json:"source,omitempty"`
	Advertised string   `json:"advertised,omitempty"`
	Local      string   `json:"local,omitempty"`
	Superseded bool     `json:"local_superseded,omitempty"`
	Automatic  []string `json:"automatic,omitempty"`
	Reachable  []string `json:"reachable"`
}

type sshNamesReport struct {
	Self      sshNamesPeer      `json:"self"`
	Peers     []sshNamesPeer    `json:"peers"`
	Conflicts []sshNameConflict `json:"conflicts"`
}

// buildSSHNamesReport lists every name and the names more than one device claims. Two devices
// with the same explicit name, or with the same automatic name and no explicit holder, cannot
// be reached by that name; this device sharing a name with a paired device confuses the
// devices that pair with both.
func buildSSHNamesReport(store *storage.Store, id *auth.Identity) (sshNamesReport, error) {
	all, err := pairedSSHNames(store)
	if err != nil {
		return sshNamesReport{}, err
	}
	report := sshNamesReport{Peers: []sshNamesPeer{}, Conflicts: []sshNameConflict{}}
	owners := map[string][]sshNameOwner{}
	selfName := store.SelfSSHName()
	report.Self = sshNamesPeer{ID: id.ID, Name: id.Name, SSHName: selfName, Reachable: []string{}}
	if selfName != "" {
		report.Self.Source = "device"
		owners[selfName] = append(owners[selfName], sshNameOwner{ID: id.ID, Name: id.Name, Self: true, Explicit: true})
	}
	if slug := storage.NormalizeSSHName(slugifyPeerName(id.Name)); slug != "" && slug != selfName {
		report.Self.Automatic = []string{slug}
		owners[slug] = append(owners[slug], sshNameOwner{ID: id.ID, Name: id.Name, Self: true})
	}
	for _, n := range all {
		display := n.Peer.Alias
		if display == "" {
			display = n.Peer.Name
		}
		if n.SSHName != "" {
			owners[n.SSHName] = append(owners[n.SSHName], sshNameOwner{ID: n.Peer.ID, Name: display, Explicit: true})
		}
		for _, a := range n.Automatic {
			owners[a] = append(owners[a], sshNameOwner{ID: n.Peer.ID, Name: display})
		}
	}
	conflicted := map[string]bool{}
	for name, list := range owners {
		var explicitPeers, automaticPeers, selfExplicit, selfAny int
		for _, o := range list {
			switch {
			case o.Self:
				selfAny++
				if o.Explicit {
					selfExplicit++
				}
			case o.Explicit:
				explicitPeers++
			default:
				automaticPeers++
			}
		}
		if explicitPeers > 1 || (explicitPeers == 0 && automaticPeers > 1) ||
			(selfExplicit > 0 && explicitPeers+automaticPeers > 0) || (selfAny > 0 && explicitPeers > 0) {
			sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
			report.Conflicts = append(report.Conflicts, sshNameConflict{Name: name, Owners: list})
		}
		// Only names that no longer pick one paired device are unusable.
		if explicitPeers > 1 || (explicitPeers == 0 && automaticPeers > 1) {
			conflicted[name] = true
		}
	}
	sort.Slice(report.Conflicts, func(i, j int) bool { return report.Conflicts[i].Name < report.Conflicts[j].Name })
	for _, n := range all {
		entry := sshNamesPeer{
			ID: n.Peer.ID, Name: n.Peer.Name, SSHName: n.SSHName, Source: n.Source,
			Advertised: n.Advertised, Local: n.Local, Automatic: n.Automatic,
			Superseded: n.Local != "" && n.Advertised != "" && n.Local != n.Advertised,
			Reachable:  []string{},
		}
		if n.Peer.Alias != "" {
			entry.Name = n.Peer.Alias
		}
		if n.SSHName != "" && !conflicted[n.SSHName] {
			entry.Reachable = append(entry.Reachable, n.SSHName)
		}
		for _, a := range n.Automatic {
			explicitElsewhere := false
			for _, o := range owners[a] {
				if o.Explicit && !o.Self && o.ID != n.Peer.ID {
					explicitElsewhere = true
				}
			}
			if !conflicted[a] && !explicitElsewhere {
				entry.Reachable = append(entry.Reachable, a)
			}
		}
		report.Peers = append(report.Peers, entry)
	}
	return report, nil
}

// sshNameCommand: ssh-names | ssh-name self NAME | ssh-name set PEER NAME ("" clears).
func sshNameCommand(store *storage.Store, state string, id *auth.Identity, a []string) error {
	if a[0] == "ssh-names" {
		report, err := buildSSHNamesReport(store, id)
		if err != nil {
			return err
		}
		return output(report)
	}
	switch {
	case len(a) == 3 && a[1] == "self":
		if err := store.SetSelfSSHName(a[2]); err != nil {
			return err
		}
	case len(a) == 4 && a[1] == "set":
		peer, ok := matchAgentSSHPeer(store, a[2])
		if !ok {
			return errors.New("paired device not found")
		}
		if err := store.SetPeerSSHAlias(peer.ID, a[3]); err != nil {
			return err
		}
	default:
		return errors.New(`ssh-name self NAME | ssh-name set PEER NAME (an empty NAME "" clears it)`)
	}
	_, _ = syncUserSSHConfig(store, state, id)
	report, err := buildSSHNamesReport(store, id)
	if err != nil {
		return err
	}
	return output(report)
}

// sshNameUnresolved exits 0 when HOST does not resolve, so a name that Tailscale MagicDNS or
// the local network already serves keeps its usual route.
func sshNameUnresolved(host string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	addrs, err := gwsocket.LookupHost(ctx, host)
	return err != nil || len(addrs) == 0
}

func coveyCLIForSSH(state string) string {
	stable := filepath.Join(state, "bin", "covey-core")
	if st, err := os.Stat(stable); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
		return stable
	}
	if self, err := selfexe.Path(); err == nil {
		return self
	}
	return stable
}

func coveyKnownHosts(state string) string {
	return filepath.Join(state, "terminal", "home", ".ssh", "known_hosts")
}

// sshConfigQuote quotes one ssh_config word; % is doubled where ssh expands tokens.
func sshConfigQuote(s string, tokens bool) string {
	if tokens {
		s = strings.ReplaceAll(s, "%", "%%")
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

func shellWord(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func agentSSHProxyCommand(cli, state, peer string) string {
	return strings.ReplaceAll(strings.Join([]string{shellWord(cli), "--state", shellWord(state), "agent-ssh-proxy", peer}, " "), "%", "%%")
}

// coveySSHConfig renders the file ~/.ssh/config includes: for each paired device, its names
// reach it through Covey when they do not resolve (no Tailscale), and NAME.covey always does.
// Every route checks the device's one host key under db.ID in Covey's known_hosts.
func coveySSHConfig(report sshNamesReport, cli, state string) string {
	var b strings.Builder
	b.WriteString("# Generated by Covey from its paired devices; changes are overwritten.\n")
	b.WriteString("# Settings → SSH names. NAME.covey always goes through Covey; a plain NAME does\n")
	b.WriteString("# when it does not resolve, so Tailscale MagicDNS names keep their route.\n")
	b.WriteString("# The ProxyCommand reaches only the paired device's pinned identity over mTLS.\n")
	for _, p := range report.Peers {
		if len(p.Reachable) == 0 {
			continue
		}
		options := fmt.Sprintf("    HostKeyAlias db.%s\n    UserKnownHostsFile %s\n    StrictHostKeyChecking accept-new\n    ProxyCommand %s\n",
			p.ID, sshConfigQuote(coveyKnownHosts(state), true), agentSSHProxyCommand(cli, state, p.ID))
		covey := make([]string, 0, len(p.Reachable))
		for _, name := range p.Reachable {
			covey = append(covey, name+".covey")
		}
		fmt.Fprintf(&b, "\n# %s\nHost %s\n%s", strings.ReplaceAll(p.Name, "\n", " "), strings.Join(covey, " "), options)
		exec := strings.ReplaceAll(strings.ReplaceAll(strings.Join([]string{shellWord(cli), "--state", shellWord(state), "ssh-name-unresolved"}, " "), "%", "%%"), `"`, `\"`) + " %h"
		fmt.Fprintf(&b, "Match host %s exec \"%s\"\n%s", strings.Join(p.Reachable, ","), exec, options)
		// A name that resolves (Tailscale MagicDNS) reaches whatever SSH server listens there: Covey's
		// own on a phone (its tsnet node), but the system's OpenSSH or Tailscale SSH on a laptop or
		// server, with another key. Its key is kept under its own alias (ts.ID), so neither route
		// turns into a changed-host-key warning for the other.
		fmt.Fprintf(&b, "Host %s\n    HostKeyAlias ts.%s\n    UserKnownHostsFile %s\n    StrictHostKeyChecking accept-new\n",
			strings.Join(p.Reachable, " "), p.ID, sshConfigQuote(coveyKnownHosts(state), true))
	}
	return b.String()
}

const (
	userSSHConfigBegin = "# BEGIN COVEY SSH NAMES (managed by Covey: Settings → SSH names)"
	userSSHConfigEnd   = "# END COVEY SSH NAMES"
	userSSHConfigPref  = "ssh.user-config"
)

func userSSHConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("home directory unavailable")
	}
	return filepath.Join(home, ".ssh", "config"), nil
}

// stripManagedBlock removes Covey's block (and the blank line after it) from a config.
func stripManagedBlock(data []byte) []byte {
	lines := strings.SplitAfter(string(data), "\n")
	var out strings.Builder
	in, skipBlank := false, false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "# BEGIN COVEY SSH NAMES"):
			in = true
			continue
		case in && trimmed == userSSHConfigEnd:
			in, skipBlank = false, true
			continue
		case in:
			continue
		case skipBlank && trimmed == "":
			skipBlank = false
			continue
		}
		skipBlank = false
		out.WriteString(line)
	}
	return []byte(out.String())
}

// setUserSSHInclude adds or removes the Include at the top of ~/.ssh/config. Includes outside a
// Host block apply to every host, and ssh keeps the first value it reads, so it goes first.
func setUserSSHInclude(on bool, include string) (bool, error) {
	path, err := userSSHConfigPath()
	if err != nil {
		return false, err
	}
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	next := stripManagedBlock(old)
	if on {
		block := fmt.Sprintf("%s\nInclude %s\n%s\n\n", userSSHConfigBegin, sshConfigQuote(include, false), userSSHConfigEnd)
		next = append([]byte(block), next...)
	}
	if bytes.Equal(old, next) {
		return false, nil
	}
	if !on && len(old) == 0 {
		return false, nil
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	mode := os.FileMode(0o600)
	if st, statErr := os.Stat(path); statErr == nil {
		mode = st.Mode().Perm()
	}
	return writeIfChanged(path, next, mode)
}

func userSSHConfigEnabled(store *storage.Store) bool {
	v, _, _ := store.Preference(userSSHConfigPref)
	return v != "off"
}

// refreshIncludedSSHConfig rewrites the names file at agent start, but only when ~/.ssh/config
// already includes this state's file: an agent on a scratch state (tests, e2e scripts) never
// takes the owner's SSH names over.
func refreshIncludedSSHConfig(store *storage.Store, state string, id *auth.Identity) error {
	if runtime.GOOS != "linux" || !userSSHConfigEnabled(store) {
		return nil
	}
	path, err := userSSHConfigPath()
	if err != nil {
		return nil
	}
	cfg, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	if !sshConfigIncludes(cfg, filepath.Join(state, "ssh", "covey_config")) {
		return nil
	}
	_, err = syncUserSSHConfig(store, state, id)
	return err
}

// sshConfigIncludes reports whether Covey's managed block in cfg includes file.
func sshConfigIncludes(cfg []byte, file string) bool {
	return bytes.Contains(cfg, []byte(userSSHConfigBegin+"\nInclude "+sshConfigQuote(file, false)+"\n"))
}

// syncUserSSHConfig rewrites Covey's SSH names file and keeps the Include in ~/.ssh/config in
// step with the setting (on unless turned off). Linux only: Android terminals carry their own.
func syncUserSSHConfig(store *storage.Store, state string, id *auth.Identity) (map[string]any, error) {
	res := map[string]any{"supported": runtime.GOOS == "linux"}
	if runtime.GOOS != "linux" {
		return res, nil
	}
	enabled := userSSHConfigEnabled(store)
	res["enabled"] = enabled
	file := filepath.Join(state, "ssh", "covey_config")
	res["file"] = file
	if path, err := userSSHConfigPath(); err == nil {
		res["user_config"] = path
	}
	if !enabled {
		changed, err := setUserSSHInclude(false, file)
		res["changed"] = changed
		return res, err
	}
	report, err := buildSSHNamesReport(store, id)
	if err != nil {
		return res, err
	}
	if err = os.MkdirAll(filepath.Dir(coveyKnownHosts(state)), 0o700); err != nil {
		return res, err
	}
	if err = os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return res, err
	}
	fileChanged, err := writeIfChanged(file, []byte(coveySSHConfig(report, coveyCLIForSSH(state), state)), 0o600)
	if err != nil {
		return res, err
	}
	includeChanged, err := setUserSSHInclude(true, file)
	res["changed"] = fileChanged || includeChanged
	names := map[string][]string{}
	for _, p := range report.Peers {
		names[p.ID] = p.Reachable
	}
	res["names"] = names
	return res, err
}

// sshConfigCommand: ssh-config status|sync|on|off.
func sshConfigCommand(store *storage.Store, state string, id *auth.Identity, a []string) error {
	action := "status"
	if len(a) > 1 {
		action = a[1]
	}
	switch action {
	case "status", "sync":
	case "on", "off":
		if err := store.SetPreference(userSSHConfigPref, action); err != nil {
			return err
		}
	default:
		return errors.New("ssh-config status|sync|on|off")
	}
	if action == "status" {
		path, _ := userSSHConfigPath()
		data, _ := os.ReadFile(path)
		return output(map[string]any{
			"supported": runtime.GOOS == "linux", "enabled": userSSHConfigEnabled(store),
			"included": bytes.Contains(data, []byte(userSSHConfigBegin)), "user_config": path,
			"file": filepath.Join(state, "ssh", "covey_config"),
		})
	}
	res, err := syncUserSSHConfig(store, state, id)
	if err != nil {
		return err
	}
	return output(res)
}

// coveySSHExec runs the system ssh to a paired device: covey ssh [USER@]NAME [ssh arguments].
func coveySSHExec(store *storage.Store, state string, a []string) error {
	if len(a) < 2 {
		return errors.New("ssh [USER@]NAME [ssh options and command]")
	}
	// The destination is the first argument that is not an option (or an option's value).
	dest := -1
	withValue := "BbcDEeFIiJLlmOoPpRSWw"
	for i := 1; i < len(a); i++ {
		arg := a[i]
		if arg == "--" {
			if i+1 < len(a) {
				dest = i + 1
			}
			break
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			if len(arg) == 2 && strings.ContainsRune(withValue, rune(arg[1])) {
				i++
			}
			continue
		}
		dest = i
		break
	}
	if dest < 0 {
		return errors.New("ssh [USER@]NAME [ssh options and command]")
	}
	peer, ok := matchAgentSSHPeer(store, a[dest])
	if !ok {
		return fmt.Errorf("no single paired device is called %q (see covey ssh-names)", trimCoveyHost(a[dest]))
	}
	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		return errors.New("OpenSSH client (ssh) is not installed")
	}
	if err = os.MkdirAll(filepath.Dir(coveyKnownHosts(state)), 0o700); err != nil {
		return err
	}
	cli := coveyCLIForSSH(state)
	args := []string{"ssh",
		"-o", "ProxyCommand=" + agentSSHProxyCommand(cli, state, peer.ID),
		"-o", "HostKeyAlias=db." + peer.ID,
		"-o", "UserKnownHostsFile=" + sshConfigQuote(coveyKnownHosts(state), true),
		"-o", "StrictHostKeyChecking=accept-new",
	}
	args = append(args, a[1:]...)
	return syscall.Exec(sshBin, args, os.Environ())
}

// savedLANContext is the network the app selected for direct LAN (state/network.json), which
// the app passes as --interface and --lan-cidr; empty when none is saved.
func savedLANContext(state string) (string, string) {
	data, err := os.ReadFile(filepath.Join(state, "network.json"))
	if err != nil {
		if l, ok := readLiveLAN(state); ok {
			return l.Interface, l.CIDR
		}
		return "", ""
	}
	var network struct {
		Interface string `json:"interface"`
		CIDR      string `json:"cidr"`
	}
	if json.Unmarshal(data, &network) != nil || network.Interface == "" || network.CIDR == "" {
		if l, ok := readLiveLAN(state); ok {
			return l.Interface, l.CIDR
		}
		return "", ""
	}
	return currentLAN(state, network.Interface, network.CIDR)
}
