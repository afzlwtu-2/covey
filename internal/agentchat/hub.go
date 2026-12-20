// The Agent Hub's read-only index of what coding agents share on this device: the shared rules (AGENTS.md), memories and guides, temporary agent sessions, MCP servers registered with each agent and credential names (never their values), plus the Markdown reader the hub and chats use.
package agentchat

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"covey/internal/hubstore"
)

// HubFile is a Markdown file the hub shows.
type HubFile struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Updated int64  `json:"updated"` // Unix ms
}

// HubSession is a resumable agent session kept outside any project.
type HubSession struct {
	Slug    string    `json:"slug"`
	Path    string    `json:"path"`
	Updated int64     `json:"updated"`
	Next    string    `json:"next,omitempty"` // the "Next" line of its PROGRESS.md
	Files   []HubFile `json:"files"`
}

// HubMCP is one MCP server as an agent's own config registers it. Only its name, transport
// and the program's base name or the URL's host are shown: arguments and env may hold secrets.
type HubMCP struct {
	Agent  string `json:"agent"`
	Name   string `json:"name"`
	Kind   string `json:"kind"` // stdio or http
	Target string `json:"target,omitempty"`
}

// HubCredential names a stored credential; its value is never read.
type HubCredential struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"` // ssh, token, password, key, env, keystore, file
	Host    string `json:"host,omitempty"`
	User    string `json:"user,omitempty"`
	Port    string `json:"port,omitempty"`
	Updated int64  `json:"updated"`
}

// Hub is the device's hub index.
type Hub struct {
	Home        string          `json:"home"`
	Rules       []HubFile       `json:"rules"`
	Memories    []HubFile       `json:"memories"`
	Guides      []HubFile       `json:"guides"`
	Sessions    []HubSession    `json:"sessions"`
	MCP         []HubMCP        `json:"mcp"`
	Credentials []HubCredential `json:"credentials"`
	// SecretsDir is where the plaintext credentials live (shown, not opened).
	SecretsDir string `json:"secrets_dir,omitempty"`
	// Store is the encrypted credential store (secrets.go).
	Store          hubstore.Status `json:"store"`
	CanUnlockStore bool            `json:"can_unlock_store,omitempty"`
	Warnings       []string        `json:"warnings,omitempty"`
	// Migration is whether the rules moved into ~/.afzl-covey and each agent's rules link.
	Migration HubMigration `json:"migration"`
}

// hubPlaces are the folders and files the hub reads under home; the managed folder
// (~/.afzl-covey) is read first when it exists.
type hubPlaces struct {
	home, managed, rules, docs, sessions, secrets string
}

