// Covey-held sign-ins for Claude Code and Codex: each account keeps only its credentials in STATE/agentchat/signins/<agent>/<name>, while instructions, MCP servers, skills, settings, memories and history stay shared by every sign-in on the device; aisw profiles are imported once, and `covey-core chat use` picks the account terminals run.
package agentchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// signinAgents are the agents whose sign-ins Covey keeps in its own folders (Antigravity's
// live in private keyrings, agykeyring.go).
var signinAgents = []string{"claude", "codex", "qwen"}

func (m *Manager) home() string { return envValue(m.Launcher.environ(), "HOME") }

func (m *Manager) signinDir(provider, name string) string {
	return filepath.Join(m.State, "agentchat", "signins", loginFamily(provider), name)
}

// signinCredential is the file in a sign-in's folder that holds its credentials.
func signinCredential(provider string) string {
	if loginFamily(provider) == "claude" {
		return ".credentials.json"
	}
	return "auth.json"
}

// coveySignins lists the sign-ins Covey holds for provider.
func (m *Manager) coveySignins(provider string) []string {
	if provider == "agy" {
		return m.coveyAgyAccounts()
	}
	if !slices.Contains(signinAgents, loginFamily(provider)) {
		return nil
	}
	entries, _ := os.ReadDir(filepath.Join(m.State, "agentchat", "signins", loginFamily(provider)))
	var out []string
	for _, e := range entries {
		if e.IsDir() && loginNameRE.MatchString(e.Name()) && m.isCoveySignin(provider, e.Name()) {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

func (m *Manager) isCoveySignin(provider, name string) bool {
	if name == "" {
		return false
	}
	if provider == "agy" {
		return m.isCoveyAgy(name)
	}
	if !slices.Contains(signinAgents, loginFamily(provider)) || !loginNameRE.MatchString(name) {
		return false
	}
	dir := m.signinDir(provider, name)
	files := []string{signinCredential(provider), parkedSignin}
	if loginFamily(provider) == "qwen" {
		files = []string{qwenOAuthFile, qwenSubscriptionFile, parkedSignin}
	}
	for _, file := range files {
		if st, err := os.Stat(filepath.Join(dir, file)); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
			return true
		}
	}
	return false
}

// sharedCodexHome is the device's own Codex folder, which every Codex sign-in shares.
func (m *Manager) sharedCodexHome() string { return filepath.Join(m.home(), ".codex") }

// signinEnv is the environment that runs provider as one of Covey's sign-ins. Only the
// credentials move: Claude Code keeps reading ~/.claude and ~/.claude.json (CLAUDE.md, MCP
// servers, settings, memories, transcripts), and Codex keeps ~/.codex through links and
// CODEX_SQLITE_HOME. HOME never changes, so CLI tools and agent credentials stay shared.
func (m *Manager) signinEnv(provider, name string) (map[string]string, error) {
	if !m.isCoveySignin(provider, name) {
		return nil, fmt.Errorf("%w: %s sign-in %q is not signed in", ErrBadRequest, loginFamily(provider), name)
	}
	if err := m.checkNotLent(provider, name); err != nil {
		return nil, err
	}
	dir := m.signinDir(provider, name)
	switch loginFamily(provider) {
	case "claude":
		return map[string]string{"CLAUDE_SECURESTORAGE_CONFIG_DIR": dir}, nil
	case "codex":
		shared := m.sharedCodexHome()
		if err := linkShared(shared, dir); err != nil {
			return nil, fmt.Errorf("could not share %s with Codex sign-in %q: %w", shared, name, err)
		}
		return map[string]string{"CODEX_HOME": dir, "CODEX_SQLITE_HOME": shared}, nil
	case "qwen":
		if file := qwenLoanFile(dir); file != "" {
			_ = m.initializeQwenLoan(dir, file)
		}
		return map[string]string{"QWEN_HOME": dir}, nil
	}
	return nil, fmt.Errorf("%w: Covey holds no sign-ins for %s", ErrBadRequest, provider)
}

// codexPrivate are the CODEX_HOME entries each sign-in keeps for itself: its credentials,
// their locks and per-process scratch. SQLite files stay in the shared folder through
// CODEX_SQLITE_HOME (a linked database would get a second write-ahead log).
func codexPrivate(name string) bool {
	switch name {
	case "auth.json", "auth.json.lock", "auth.lock", "log", "tmp", ".tmp", "ipc",
		"app-server-control", "app-server-daemon", ".sqlite-maintenance.lock":
		return true
	}
	for _, s := range []string{".sqlite", ".sqlite-wal", ".sqlite-shm", ".sqlite-journal", ".covey-tmp", ".tmp"} {
		if strings.HasSuffix(name, s) {
			return true
		}
	}
	return false
}

// linkShared links every shared entry of the device's Codex folder into a sign-in's folder.
// A file Codex rewrote in place of its link (config.toml after a project is trusted) is newer
// than the shared copy: it is copied back first, so the change reaches every sign-in.
func linkShared(shared, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(shared, 0o700); err != nil {
		return err
	}
	for _, name := range []string{"AGENTS.md", "config.toml", "sessions", "skills"} {
		// Created now, so a sign-in that writes them first writes the shared copy.
		path := filepath.Join(shared, name)
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			if name == "sessions" || name == "skills" {
				_ = os.Mkdir(path, 0o700)
			} else if name == "config.toml" {
				_ = os.WriteFile(path, nil, 0o600)
			}
		}
	}
	entries, err := os.ReadDir(shared)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if codexPrivate(name) {
			continue
		}
		src, dst := filepath.Join(shared, name), filepath.Join(dir, name)
		st, err := os.Lstat(dst)
		switch {
		case err == nil && st.Mode()&os.ModeSymlink != 0:
			if t, _ := os.Readlink(dst); t == src {
				continue
			}
			_ = os.Remove(dst)
		case err == nil && st.Mode().IsRegular() && e.Type().IsRegular():
			if sst, err := os.Stat(src); err == nil && st.ModTime().After(sst.ModTime()) {
				if err := copyFileAtomic(dst, src); err != nil {
					return err
				}
			}
			_ = os.Remove(dst)
		case err == nil:
			continue // a folder Codex made before the shared one existed: leave it
		case !errors.Is(err, os.ErrNotExist):
			return err
		}
		if err := os.Symlink(src, dst); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return nil
}

func copyFileAtomic(from, to string) error {
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o600)
	if st, err := os.Stat(to); err == nil {
		mode = st.Mode().Perm()
	}
	tmp := to + ".covey-tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, to)
}

