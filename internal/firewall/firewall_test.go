package firewall

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// shim writes an executable that records its arguments and answers canned output.
func shim(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/bash\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func runScript(t *testing.T, dir, action string) string {
	t.Helper()
	cmd := exec.Command("/bin/bash", "-c", script, "bash", action, "8731")
	cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "LOG=" + filepath.Join(dir, "log")}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return string(out)
}

func logOf(t *testing.T, dir string) string {
	b, _ := os.ReadFile(filepath.Join(dir, "log"))
	return string(b)
}

func TestOpensUFWForEverySource(t *testing.T) {
	dir := t.TempDir()
	shim(t, dir, "ufw", `echo "ufw $*" >> "$LOG"; [ "$1" = status ] && echo "Status: active"; exit 0`)
	out := runScript(t, dir, "open")
	if !strings.Contains(out, "ufw: opened 8731/tcp") {
		t.Fatalf("output %q", out)
	}
	// No "from", "in on" or subnet: any address, any interface.
	if !strings.Contains(logOf(t, dir), "ufw allow 8731/tcp comment Covey agent") ||
		strings.Contains(logOf(t, dir), " from ") || strings.Contains(logOf(t, dir), " in on ") {
		t.Fatalf("log %q", logOf(t, dir))
	}
}

func TestInactiveFirewallsAreLeftAlone(t *testing.T) {
	dir := t.TempDir()
	shim(t, dir, "ufw", `echo "ufw $*" >> "$LOG"; [ "$1" = status ] && echo "Status: inactive"; exit 0`)
	out := runScript(t, dir, "open")
	if !strings.Contains(out, "none:") || strings.Contains(logOf(t, dir), "allow") {
		t.Fatalf("output %q log %q", out, logOf(t, dir))
	}
}

func TestOpensFirewalldInDefaultAndActiveZones(t *testing.T) {
	dir := t.TempDir()
	shim(t, dir, "firewall-cmd", `echo "fc $*" >> "$LOG"
case "$1" in --state) echo running;; --get-default-zone) echo public;; --get-active-zones) printf 'home\n  interfaces: wlan0\n';; esac; exit 0`)
	out := runScript(t, dir, "open")
	if !strings.Contains(out, "firewalld: open 8731/tcp") {
		t.Fatalf("output %q", out)
	}
	for _, want := range []string{"--permanent --zone=public --add-port=8731/tcp", "--permanent --zone=home --add-port=8731/tcp", "--reload"} {
		if !strings.Contains(logOf(t, dir), want) {
			t.Fatalf("missing %q in %q", want, logOf(t, dir))
		}
	}
}

func TestInsertsIPTablesRuleOnceWhenInputDrops(t *testing.T) {
	dir := t.TempDir()
	// -C fails until the rule was inserted (a marker file), so a second run adds nothing.
	shim(t, dir, "iptables", `echo "ipt $*" >> "$LOG"
case "$1" in
-S) echo "-P INPUT DROP";;
-C) [ -e "$(dirname "$LOG")/added" ] || exit 1;;
-I) touch "$(dirname "$LOG")/added";;
esac; exit 0`)
	runScript(t, dir, "open")
	runScript(t, dir, "open")
	if n := strings.Count(logOf(t, dir), "ipt -I INPUT 1 -p tcp --dport 8731"); n != 1 {
		t.Fatalf("inserted %d times: %q", n, logOf(t, dir))
	}
}

func TestManualCommandFollowsTheActiveFirewall(t *testing.T) {
	if got := ManualCommand([]string{"firewalld"}, 8731); !strings.Contains(got, "firewall-cmd") {
		t.Fatal(got)
	}
	if got := ManualCommand([]string{"ufw"}, 8731); !strings.Contains(got, "ufw allow 8731/tcp") {
		t.Fatal(got)
	}
}