func (m *Manager) hubPlaces() hubPlaces {
	home := envValue(m.Launcher.environ(), "HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	h := hubPlaces{home: home, managed: filepath.Join(home, ".afzl-covey")}
	// The credential store alone lives there before the rest moves in (phase 3), so the
	// managed layout starts with its AGENTS.md.
	if _, err := os.Stat(filepath.Join(h.managed, "AGENTS.md")); err == nil {
		h.rules = filepath.Join(h.managed, "AGENTS.md")
		h.docs = h.managed
		h.sessions = filepath.Join(h.managed, "sessions")
	} else {
		h.managed = ""
		h.rules = filepath.Join(home, "AGENTS.md")
		h.docs = filepath.Join(home, "AGENTSMD")
		h.sessions = filepath.Join(home, "@TempAgentSessions")
	}
	for _, d := range []string{".config/agent-secrets", ".config/agents-secrets"} {
		if p := filepath.Join(home, d); isDir(p) {
			h.secrets = p
			break
		}
	}
	return h
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func hubFile(p string) (HubFile, bool) {
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return HubFile{}, false
	}
	return HubFile{Name: filepath.Base(p), Path: p, Size: st.Size(), Updated: st.ModTime().UnixMilli()}, true
}

func isMarkdown(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".md" || ext == ".markdown"
}

// mdFiles lists the Markdown files under dir, at most depth levels deep, newest first.
func mdFiles(dir string, depth int) []HubFile {
	var out []HubFile
	var walk func(d string, level int)
	walk = func(d string, level int) {
		entries, err := os.ReadDir(d)
		if err != nil {
			return
		}
		for _, e := range entries {
			p := filepath.Join(d, e.Name())
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			if isDir(p) {
				if level < depth {
					walk(p, level+1)
				}
				continue
			}
			if f, ok := hubFile(p); ok && isMarkdown(e.Name()) {
				out = append(out, f)
			}
		}
	}
	walk(dir, 1)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Hub reads the hub index. It reads Markdown file details, MCP server names and credential
// names only; no credential file is opened.
func (m *Manager) Hub() Hub {
	h := m.hubPlaces()
	hub := Hub{Home: h.home, Rules: []HubFile{}, Memories: []HubFile{}, Guides: []HubFile{},
		Sessions: []HubSession{}, MCP: []HubMCP{}, Credentials: []HubCredential{}}
	if f, ok := hubFile(h.rules); ok {
		hub.Rules = append(hub.Rules, f)
	}
	for _, f := range mdFiles(h.docs, 2) {
		switch {
		case h.managed != "" && (f.Path == h.rules || strings.HasPrefix(f.Path, h.sessions+string(filepath.Separator))):
			continue
		case strings.EqualFold(f.Name, "MEMORIES.md"):
			hub.Memories = append(hub.Memories, f)
		default:
			hub.Guides = append(hub.Guides, f)
		}
	}
	hub.Sessions = hubSessions(h.sessions)
	hub.MCP = hubMCP(h.home)
	if h.secrets != "" {
		hub.SecretsDir = h.secrets
		hub.Credentials, hub.Warnings = hubCredentials(h.secrets)
	}
	hub.Store = m.Secrets().Status()
	hub.Migration = m.hubMigration()
	return hub
}

func hubSessions(dir string) []HubSession {
	out := []HubSession{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if !isDir(p) || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		s := HubSession{Slug: e.Name(), Path: p, Files: mdFiles(p, 2)}
		for _, f := range s.Files {
			s.Updated = max(s.Updated, f.Updated)
			if strings.EqualFold(f.Name, "PROGRESS.md") && s.Next == "" {
				s.Next = progressNext(f.Path)
			}
		}
		if s.Updated == 0 {
			if st, err := os.Stat(p); err == nil {
				s.Updated = st.ModTime().UnixMilli()
			}
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated > out[j].Updated })
	return out
}

var nextLineRe = regexp.MustCompile(`(?i)^\**next(?: step)?\**\s*[:·-]?\**\s*(.*)$`)

// progressNext is the text of the first line of a PROGRESS.md that names the next step.
func progressNext(path string) string {
	b, err := readLimited(path, 64<<10)
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		t := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "-*#> "))
		if m := nextLineRe.FindStringSubmatch(t); m != nil && strings.TrimSpace(m[1]) != "" {
			t = strings.TrimSpace(m[1])
			if len(t) > 160 {
				t = t[:157] + "…"
			}
			return t
		}
	}
	return ""
}

func readLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

// hubMCP lists the MCP servers each agent's own config registers.
func hubMCP(home string) []HubMCP {
	out := []HubMCP{}
	type server struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		URL     string `json:"url"`
		HTTPURL string `json:"httpUrl"`
	}
	fromJSON := func(agent, path string) {
		b, err := readLimited(path, 32<<20)
		if err != nil {
			return
		}
		var cfg struct {
			Servers map[string]server `json:"mcpServers"`
		}
		if json.Unmarshal(b, &cfg) != nil {
			return
		}
		for name, s := range cfg.Servers {
			out = append(out, mcpEntry(agent, name, s.Type, s.Command, firstNonEmpty(s.URL, s.HTTPURL)))
		}
	}
	fromJSON("Claude Code", filepath.Join(home, ".claude.json"))
	fromJSON("Qwen Code", filepath.Join(home, ".qwen", "settings.json"))
	fromJSON("Gemini CLI", filepath.Join(home, ".gemini", "settings.json"))
	fromJSON("Antigravity", filepath.Join(home, ".gemini", "antigravity", "mcp_config.json"))
	// Codex: [mcp_servers.<name>] tables with command = "…" or url = "…".
	if b, err := readLimited(filepath.Join(home, ".codex", "config.toml"), 4<<20); err == nil {
		var name, command, address string
		flush := func() {
			if name != "" {
				out = append(out, mcpEntry("Codex", name, "", command, address))
			}
			name, command, address = "", "", ""
		}
		for _, l := range strings.Split(string(b), "\n") {
			t := strings.TrimSpace(l)
			if strings.HasPrefix(t, "[") {
				flush()
				inner := strings.Trim(t, "[] ")
				if rest, ok := strings.CutPrefix(inner, "mcp_servers."); ok && !strings.Contains(rest, ".") {
					name = strings.Trim(rest, `"`)
				}
				continue
			}
			if name == "" {
				continue
			}
			if k, v, ok := strings.Cut(t, "="); ok {
				v = strings.Trim(strings.TrimSpace(v), `"'`)
				switch strings.TrimSpace(k) {
				case "command":
					command = v
				case "url":
					address = v
				}
			}
		}
		flush()
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Agent < out[j].Agent
	})
	return out
}

