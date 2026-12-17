// Package toolupdate keeps coding-agent CLIs (and Termux's packages) from updating themselves, shows which updates are available, installs them on unmetered networks, and lets a device take a newer installation from a paired device on the same LAN instead of downloading it.
package toolupdate

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Install kinds: how a tool got onto the device, which decides how it updates and whether a
// copy of its files works on another device.
const (
	KindNative     = "native"     // Claude Code's installer: ~/.local/share/claude/versions/<v>
	KindStandalone = "standalone" // Codex's or Qwen Code's own release folders
	KindBinary     = "binary"     // a single program file (agy)
	KindNPM        = "npm"        // npm install -g
	KindTermux     = "termux"     // a Termux package (apt)
	KindPackages   = "packages"   // the Termux package set itself
)

// Tool is one entry of the versioned registry of updatable tools.
type Tool struct {
	ID, Name string
	Bin      string // program on PATH
	NPM      string // npm package whose "latest" is the newest release
	// Changelog is a URL whose first version heading is the newest release (agy).
	Changelog string
	// Native is the release channel base of a native install (Claude Code's own updater reads
	// <Native>/latest, or /stable when the owner chose that channel); npm can lag behind it.
	Native string
	// Env stops the tool updating itself (exported in shells and given to chats).
	Env map[string]string
	// Settings stop it through its own configuration files.
	Settings []Setting
	// Stamps are files (relative to HOME) whose age the tool reads to decide whether to look
	// for an update; Covey dates them in the future so it never looks by itself. For tools
	// that ignore their own hold variable (Antigravity 1.5 downloaded 300 MB updates on
	// metered networks with AGY_CLI_DISABLE_AUTO_UPDATE=1 set).
	Stamps []string
	// Termux is the Termux package name when the tool can be one.
	Termux string
	// Android tools only (the Termux package set).
	AndroidOnly bool
}

// Setting is one key in a tool's configuration file, relative to HOME.
type Setting struct {
	File  string   // e.g. .claude/settings.json; .toml files take a top-level key
	Key   []string // JSON path, or the TOML key
	Value any
}

// RegistryVersion changes when entries change meaning (status files and peer offers carry it).
const RegistryVersion = 1

// Tools is the registry.
var Tools = []Tool{
	{
		ID: "claude", Name: "Claude Code", Bin: "claude", NPM: "@anthropic-ai/claude-code",
		Native:   "https://storage.googleapis.com/claude-code-dist-86c565f3-f756-42ad-8dfa-d59b1c096819/claude-code-releases",
		Env:      map[string]string{"DISABLE_AUTOUPDATER": "1"},
		Settings: []Setting{{File: ".claude/settings.json", Key: []string{"env", "DISABLE_AUTOUPDATER"}, Value: "1"}},
	},
	{
		ID: "codex", Name: "Codex", Bin: "codex", NPM: "@openai/codex", Termux: "codex",
		Settings: []Setting{
			{File: ".codex/config.toml", Key: []string{"check_for_update_on_startup"}, Value: false},
			// aisw profiles on devices that still have aisw (Covey's own sign-ins link ~/.codex/config.toml).
			{File: ".aisw/profiles/codex/*/config.toml", Key: []string{"check_for_update_on_startup"}, Value: false},
		},
	},
	{
		ID: "agy", Name: "Antigravity", Bin: "agy",
		Changelog: "https://raw.githubusercontent.com/google-antigravity/antigravity-cli/refs/heads/main/CHANGELOG.md",
		Env:       map[string]string{"AGY_CLI_DISABLE_AUTO_UPDATE": "1"},
		// agy skips its updater while this file is under 15 minutes old.
		Stamps: []string{".gemini/antigravity-cli/last_check.timestamp"},
	},
	{
		ID: "qwen", Name: "Qwen Code", Bin: "qwen", NPM: "@qwen-code/qwen-code",
		Settings: []Setting{{File: ".qwen/settings.json", Key: []string{"general", "enableAutoUpdate"}, Value: false}},
	},
	{
		ID: "gemini", Name: "Gemini CLI", Bin: "gemini", NPM: "@google/gemini-cli",
		Settings: []Setting{{File: ".gemini/settings.json", Key: []string{"general", "disableAutoUpdate"}, Value: true}},
	},
	{
		ID: "opencode", Name: "OpenCode", Bin: "opencode", NPM: "opencode-ai",
		Settings: []Setting{{File: ".config/opencode/opencode.json", Key: []string{"autoupdate"}, Value: false}},
	},
	{ID: "termux", Name: "Termux packages", AndroidOnly: true},
}

// toolByID finds a registry entry.
func toolByID(id string) (Tool, bool) {
	for _, t := range Tools {
		if t.ID == id {
			return t, true
		}
	}
	return Tool{}, false
}