// RemoveSignin forgets a sign-in Covey holds (its folder or its Antigravity keyring).
func (m *Manager) RemoveSignin(provider, name string) error {
	if provider == "agy" {
		return m.RemoveAgyAccount(name)
	}
	if !m.isCoveySignin(provider, name) {
		return fmt.Errorf("%w: %q is not a %s sign-in Covey holds", ErrBadRequest, name, provider)
	}
	m.mu.Lock()
	for _, s := range m.sessions {
		info := s.Info()
		if info.Live && loginFamily(info.Provider) == loginFamily(provider) && info.Account == name {
			m.mu.Unlock()
			return fmt.Errorf("%w: a chat is running on %q; stop it first", ErrBadRequest, name)
		}
	}
	m.mu.Unlock()
	dir := m.signinDir(provider, name)
	m.lendMu.Lock()
	lease := m.leases()[leaseKey(provider, name)]
	if lease.active() || m.signinRuns[dir] > 0 {
		m.lendMu.Unlock()
		return fmt.Errorf("%w: %q is lent or in use", ErrBusy, name)
	}
	err := os.RemoveAll(dir)
	m.lendMu.Unlock()
	if err != nil {
		return err
	}
	if t := m.terminalChoice(); t[loginFamily(provider)] == name {
		_ = m.UseInTerminal(provider, "")
	}
	return nil
}

// ---- the account terminals use ----

