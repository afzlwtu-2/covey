// Tests that the Agent Hub lists rules, memories, guides, sessions, MCP servers and credential names without reading any credential, warns about plaintext risks, and reads only hub Markdown files.
package agentchat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func hubHome(t *testing.T) (*Manager, string) {
	t.Helper()
	home := t.TempDir()
	write := func(rel, body string, mode os.FileMode) {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	write("AGENTS.md", "# Rules\n", 0o600)
	write("AGENTSMD/MEMORIES.md", "- a memory\n", 0o600)
	write("AGENTSMD/flutter.md", "# Flutter\n", 0o600)
	write("@TempAgentSessions/server-update/PROGRESS.md", "# Progress\n- Next step: verify the backup\n", 0o600)
	write("@TempAgentSessions/server-update/SESSION.md", "agent: claude\n", 0o600)
	write(".config/agent-secrets/ssh-creds/dev@192.0.2.14_2222", "SSH-PASSWORD-VALUE", 0o600)
	write(".config/agent-secrets/cloudflare/dns-api-token", "TOKEN-VALUE", 0o644)
	write(".config/agent-secrets/credentials.md.bak-1", "BACKUP-VALUE", 0o600)
	write(".config/agent-secrets/notes.md", "SECRET-NOTE", 0o600)
	write(".claude.json", `{"mcpServers":{"appwrite":{"command":"/home/x/.local/bin/mcp-appwrite","args":["--key","ARG-SECRET"],"env":{"K":"ENV-SECRET"}},"docs":{"type":"http","url":"https://docs.example.com/mcp?key=URL-SECRET"}}}`, 0o600)
	write(".codex/config.toml", "model = \"x\"\n[mcp_servers.appwrite]\ncommand = \"/usr/bin/mcp-appwrite\"\nargs = [\"ARG-SECRET\"]\n[mcp_servers.appwrite.env]\nK = \"ENV-SECRET\"\n", 0o600)
	m := NewManager(t.TempDir(), &Launcher{Env: func() []string { return []string{"HOME=" + home, "PATH=/usr/bin:/bin"} }})
	m.NoKeeper = true
	return m, home
}

func TestHubListsWithoutReadingCredentials(t *testing.T) {
	m, home := hubHome(t)
	h := m.Hub()
	if len(h.Rules) != 1 || len(h.Memories) != 1 || len(h.Guides) != 1 || h.Guides[0].Name != "flutter.md" {
		t.Fatalf("files: %+v", h)
	}
	if len(h.Sessions) != 1 || h.Sessions[0].Next != "verify the backup" || len(h.Sessions[0].Files) != 2 {
		t.Fatalf("sessions: %+v", h.Sessions)
	}
	b, _ := json.Marshal(h)
	for _, secret := range []string{"SSH-PASSWORD-VALUE", "TOKEN-VALUE", "BACKUP-VALUE", "SECRET-NOTE", "ARG-SECRET", "ENV-SECRET", "URL-SECRET"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("the hub index shows %s: %s", secret, b)
		}
	}
	var ssh *HubCredential
	for i, c := range h.Credentials {
		if c.Kind == "ssh" {
			ssh = &h.Credentials[i]
		}
	}
	if ssh == nil || ssh.User != "dev" || ssh.Host != "192.0.2.14" || ssh.Port != "2222" {
		t.Fatalf("ssh login: %+v", h.Credentials)
	}
	if len(h.Credentials) != 3 { // the .bak copy is a warning, not an entry
		t.Fatalf("credentials: %+v", h.Credentials)
	}
	warn := strings.Join(h.Warnings, "\n")
	if !strings.Contains(warn, "cloudflare/dns-api-token") || !strings.Contains(warn, "credentials.md.bak-1") {
		t.Fatalf("warnings: %v", h.Warnings)
	}
	if len(h.MCP) != 3 {
		t.Fatalf("mcp: %+v", h.MCP)
	}
	for _, s := range h.MCP {
		if s.Name == "appwrite" && s.Target != "mcp-appwrite" || s.Name == "docs" && (s.Kind != "http" || s.Target != "docs.example.com") {
			t.Fatalf("mcp entry: %+v", s)
		}
	}

	// Only hub Markdown files open; credentials do not, even as .md or through a link.
	if f, err := m.HubMarkdown(filepath.Join(home, "AGENTSMD", "flutter.md")); err != nil || f["text"] != "# Flutter\n" {
		t.Fatalf("guide: %v %v", f, err)
	}
	if _, err := m.HubMarkdown(filepath.Join(home, ".config", "agent-secrets", "notes.md")); err == nil {
		t.Fatal("a credential note opened through the hub")
	}
	link := filepath.Join(home, "AGENTSMD", "leak.md")
	if err := os.Symlink(filepath.Join(home, ".config", "agent-secrets", "notes.md"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := m.HubMarkdown(link); err == nil {
		t.Fatal("a link out of the hub opened")
	}
	if _, err := m.HubMarkdown(filepath.Join(home, "AGENTSMD", "..", ".claude.json")); err == nil {
		t.Fatal("a non-Markdown file opened")
	}
}

func TestMarkdownTextReadsOnlyMarkdown(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := MarkdownText(filepath.Join(dir, "a.txt")); err == nil {
		t.Fatal("read a .txt file")
	}
	big := strings.Repeat("y", mdMaxBytes+10)
	if err := os.WriteFile(filepath.Join(dir, "big.md"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := MarkdownText(filepath.Join(dir, "big.md"))
	if err != nil || f["truncated"] != true || len(f["text"].(string)) != mdMaxBytes {
		t.Fatalf("big file: %v", err)
	}
}