// kindOf tells how a tool was installed from where its program resolves.
func kindOf(t Tool, resolved, home, prefix string, termuxOwned bool) string {
	switch {
	case termuxOwned:
		return KindTermux
	case strings.Contains(resolved, "/node_modules/"):
		return KindNPM
	case t.ID == "claude" && strings.HasPrefix(resolved, filepath.Join(home, ".local/share/claude/versions")+"/"):
		return KindNative
	case t.ID == "codex" && strings.HasPrefix(resolved, filepath.Join(home, ".codex/packages/standalone/releases")+"/"):
		return KindStandalone
	case t.ID == "qwen" && strings.HasPrefix(resolved, filepath.Join(home, ".local/bin")+"/"):
		return KindStandalone // a wrapper around ~/.local/lib/qwen-code
	case prefix != "" && strings.HasPrefix(resolved, prefix+"/"):
		return KindTermux
	}
	return KindBinary
}

// updateCommands installs the newest release the way the tool was installed.
func updateCommands(t Tool, kind string) [][]string {
	switch kind {
	case KindNPM:
		return [][]string{{"npm", "install", "-g", t.NPM + "@latest"}}
	case KindTermux:
		pkg := t.Termux
		if pkg == "" {
			pkg = t.Bin
		}
		return [][]string{{"apt-get", "install", "-y", "--only-upgrade", "-o", "Dpkg::Options::=--force-confold", pkg}}
	}
	switch t.ID {
	case "claude", "codex", "agy", "qwen":
		return [][]string{{t.Bin, "update"}}
	case "opencode":
		return [][]string{{t.Bin, "upgrade"}}
	}
	return nil
}

// shareable kinds are copied between devices of the same system and architecture as files.
func shareable(kind string) bool {
	return kind == KindNative || kind == KindStandalone || kind == KindBinary
}

// peerable kinds can come from a paired device: installations as files, Termux packages as
// the package files the other device kept.
func peerable(kind string) bool { return shareable(kind) || kind == KindTermux || kind == KindPackages }

// footprint lists the files that make up an installation (absolute paths), for sharing.
func footprint(t Tool, kind, resolved, home string) []string {
	bin := filepath.Join(home, ".local/bin", t.Bin)
	switch {
	case kind == KindNative:
		return []string{resolved, bin}
	case kind == KindStandalone && t.ID == "codex":
		release := filepath.Dir(filepath.Dir(resolved)) // releases/<v>/bin/codex
		return []string{release, filepath.Join(filepath.Dir(filepath.Dir(release)), "current"), bin}
	case kind == KindStandalone && t.ID == "qwen":
		return []string{filepath.Join(home, ".local/lib/qwen-code"), bin}
	case kind == KindBinary:
		return []string{resolved}
	}
	return nil
}

var versionRE = regexp.MustCompile(`\d+\.\d+(?:\.\d+)*(?:-[0-9A-Za-z.]+)?`)

// parseVersion finds a version in a program's --version output ("2.1.345 (Claude Code)",
// "codex-cli 0.172.0").
func parseVersion(out string) string {
	// A line that is only a version wins over log lines printed before it (agy on Android logs a
	// timestamp first), then a version with three parts, then any.
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "v")
		if line != "" && versionRE.FindString(line) == line {
			return line
		}
	}
	if m := fullVersionRE.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return versionRE.FindString(out)
}

var fullVersionRE = regexp.MustCompile(`(?:^|[^\d.:])(\d+\.\d+\.\d+(?:-[0-9A-Za-z.]+)?)`)

// newer reports whether version a is newer than b. Numbers compare numerically, a release is
// newer than its pre-releases, and anything beats an unknown version.
func newer(a, b string) bool {
	if a == "" {
		return false
	}
	if b == "" {
		return true
	}
	an, ap, _ := strings.Cut(a, "-")
	bn, bp, _ := strings.Cut(b, "-")
	as, bs := strings.Split(an, "."), strings.Split(bn, ".")
	for i := range max(len(as), len(bs)) {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			return x > y
		}
	}
	switch {
	case ap == "" && bp != "":
		return true
	case ap != "" && bp == "":
		return false
	}
	return ap > bp
}

// claudeVersionRef finds the version file a wrapper script runs (on Android, Claude's glibc
// build runs through Termux's glibc loader from a small script in ~/.local/bin).
var claudeVersionRef = regexp.MustCompile(`/\.local/share/claude/versions/(\d+\.\d+\.\d+[0-9A-Za-z.\-]*)`)

// claudeWrapper returns the version file a small wrapper script at path runs, or "".
func claudeWrapper(path, home string) string {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 16<<10 {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil || !strings.HasPrefix(string(b), "#!") {
		return ""
	}
	m := claudeVersionRef.FindStringSubmatch(string(b))
	if m == nil {
		return ""
	}
	return filepath.Join(home, ".local/share/claude/versions", m[1])
}