func (m *Manager) terminalFile() string { return filepath.Join(m.State, "agentchat", "terminal.json") }

// terminalChoice is the sign-in each agent's terminal runs (agent → name; missing is the default).
func (m *Manager) terminalChoice() map[string]string {
	t := map[string]string{}
	readJSON(m.terminalFile(), &t)
	return t
}

// UseInTerminal makes name the sign-in new terminals run for provider ("" is the agent's own
// default). Claude Code and Codex follow environment drop-ins; Antigravity's sign-in is copied
// into the desktop keyring, which needs no Antigravity process running.
func (m *Manager) UseInTerminal(provider, name string) error {
	fam := loginFamily(provider)
	m.borrowActionMu.Lock()
	defer m.borrowActionMu.Unlock()
	if b := m.heldBorrow(fam, name); b != nil {
		if _, err := m.heldBorrowEnv(*b); err != nil {
			return err
		}
	} else if name != "" && !m.isCoveySignin(fam, name) {
		return fmt.Errorf("%w: %s has no Covey sign-in %q", ErrBadRequest, fam, name)
	}
	if err := m.checkNotLent(fam, name); err != nil {
		return err
	}
	if fam == "agy" {
		if name == "" {
			return fmt.Errorf("%w: Antigravity's default is whichever account the desktop keyring holds; pick one", ErrBadRequest)
		}
		if err := m.agyToDesktop(name); err != nil {
			return err
		}
	}
	t := m.terminalChoice()
	if name == "" {
		delete(t, fam)
	} else {
		t[fam] = name
	}
	writeJSON(m.terminalFile(), t)
	return m.writeTerminalEnv(t)
}

// terminalEnv is what new shells export for the chosen sign-ins.
func (m *Manager) terminalEnv(t map[string]string) []string {
	var env []string
	for _, fam := range signinAgents {
		name := t[fam]
		if name == "" || m.lentTo(fam, name) != "" {
			continue
		}
		var e map[string]string
		var err error
		if b := m.heldBorrow(fam, name); b != nil {
			e, err = m.heldBorrowEnv(*b)
		} else {
			e, err = m.signinEnv(fam, name)
		}
		if err != nil {
			continue
		}
		keys := make([]string, 0, len(e))
		for k := range e {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			env = append(env, k+"="+e[k])
		}
	}
	return env
}

const signinHeader = "Written by Covey: the agent sign-ins new terminals use (Agents → Accounts, or `covey-core chat use`). Delete to undo."

