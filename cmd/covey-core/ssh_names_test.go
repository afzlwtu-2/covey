package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"covey/internal/auth"
	"covey/internal/storage"
)

const (
	sshTestVivo = "fddaaa9d240b3ddda2e9ede82c26045d0df442ed52b6322fa7f447037436a105"
	sshTestPoco = "fbda8373cc63eb130424f3b28879afe278ac699e13eb8bd2c367fc3905898993"
)

func sshNamesStore(t *testing.T) *storage.Store {
	t.Helper()
	s, err := storage.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for id, name := range map[string]string{sshTestVivo: "V2427", sshTestPoco: "POCO X6 Pro"} {
		if _, err := s.DB.Exec(`INSERT INTO peers(id,name,status,expires) VALUES(?,?,?,0)`, id, name, "paired"); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestSSHNameLocalStandsInUntilDeviceSetsOne(t *testing.T) {
	s := sshNamesStore(t)
	if err := s.SetPeerSSHAlias(sshTestVivo, "Vivo-Phone"); err != nil {
		t.Fatal(err)
	}
	if p, ok := matchAgentSSHPeer(s, "termux@vivo-phone"); !ok || p.ID != sshTestVivo {
		t.Fatalf("local name should match before the device sets one: %v %+v", ok, p)
	}
	if err := s.RecordPeerSSHName(sshTestVivo, "termux-vivo"); err != nil {
		t.Fatal(err)
	}
	if _, ok := matchAgentSSHPeer(s, "vivo-phone"); ok {
		t.Fatal("the device's own name must supersede the local one")
	}
	for _, q := range []string{"termux-vivo", "termux-vivo.covey", "db.termux-vivo", "vivo-v50"} {
		if p, ok := matchAgentSSHPeer(s, q); !ok || p.ID != sshTestVivo {
			t.Fatalf("%s should reach the Vivo: %v %+v", q, ok, p)
		}
	}
	report, err := buildSSHNamesReport(s, &auth.Identity{ID: strings.Repeat("a", 64), Name: "ProBook"})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range report.Peers {
		if p.ID == sshTestVivo && (!p.Superseded || p.Source != "device" || p.SSHName != "termux-vivo") {
			t.Fatalf("unexpected Vivo entry %+v", p)
		}
	}
	if err := s.SetPeerSSHAlias(sshTestVivo, "Bad Name!"); err == nil {
		t.Fatal("invalid name accepted")
	}
}

func TestSSHNameConflicts(t *testing.T) {
	s := sshNamesStore(t)
	_ = s.RecordPeerSSHName(sshTestVivo, "termux")
	_ = s.SetPeerSSHAlias(sshTestPoco, "termux")
	if _, ok := matchAgentSSHPeer(s, "termux"); ok {
		t.Fatal("a name two devices use must not pick either")
	}
	if p, ok := matchAgentSSHPeer(s, "poco-x6-pro"); !ok || p.ID != sshTestPoco {
		t.Fatalf("automatic name should still work: %v %+v", ok, p)
	}
	_ = s.SetSelfSSHName("probook")
	report, err := buildSSHNamesReport(s, &auth.Identity{ID: strings.Repeat("a", 64), Name: "ProBook"})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Conflicts) != 1 || report.Conflicts[0].Name != "termux" || len(report.Conflicts[0].Owners) != 2 {
		t.Fatalf("conflicts = %+v", report.Conflicts)
	}
	for _, p := range report.Peers {
		for _, n := range p.Reachable {
			if n == "termux" {
				t.Fatalf("conflicted name kept for %s", p.ID)
			}
		}
	}
	// This device's own name colliding with a paired device is reported too.
	_ = s.SetPeerSSHAlias(sshTestPoco, "probook")
	report, _ = buildSSHNamesReport(s, &auth.Identity{ID: strings.Repeat("a", 64), Name: "ProBook"})
	found := false
	for _, c := range report.Conflicts {
		if c.Name == "probook" {
			found = true
		}
	}
	if !found {
		t.Fatalf("self conflict missing: %+v", report.Conflicts)
	}
}

func TestUserSSHConfigIncludeKeepsExistingConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".ssh", "config")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	original := "Host work\n    User me\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := setUserSSHInclude(true, "/state/ssh/covey_config"); err != nil || !changed {
		t.Fatalf("enable: %v %v", changed, err)
	}
	if changed, _ := setUserSSHInclude(true, "/state/ssh/covey_config"); changed {
		t.Fatal("second enable must not rewrite")
	}
	data, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(data), userSSHConfigBegin+"\nInclude \"/state/ssh/covey_config\"\n") || !strings.HasSuffix(string(data), original) {
		t.Fatalf("config = %q", data)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o644 {
		t.Fatalf("mode changed to %v", st.Mode())
	}
	if _, err := setUserSSHInclude(false, ""); err != nil {
		t.Fatal(err)
	}
	if data, _ = os.ReadFile(path); string(data) != original {
		t.Fatalf("disable left %q", data)
	}
}

