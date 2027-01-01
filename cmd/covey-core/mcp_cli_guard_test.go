//go:build !slim

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestCLIGuard(t *testing.T) {
	for _, line := range []string{
		"install vaults", "install someone/plugin", "remove vaults", "install", "packages-pull PEER linux-x86_64-files",
		"modules enable files", "modules disable agents", "modules restore", "modules bootstrap",
		"packages install /tmp/x.coveypack", "packages rollback x", "packages remove x", "packages ensure tailnet", "packages export x /tmp",
		"repo add https://example.com/public", "repo on x", "repo off x", "repo remove x",
		"preset apply -", "preset apply --packages /tmp -", "preset make", "preset show Work", "preset save Work -", "preset remove Work",
		"app-update install --dir /tmp", "agent-service restart", "agent-service stop", "agent-service start", "agent-service ensure", "server-addons PEER on files", "server-addons PEER off files", "run notes config get", "run notes config set",
		"self-install", "identity", "pair x", "revoke x", "finish x", "relay-pair", "tailnet-pair x", "relay-serve", "push-gateway",
		"action-approve PEER ring ID", "guest-terminal-approve x",
	} {
		if cliGuard(strings.Fields(line)) == nil {
			t.Errorf("agents may run `covey %s`", line)
		}
	}
	for _, line := range []string{
		"app-update check", "agent-service", "agent-service status", "modules", "modules list", "packages list", "repo", "repo list", "repo look https://example.com/public", "preset list",
		"store", "store --refresh notes", "links", "server-addons", "server-addons retry", "server-addons PEER", "run notes list",
		"packages-offered PEER", "action-inbox PEER", "guest-list", "vault list", "peers",
	} {
		if err := cliGuard(strings.Fields(line)); err != nil {
			t.Errorf("agents cannot run `covey %s`: %v", line, err)
		}
	}
	if err := cliGuard([]string{"repo", "add", "x"}); !strings.Contains(err.Error(), "covey repo look") {
		t.Errorf("the refusal does not say what is allowed: %v", err)
	}
}

// Every command is either guarded or listed here, so a new one cannot reach agents unnoticed.
// Before adding a name: may an agent run it without asking the owner?
const cliOpen = `
access acl action action-inbox action-revoke adb-devices adb-forward-peer adb-reverse agent-actions
agent-ssh-match agent-ssh-proxy agent-ssh-run agents app-cache archive
browser-endpoint browser-profiles browser-stop browser-sync chat checksum commit-link connection
desktop desktop-access dev discover discover-ssh doctor ensure-termux-ssh feedback file-push file-remove fs
gpu-access group guest-close guest-list guest-open guest-pull guest-terminal guest-terminal-revoke
gui host-ssh link link-active link-caps link-details link-lease-watch link-local-commit
link-operation links linux-integrate list local-files local-terminal local-terminal-detached
media-serve metered mode monitor monitor-access monitor-peer move-local-no-replace netstats
network-policy network-process network-rule networks notify open operator packages-offered
peer-actions peer-caps peer-maintain peer-ssh peer-ssh-access peer-ssh-method peer-status peer-tags
peers port-forward prepare-link preview program-features project public-share publish-local pull
pull-tar relay relay-invitation relay-offer resolve restore-link ring roots run send-file
send-folder send-text server server-addons share-file-access share-files share-forget-text
share-inbox share-text-access speedtest ssh ssh-config ssh-hosts ssh-name ssh-name-unresolved
ssh-names ssh-probe ssh-run ssh-tab stat statusline store stream-serve stuck sync-control
sync-control-access sync-local sync-owner-stop sync-pairs sync-remote-access syncthing tailnet
tailnet-pair-match terminal-files terminal-open terminal-usage terminal-workspace termux-backup
termux-files-access termux-setup theme tray tsnet-match tsnet-proxy update-offer update-offers
update-pull vault version wireguard
`

func TestCLIGuardKnowsEveryCommand(t *testing.T) {
	known := map[string]bool{}
	for _, name := range strings.Fields(cliOpen) {
		if known[name] || cliDenied[name] || cliReads[name] != nil {
			t.Errorf("%s is listed twice", name)
		}
		known[name] = true
	}
	all := cliCommands(t)
	for _, name := range all {
		_, owners := cliReads[name]
		if !known[name] && !owners && !cliDenied[name] {
			t.Errorf("`covey %s` is new: decide in mcp_cli_guard.go whether agents may run it, or add it to cliOpen", name)
		}
	}
	for name := range known {
		if !slices.Contains(all, name) {
			t.Errorf("`covey %s` no longer exists: remove it from cliOpen", name)
		}
	}
}

// cliCommands finds the commands main.go compares a[0] with, and those that add-ons register.
func cliCommands(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	first := func(e ast.Expr) bool {
		x, ok := e.(*ast.IndexExpr)
		if !ok {
			return false
		}
		id, isID := x.X.(*ast.Ident)
		i, isLit := x.Index.(*ast.BasicLit)
		return isID && isLit && id.Name == "a" && i.Value == "0"
	}
	var out []string
	add := func(e ast.Expr) {
		if l, ok := e.(*ast.BasicLit); ok && l.Kind == token.STRING {
			name, _ := strconv.Unquote(l.Value)
			out = append(out, name)
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.BinaryExpr:
			if first(x.X) && (x.Op == token.EQL || x.Op == token.NEQ) {
				add(x.Y)
			}
		case *ast.SwitchStmt:
			if x.Tag != nil && first(x.Tag) {
				for _, c := range x.Body.List {
					for _, e := range c.(*ast.CaseClause).List {
						add(e)
					}
				}
			}
		}
		return true
	})
	if len(out) < 50 {
		t.Fatalf("found only %d commands in main.go", len(out))
	}
	for name := range earlyCommands {
		out = append(out, name)
	}
	for name := range storeCommands {
		out = append(out, name)
	}
	for name := range peerCommands {
		out = append(out, name)
	}
	for name := range remoteCommands {
		out = append(out, name)
	}
	for name := range programCommands {
		out = append(out, name)
	}
	slices.Sort(out)
	return slices.Compact(out)
}