// writeTerminalEnv writes the shell drop-ins (removed when every agent uses its default).
func (m *Manager) writeTerminalEnv(t map[string]string) error {
	env := m.terminalEnv(t)
	home := m.home()
	files := map[string]func([]string) string{}
	if runtime.GOOS == "android" {
		prefix := envValue(m.Launcher.environ(), "PREFIX")
		if prefix == "" {
			prefix = "/data/data/com.termux/files/usr"
		}
		files[filepath.Join(prefix, "etc/profile.d/covey-signins.sh")] = shExports
		files[filepath.Join(prefix, "etc/fish/conf.d/covey-signins.fish")] = fishSets
	} else {
		files[filepath.Join(home, ".config/environment.d/61-covey-signins.conf")] = envConf
		files[filepath.Join(home, ".config/fish/conf.d/covey-signins.fish")] = fishSets
		files[filepath.Join(home, ".config/covey/signins.sh")] = shExports
	}
	var errs []error
	for path, body := range files {
		if len(env) == 0 {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		if _, err := os.Stat(filepath.Dir(filepath.Dir(path))); err != nil {
			continue // no such shell here
		}
		if err := writeIfChanged(path, []byte(body(env))); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func envConf(env []string) string { return "# " + signinHeader + "\n" + strings.Join(env, "\n") + "\n" }

func shExports(env []string) string {
	var b strings.Builder
	b.WriteString("# " + signinHeader + "\n")
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		fmt.Fprintf(&b, "export %s=%s\n", k, shQuote(v))
	}
	return b.String()
}

func fishSets(env []string) string {
	var b strings.Builder
	b.WriteString("# " + signinHeader + "\n")
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		fmt.Fprintf(&b, "set -gx %s %s\n", k, shQuote(v))
	}
	return b.String()
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func writeIfChanged(path string, body []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, body) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".covey-tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// agyToDesktop copies an Antigravity sign-in into the desktop keyring (Secret Service), which
// is what agy in a terminal reads.
func (m *Manager) agyToDesktop(name string) error {
	m.lendMu.Lock()
	defer m.lendMu.Unlock()
	if m.leases()[leaseKey("agy", name)].active() {
		return fmt.Errorf("%w: return this Antigravity sign-in first", ErrBusy)
	}
	if busy := m.agyBusy(); busy != "" {
		return fmt.Errorf("%w: %s; stop them before switching the terminal's Antigravity account", ErrBadRequest, busy)
	}
	item, ok := m.agySecret(name)
	if !ok {
		return fmt.Errorf("%w: Antigravity account %q holds no sign-in", ErrBadRequest, name)
	}
	tool := m.Launcher.lookPath("secret-tool")
	if tool == "" {
		return fmt.Errorf("%w: switching the terminal's Antigravity account needs secret-tool (libsecret); Covey chats can still use %q", ErrBadRequest, name)
	}
	args := []string{"store", "--label=" + item.Label}
	keys := make([]string, 0, len(item.Attributes))
	for k := range item.Attributes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, k, item.Attributes[k])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Env = m.Launcher.environ()
	cmd.Stdin = bytes.NewReader(item.Value)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("secret-tool could not store the sign-in: %s", lastLines(strings.TrimSpace(string(out)), 2))
	}
	return nil
}

// agySecret is the sign-in item of an Antigravity account's private keyring.
func (m *Manager) agySecret(name string) (ssStored, bool) {
	raw, err := os.ReadFile(m.agyKeyringFile(name))
	if err != nil {
		return ssStored{}, false
	}
	return agyLoanItem(raw)
}

// ---- importing aisw ----

// AiswImport is what ImportAisw did.
type AiswImport struct {
	Imported []string `json:"imported,omitempty"` // agent/name
	Skipped  []string `json:"skipped,omitempty"`  // agent/name: reason
	Sessions int      `json:"sessions,omitempty"` // Codex transcripts copied into ~/.codex/sessions
	Terminal []string `json:"terminal,omitempty"` // agent=name, from aisw's active profiles
}

func (m *Manager) aiswDir() string { return filepath.Join(m.home(), ".aisw") }