func TestCoveySSHConfigRendersReachableNames(t *testing.T) {
	report := sshNamesReport{Peers: []sshNamesPeer{
		{ID: sshTestVivo, Name: "Vivo V50", Reachable: []string{"termux-vivo", "vivo-v50"}},
		{ID: sshTestPoco, Name: "POCO", Reachable: []string{}},
	}}
	cfg := coveySSHConfig(report, "/opt/covey 100%/covey-core", "/state")
	for _, want := range []string{
		"Host termux-vivo.covey vivo-v50.covey\n",
		`Match host termux-vivo,vivo-v50 exec "'/opt/covey 100%%/covey-core' --state '/state' ssh-name-unresolved %h"`,
		"HostKeyAlias db." + sshTestVivo,
		"ProxyCommand '/opt/covey 100%%/covey-core' --state '/state' agent-ssh-proxy " + sshTestVivo,
		// The Tailscale route checks the same key under the same alias.
		"Host termux-vivo vivo-v50\n    HostKeyAlias db." + sshTestVivo + "\n    UserKnownHostsFile \"/state/terminal/home/.ssh/known_hosts\"\n",
	} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("missing %q in\n%s", want, cfg)
		}
	}
	if strings.Contains(cfg, sshTestPoco) {
		t.Fatal("a device without usable names must not appear")
	}
}

// A device's key learned over mTLS replaces a key first accepted on trust, keeps the other
// entries, and is not rewritten when nothing changed.
func TestRecordPeerSSHHostKeyPinsKnownHosts(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	s, err := storage.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	file := coveyKnownHosts(state)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	const other = "github.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl\n"
	stale := sshHostAlias(sshTestPoco) + " ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIM6ImcRNrK8XtEk0go+4Vuu0QkgYh1GC6ex+vUshsjNq\n"
	if err := os.WriteFile(file, []byte(other+stale), 0o600); err != nil {
		t.Fatal(err)
	}
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIDjlf6Cm1hl/IdMVQmCVuN6NolJ/Xr49loy/qm8SthxA"
	recordPeerSSHHostKey(s, state, sshTestPoco, key)
	data, _ := os.ReadFile(file)
	want := other + sshHostAlias(sshTestPoco) + " " + key + "\n"
	if string(data) != want {
		t.Fatalf("known_hosts:\n%s\nwant:\n%s", data, want)
	}
	if s.PeerSSHHostKey(sshTestPoco) != key {
		t.Fatal("key not saved")
	}
	st, _ := os.Stat(file)
	recordPeerSSHHostKey(s, state, sshTestPoco, key)
	if st2, _ := os.Stat(file); !st2.ModTime().Equal(st.ModTime()) {
		t.Fatal("an unchanged key must not rewrite known_hosts")
	}
	recordPeerSSHHostKey(s, state, sshTestPoco, "not a key")
	if data2, _ := os.ReadFile(file); string(data2) != want {
		t.Fatal("an invalid key must be ignored")
	}
}

func TestSSHConfigIncludesOnlyThisState(t *testing.T) {
	mine := "/home/u/.local/share/covey/ssh/covey_config"
	cfg := []byte(userSSHConfigBegin + "\nInclude " + sshConfigQuote(mine, false) + "\n" + userSSHConfigEnd + "\n\nHost x\n")
	if !sshConfigIncludes(cfg, mine) {
		t.Fatal("the owner's state must be refreshed at agent start")
	}
	if sshConfigIncludes(cfg, "/tmp/e2e/ssh/covey_config") {
		t.Fatal("a scratch state must never take the owner's SSH names over")
	}
	if sshConfigIncludes([]byte("Include "+mine+"\n"), mine) {
		t.Fatal("only Covey's managed block counts")
	}
}