func mcpEntry(agent, name, kind, command, address string) HubMCP {
	e := HubMCP{Agent: agent, Name: name, Kind: "stdio"}
	if address != "" || kind == "http" || kind == "sse" {
		e.Kind = "http"
		if u, err := url.Parse(address); err == nil {
			e.Target = u.Host
		}
	} else if command != "" {
		e.Target = filepath.Base(command)
	}
	return e
}

// hubCredentials names the credentials under dir without opening them, and warns about
// plaintext backups and files other users can read.
func hubCredentials(dir string) ([]HubCredential, []string) {
	out := []HubCredential{}
	var warn []string
	var walk func(d, rel string, level int)
	walk = func(d, rel string, level int) {
		entries, err := os.ReadDir(d)
		if err != nil {
			return
		}
		for _, e := range entries {
			name := e.Name()
			p := filepath.Join(d, name)
			r := filepath.ToSlash(filepath.Join(rel, name))
			st, err := os.Stat(p) // follows the store's symlinked folders
			if err != nil {
				continue
			}
			if st.IsDir() {
				if level < 3 {
					walk(p, r, level+1)
				}
				continue
			}
			if !st.Mode().IsRegular() || strings.EqualFold(name, "README.md") {
				continue
			}
			if st.Mode().Perm()&0o044 != 0 {
				warn = append(warn, "Readable by other users: "+r)
			}
			if strings.Contains(strings.ToLower(name), ".bak") {
				warn = append(warn, "Plaintext backup copy: "+r)
				continue
			}
			c := HubCredential{Name: r, Kind: credentialKind(rel, name), Updated: st.ModTime().UnixMilli()}
			if c.Kind == "ssh" {
				c.User, c.Host, c.Port = sshLoginName(name)
			}
			out = append(out, c)
		}
	}
	walk(dir, "", 1)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, warn
}

func credentialKind(rel, name string) string {
	low := strings.ToLower(name)
	switch {
	case strings.Contains(strings.ToLower(rel), "ssh"):
		return "ssh"
	case strings.HasSuffix(low, ".env") || strings.Contains(low, ".env."):
		return "env"
	case strings.HasSuffix(low, ".jks") || strings.HasSuffix(low, ".p12") || strings.HasSuffix(low, ".keystore") || strings.HasSuffix(low, ".properties"):
		return "keystore"
	case strings.Contains(low, "token"):
		return "token"
	case strings.Contains(low, "password") || strings.Contains(low, "passwd"):
		return "password"
	case strings.Contains(low, "key"):
		return "key"
	}
	return "file"
}

// sshLoginName splits a login file name "user@host" or "user@host_port".
func sshLoginName(name string) (user, host, port string) {
	user, host, ok := strings.Cut(name, "@")
	if !ok {
		return "", name, ""
	}
	if h, p, ok := strings.Cut(host, "_"); ok {
		host, port = h, p
	}
	return user, host, port
}

var errNotMarkdown = errors.New("only Markdown files (.md) open here")

// mdMaxBytes is how much of a Markdown file the reader sends.
const mdMaxBytes = 1 << 20

// MarkdownText reads a Markdown file: its text (up to 1 MiB) and whether it was cut short.
func MarkdownText(path string) (map[string]any, error) {
	if !isMarkdown(path) {
		return nil, errNotMarkdown
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, &fs.PathError{Op: "read", Path: path, Err: errors.New("not a file")}
	}
	b, err := readLimited(path, mdMaxBytes)
	if err != nil {
		return nil, err
	}
	return map[string]any{"path": path, "text": string(b), "truncated": st.Size() > mdMaxBytes,
		"updated": st.ModTime().UnixMilli()}, nil
}

// HubMarkdown reads a Markdown file the hub lists: the rules, a memories or guides file, or a
// session's notes. Other paths are refused, symlinks included.
func (m *Manager) HubMarkdown(path string) (map[string]any, error) {
	h := m.hubPlaces()
	real, err := filepath.EvalSymlinks(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	allowed := false
	for _, root := range []string{h.rules, h.docs, h.sessions} {
		if root == "" {
			continue
		}
		r, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		if real == r || strings.HasPrefix(real, r+string(filepath.Separator)) {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, errors.New("not a hub file")
	}
	return MarkdownText(real)
}

// SessionMarkdown reads a Markdown file a chat names, relative to its folder.
func (m *Manager) SessionMarkdown(id, path string) (map[string]any, error) {
	s, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(path, "~/") {
		path = filepath.Join(m.hubPlaces().home, path[2:])
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.Info().Cwd, path)
	}
	return MarkdownText(filepath.Clean(path))
}