// ImportAisw copies aisw's profiles into Covey's sign-ins without changing aisw: each Codex
// profile's auth.json (and its transcripts, into the shared ~/.codex/sessions, never
// overwriting), each Antigravity profile's keyring item, and aisw's active profiles as the
// terminal choice. A sign-in Covey already holds is kept.
func (m *Manager) ImportAisw() (AiswImport, error) {
	var r AiswImport
	marker := filepath.Join(m.State, "agentchat", "signins", "aisw-import.json")
	_, err := os.Stat(marker)
	first := err != nil
	root := filepath.Join(m.aiswDir(), "profiles")
	if _, err := os.Stat(root); err != nil {
		return r, fmt.Errorf("%w: no aisw profiles in %s", ErrBadRequest, root)
	}
	codex, _ := os.ReadDir(filepath.Join(root, "codex"))
	for _, e := range codex {
		name := e.Name()
		src := filepath.Join(root, "codex", name, "auth.json")
		if !e.IsDir() || !loginNameRE.MatchString(name) {
			continue
		}
		if st, err := os.Stat(src); err != nil || st.Size() == 0 {
			r.Skipped = append(r.Skipped, "codex/"+name+": not signed in")
			continue
		}
		n, err := copyMissing(filepath.Join(root, "codex", name, "sessions"), filepath.Join(m.sharedCodexHome(), "sessions"))
		r.Sessions += n
		if err != nil {
			r.Skipped = append(r.Skipped, "codex/"+name+" transcripts: "+err.Error())
		}
		if m.isCoveySignin("codex", name) {
			r.Skipped = append(r.Skipped, "codex/"+name+": Covey already holds it")
			continue
		}
		dir := m.signinDir("codex", name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return r, err
		}
		if err := copyNew(src, filepath.Join(dir, "auth.json")); err != nil {
			return r, err
		}
		r.Imported = append(r.Imported, "codex/"+name)
	}
	agy, _ := os.ReadDir(filepath.Join(root, "antigravity"))
	for _, e := range agy {
		name := e.Name()
		if !e.IsDir() || !loginNameRE.MatchString(name) {
			continue
		}
		dir := filepath.Join(root, "antigravity", name)
		if _, err := os.Stat(filepath.Join(dir, "keyring-secret.json")); err != nil {
			r.Skipped = append(r.Skipped, "agy/"+name+": not signed in")
			continue
		}
		if err := m.importAgySignin(name, dir); err != nil {
			r.Skipped = append(r.Skipped, "agy/"+name+": "+err.Error())
			continue
		}
		r.Imported = append(r.Imported, "agy/"+name)
	}
	var cfg struct {
		Active map[string]*string `json:"active"`
	}
	readJSON(filepath.Join(m.aiswDir(), "config.json"), &cfg)
	if first {
		t := m.terminalChoice()
		for tool, name := range cfg.Active {
			fam := map[string]string{"codex": "codex", "claude": "claude", "antigravity": "agy"}[tool]
			if fam == "" || name == nil || *name == "" || !m.isCoveySignin(fam, *name) {
				continue
			}
			if fam != "agy" { // the desktop keyring already holds aisw's active Antigravity account
				t[fam] = *name
			}
			r.Terminal = append(r.Terminal, fam+"="+*name)
		}
		writeJSON(m.terminalFile(), t)
		if err := m.writeTerminalEnv(t); err != nil {
			return r, err
		}
	}
	sort.Strings(r.Imported)
	writeJSON(marker,
		map[string]any{"at": time.Now().UTC().Format(time.RFC3339), "result": r})
	return r, nil
}

func (m *Manager) importAgySignin(name, dir string) error {
	m.lendMu.Lock()
	defer m.lendMu.Unlock()
	if m.leases()[leaseKey("agy", name)].active() {
		return ErrBusy
	}
	k := &agyKeyring{account: name, file: m.agyKeyringFile(name), items: map[dbus.ObjectPath]*ssStored{}}
	if err := os.MkdirAll(filepath.Dir(k.file), 0o700); err != nil {
		return err
	}
	return k.load(dir, false)
}

// importAiswOnce imports aisw's profiles the first time Covey starts with aisw installed.
func (m *Manager) importAiswOnce() {
	marker := filepath.Join(m.State, "agentchat", "signins", "aisw-import.json")
	if _, err := os.Stat(marker); err == nil {
		return
	}
	if _, err := os.Stat(filepath.Join(m.aiswDir(), "profiles")); err != nil {
		return
	}
	r, err := m.ImportAisw()
	line, _ := json.Marshal(map[string]any{"aisw_import": r, "error": fmt.Sprint(err)})
	fmt.Fprintln(os.Stderr, string(line))
}

// copyNew copies a private file to a path that must not exist yet.
func copyNew(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(to)
		return err
	}
	return out.Close()
}

// copyMissing copies the regular files under from into to, skipping names that exist, and
// counts what it copied. Links are not followed.
func copyMissing(from, to string) (int, error) {
	n := 0
	if _, err := os.Stat(from); err != nil {
		return 0, nil
	}
	err := filepath.WalkDir(from, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		dst := filepath.Join(to, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(dst, 0o700)
		case !d.Type().IsRegular():
			return nil
		}
		if err := copyNew(path, dst); err != nil {
			if errors.Is(err, os.ErrExist) {
				return nil
			}
			return err
		}
		n++
		return nil
	})
	return n, err
}
