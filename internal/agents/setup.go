package agents

import (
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
	"strconv"
	"strings"
	"sync"
	"time"
)

// Per-device agent setup: whether this device hosts agents at all, which providers are on, and
// install jobs that put a provider in place when it is switched on (docs/AGENTS_ACP.md §Setup).
// Covey installs only into its own tools prefix (STATE/agents/tools) and, on Android, Covey's
// Termux; it never touches system package managers on computers.

// Settings is STATE/agents/settings.json.
type Settings struct {
	Enabled   *bool           `json:"enabled,omitempty"`
	Providers map[string]bool `json:"providers,omitempty"`
	// Launch is the command that runs a provider's command-line tool (claude, codex) instead
	// of the plain executable, such as the user's proxy or login wrapper.
	Launch map[string]string `json:"launch,omitempty"`
}

// InstallJob is the latest install attempt of one provider.
type InstallJob struct {
	State      string `json:"state"` // queued, running, done, failed
	Step       string `json:"step,omitempty"`
	Log        string `json:"log,omitempty"`
	Error      string `json:"error,omitempty"`
	StartedAt  string `json:"startedAt,omitempty"`
	FinishedAt string `json:"finishedAt,omitempty"`
}

// ProviderSetup is one provider row of GET setup.
type ProviderSetup struct {
	ID          string      `json:"id"`
	Label       string      `json:"label"`
	Enabled     bool        `json:"enabled"`
	Installed   bool        `json:"installed"`
	Installable bool        `json:"installable"`
	Note        string      `json:"note,omitempty"`
	Job         *InstallJob `json:"job,omitempty"`
	// LaunchTool names the command-line tool a launch command replaces ("" when the provider
	// has none). LaunchCommand is the one set; LaunchSuggestion is how this user's login shell
	// runs the tool when the shell wraps it (only for this device's own app).
	LaunchTool       string `json:"launchTool,omitempty"`
	LaunchCommand    string `json:"launchCommand,omitempty"`
	LaunchSuggestion string `json:"launchSuggestion,omitempty"`
	LaunchEditable   bool   `json:"launchEditable,omitempty"`
}

// Setup is GET/PUT setup.
type Setup struct {
	Enabled bool   `json:"enabled"`
	OS      string `json:"os"`
	// TerminalReady is false on Android until Covey's Termux base is installed; installs need it.
	TerminalReady bool            `json:"terminalReady"`
	Providers     []ProviderSetup `json:"providers"`
}

// SetupUpdate is the PUT setup body; absent fields are unchanged.
type SetupUpdate struct {
	Enabled   *bool           `json:"enabled"`
	Providers map[string]bool `json:"providers"`
	// Auto lets this device set itself up for its platform: it installs the agents it already
	// has a command-line tool for (Claude and Codex on a computer, Qwen on a phone). Agents the
	// user switched on or off themselves are left as they chose.
	Auto bool `json:"auto,omitempty"`
	// Launch sets (or, with "", clears) a provider's launch command. This device's app only.
	Launch map[string]string `json:"launch,omitempty"`
}

// InstallStep is one command of an install plan.
type InstallStep struct {
	Label string
	Argv  []string
	// Do runs a step in-process (downloads) instead of a command.
	Do func(ctx context.Context, log io.Writer) error `json:"-"`
}

const installTimeout = 20 * time.Minute

func (m *Manager) settingsPath() string {
	return filepath.Join(m.opts.StateDir, "agents", "settings.json")
}

// ToolsDir is Covey's npm prefix for agents it installs; its node_modules/.bin joins PATH.
func (m *Manager) ToolsDir() string { return filepath.Join(m.opts.StateDir, "agents", "tools") }

func (m *Manager) toolsBin() string { return filepath.Join(m.ToolsDir(), "node_modules", ".bin") }

func (m *Manager) loadSettings() Settings {
	m.setupMu.Lock()
	defer m.setupMu.Unlock()
	return m.loadSettingsLocked()
}

func (m *Manager) loadSettingsLocked() Settings {
	var s Settings
	if raw, err := os.ReadFile(m.settingsPath()); err == nil {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

func (m *Manager) saveSettingsLocked(s Settings) error {
	b, _ := json.MarshalIndent(s, "", "  ")
	p := m.settingsPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp := p + ".tmp." + newID()[:6]
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// SetUp reports whether the user has turned agents on in this device's Agents tab and
// picked at least one. Pairing alone never counts: a device that has not set up agents has
// nothing to be told about, so it receives no agent alerts.
func SetUp(stateDir string) bool {
	var s Settings
	raw, err := os.ReadFile(filepath.Join(stateDir, "agents", "settings.json"))
	if err != nil || json.Unmarshal(raw, &s) != nil {
		return false
	}
	if s.Enabled == nil || !*s.Enabled {
		return false
	}
	for _, on := range s.Providers {
		if on {
			return true
		}
	}
	return false
}

func (m *Manager) agentsEnabled(s Settings) bool {
	if s.Enabled != nil {
		return *s.Enabled
	}
	return m.opts.DefaultEnabled
}

// providerEnabled: an explicit switch wins; otherwise a provider is on when it is installed.
func providerEnabled(s Settings, id string, installed bool) bool {
	if v, ok := s.Providers[id]; ok {
		return v
	}
	return installed
}

// launchEnv is the agents' environment: the platform environment plus Covey's tools prefix, and
// the user's own Codex/Claude binaries for the ACP adapters (so they use the same version and
// sign-in as the user's terminal, and the phone uses Termux's native Codex).
func (m *Manager) launchEnv() []string {
	base := m.opts.Env()
	env := base
	if nb := m.nodeBin(); dirExists(nb) {
		// Covey's own Node comes first: it is the one that is new enough.
		env = setEnv(env, "PATH", nb+string(os.PathListSeparator)+envValue(env, "PATH"))
	}
	path := envValue(env, "PATH")
	if bin := m.toolsBin(); !strings.Contains(string(os.PathListSeparator)+path+string(os.PathListSeparator), string(os.PathListSeparator)+bin+string(os.PathListSeparator)) {
		if path == "" {
			path = bin
		} else {
			path += string(os.PathListSeparator) + bin
		}
		env = setEnv(env, "PATH", path)
	}
	if envValue(env, "CODEX_PATH") == "" {
		if p := lookPathIn("codex", base); p != "" {
			env = setEnv(env, "CODEX_PATH", p)
		}
	}
	if envValue(env, "CLAUDE_CODE_EXECUTABLE") == "" {
		if p := lookPathIn("claude", base); p != "" {
			env = setEnv(env, "CLAUDE_CODE_EXECUTABLE", p)
		}
	}
	// A launch command wins: it is how the user runs the tool (a proxy, gateway or wrapper).
	for id, command := range m.loadSettings().Launch {
		tool, ok := launchTools[id]
		if !ok || command == "" || !validLaunchCommand(command) {
			continue
		}
		if p, err := m.launchWrapper(id, command); err == nil {
			env = setEnv(env, tool.Env, p)
		}
	}
	return env
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func (m *Manager) goarch() string {
	if m.opts.GOARCH != "" {
		return m.opts.GOARCH
	}
	return runtime.GOARCH
}

func (m *Manager) goos() string {
	if m.opts.GOOS != "" {
		return m.opts.GOOS
	}
	return runtime.GOOS
}

func (m *Manager) terminalReady(env []string) bool {
	return m.goos() != "android" || lookPathIn("apt-get", env) != ""
}

// installPlan is the list of commands that installs p, or an error saying why Covey cannot.
func (m *Manager) installPlan(ctx context.Context, p Provider, env []string) ([]InstallStep, error) {
	android := m.goos() == "android"
	switch {
	case p.ID == "claude" && android:
		return nil, errors.New("Claude Code has no Android build yet")
	case p.Package == "" && android:
		return nil, fmt.Errorf("%s has no Android build", p.Label)
	case p.Package == "":
		return nil, fmt.Errorf("Covey cannot install %s: install it yourself and sign in once in a terminal", p.Label)
	}
	var steps []InstallStep
	if android {
		if !m.terminalReady(env) {
			return nil, errors.New("set up Covey's terminal (Termux) first")
		}
		var pkgs []string
		if lookPathIn("node", env) == "" || lookPathIn("npm", env) == "" {
			pkgs = append(pkgs, "nodejs-lts")
		}
		if p.ID == "codex" && lookPathIn("codex", env) == "" {
			pkgs = append(pkgs, "codex") // Termux builds Codex natively; codex-acp uses it via CODEX_PATH
		}
		if len(pkgs) > 0 {
			steps = append(steps,
				InstallStep{Label: "Update Termux package lists", Argv: []string{"apt-get", "update"}},
				InstallStep{Label: "Install " + strings.Join(pkgs, ", ") + " in Termux", Argv: append([]string{"apt-get", "install", "-y",
					"-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold"}, pkgs...)})
		}
	} else {
		missing := lookPathIn("node", env) == "" || lookPathIn("npm", env) == ""
		old := false
		if !missing {
			if v := m.nodeMajor(ctx, env); v > 0 && v < nodeMajorWanted {
				old = true
			}
		}
		if missing || old {
			if !m.canInstallNode() {
				return nil, fmt.Errorf("Node.js %d or newer is required, and Covey cannot fetch it on this system", nodeMajorWanted)
			}
			steps = append(steps, m.nodeStep())
		}
	}
	argv := []string{"npm", "install", "--prefix", m.ToolsDir(), "--no-fund", "--no-audit", "--loglevel=error", "--omit=dev"}
	if p.ID == "claude" && lookPathIn("claude", env) != "" {
		argv = append(argv, "--omit=optional") // use the installed Claude Code, not a second ~200 MB copy
	}
	steps = append(steps, InstallStep{Label: "Install " + p.Package, Argv: append(argv, p.Package+"@latest")})
	return steps, nil
}

func (m *Manager) nodeMajor(ctx context.Context, env []string) int {
	bin := lookPathIn("node", env)
	if bin == "" {
		return 0
	}
	v := strings.TrimPrefix(m.versions.version(ctx, bin, env), "v")
	major, _ := strconv.Atoi(strings.SplitN(v, ".", 2)[0])
	return major
}

func (m *Manager) installNote(ctx context.Context, p Provider, env []string, installed bool) (bool, string) {
	if installed {
		return true, ""
	}
	if _, err := m.installPlan(ctx, p, env); err != nil {
		// Termux not set up yet is fixable from the app; still installable.
		if m.goos() == "android" && !m.terminalReady(env) && (p.Package != "" && p.ID != "claude") {
			return true, "Covey sets up its terminal first"
		}
		return false, err.Error()
	}
	return true, ""
}

// Setup reports this device's agent setup.
func (m *Manager) Setup(ctx context.Context) Setup {
	env := m.launchEnv()
	s := m.loadSettings()
	out := Setup{Enabled: m.agentsEnabled(s), OS: m.goos(), TerminalReady: m.terminalReady(env), Providers: []ProviderSetup{}}
	for _, p := range m.opts.Providers {
		installed := lookPathIn(p.Command, env) != ""
		ps := ProviderSetup{ID: p.ID, Label: p.Label, Installed: installed, Enabled: providerEnabled(s, p.ID, installed)}
		ps.Installable, ps.Note = m.installNote(ctx, p, env, installed)
		if tool, ok := launchTools[p.ID]; ok {
			ps.LaunchTool, ps.LaunchCommand = tool.Command, s.Launch[p.ID]
			if isLocal(ctx) {
				ps.LaunchEditable = true
				if ps.LaunchCommand == "" {
					ps.LaunchSuggestion = m.shellLaunchCommand(ctx, tool.Command)
				}
			}
		}
		m.setupMu.Lock()
		if j, ok := m.jobs[p.ID]; ok {
			c := *j
			ps.Job = &c
		}
		m.setupMu.Unlock()
		out.Providers = append(out.Providers, ps)
	}
	return out
}

// UpdateSetup applies switches; switching on a provider that is not installed starts its install.
func (m *Manager) UpdateSetup(ctx context.Context, u SetupUpdate) (Setup, error) {
	for id := range u.Providers {
		if _, ok := m.provider(id); !ok {
			return Setup{}, errf(400, "unknown_provider", "unknown agent %q", id)
		}
	}
	if len(u.Launch) > 0 && !isLocal(ctx) {
		return Setup{}, errf(403, "launch_local_only", "a launch command can only be set on the device itself")
	}
	for id, command := range u.Launch {
		if _, ok := launchTools[id]; !ok {
			return Setup{}, errf(400, "unknown_provider", "%q has no launch command", id)
		}
		if !validLaunchCommand(strings.TrimSpace(command)) {
			return Setup{}, errf(400, "invalid_launch", "a launch command is one line of at most %d characters", maxLaunchCommand)
		}
	}
	env := m.launchEnv()
	var toInstall []Provider
	m.setupMu.Lock()
	s := m.loadSettingsLocked()
	if u.Enabled != nil {
		v := *u.Enabled
		s.Enabled = &v
	}
	if u.Auto {
		for _, id := range m.autoProviders(s, env) {
			if u.Providers == nil {
				u.Providers = map[string]bool{}
			}
			if _, set := u.Providers[id]; !set {
				u.Providers[id] = true
			}
		}
	}
	for id, command := range u.Launch {
		if command = strings.TrimSpace(command); command == "" {
			delete(s.Launch, id)
		} else {
			if s.Launch == nil {
				s.Launch = map[string]string{}
			}
			s.Launch[id] = command
		}
	}
	for id, on := range u.Providers {
		if s.Providers == nil {
			s.Providers = map[string]bool{}
		}
		s.Providers[id] = on
		p, _ := m.provider(id)
		if on && lookPathIn(p.Command, env) == "" {
			if j, ok := m.jobs[id]; !ok || (j.State != "queued" && j.State != "running") {
				toInstall = append(toInstall, p)
			}
		}
	}
	err := m.saveSettingsLocked(s)
	m.setupMu.Unlock()
	if err != nil {
		return Setup{}, err
	}
	for _, p := range toInstall {
		if err := m.StartInstall(ctx, p.ID); err != nil && !u.Auto {
			return m.Setup(ctx), err
		}
	}
	return m.Setup(ctx), nil
}

// StartInstall queues an install (or update) of a provider into Covey's prefix.
func (m *Manager) StartInstall(ctx context.Context, id string) error {
	p, ok := m.provider(id)
	if !ok {
		return errf(400, "unknown_provider", "unknown agent %q", id)
	}
	if m.closing.Load() {
		return errf(503, "shutting_down", "the agent host is stopping")
	}
	env := m.launchEnv()
	steps, err := m.installPlan(ctx, p, env)
	if err != nil {
		return errf(409, "not_installable", "%s", err.Error())
	}
	m.setupMu.Lock()
	if j, ok := m.jobs[id]; ok && (j.State == "queued" || j.State == "running") {
		m.setupMu.Unlock()
		return nil
	}
	m.jobs[id] = &InstallJob{State: "queued", Step: "Waiting for another install"}
	m.setupMu.Unlock()
	go m.runInstall(p, steps)
	return nil
}

func (m *Manager) setJob(id string, f func(*InstallJob)) {
	m.setupMu.Lock()
	defer m.setupMu.Unlock()
	if j, ok := m.jobs[id]; ok {
		f(j)
	}
}

// runInstall runs one plan; installs are serialized (apt and npm both hold locks).
func (m *Manager) runInstall(p Provider, steps []InstallStep) {
	m.installMu.Lock()
	defer m.installMu.Unlock()
	ctx, cancel := context.WithTimeout(m.ctx, installTimeout)
	defer cancel()
	m.setJob(p.ID, func(j *InstallJob) { j.State, j.StartedAt = "running", nowStamp() })
	log := &tailBuffer{max: 8 << 10}
	fail := func(msg string) {
		m.setJob(p.ID, func(j *InstallJob) {
			j.State, j.Error, j.Log, j.FinishedAt = "failed", msg, strings.TrimSpace(log.text()), nowStamp()
		})
	}
	if err := os.MkdirAll(m.ToolsDir(), 0o700); err != nil {
		fail(err.Error())
		return
	}
	for _, st := range steps {
		m.setJob(p.ID, func(j *InstallJob) { j.Step = st.Label })
		if st.Do != nil {
			fmt.Fprintf(log, "%s\n", st.Label)
		} else {
			fmt.Fprintf(log, "$ %s\n", strings.Join(st.Argv, " "))
		}
		env := setEnv(setEnv(setEnv(m.launchEnv(), "DEBIAN_FRONTEND", "noninteractive"),
			"npm_config_update_notifier", "false"), "COVEY_AGENT_HOST", "acp")
		if err := m.runStep(ctx, st, env, log); err != nil {
			if ctx.Err() != nil {
				fail(st.Label + ": stopped (timeout or shutdown)")
			} else {
				fail(st.Label + " failed: " + err.Error())
			}
			return
		}
		m.setJob(p.ID, func(j *InstallJob) { j.Log = strings.TrimSpace(log.text()) })
	}
	if lookPathIn(p.Command, m.launchEnv()) == "" {
		fail("installed, but " + p.Command + " was not found")
		return
	}
	m.setJob(p.ID, func(j *InstallJob) {
		j.State, j.Step, j.Log, j.FinishedAt = "done", "Installed", strings.TrimSpace(log.text()), nowStamp()
	})
}

func (m *Manager) runStep(ctx context.Context, st InstallStep, env []string, log io.Writer) error {
	if st.Do != nil {
		return st.Do(ctx, log)
	}
	if m.opts.RunStep != nil {
		return m.opts.RunStep(ctx, st, env, log)
	}
	bin := lookPathIn(st.Argv[0], env)
	if bin == "" {
		return fmt.Errorf("%s not found", st.Argv[0])
	}
	target, argv := execTarget(bin, st.Argv[1:], env)
	cmd := exec.CommandContext(ctx, target, argv...)
	cmd.Env = env
	cmd.Dir = m.ToolsDir()
	cmd.Stdin = nil
	cmd.Stdout, cmd.Stderr = log, log
	cmd.WaitDelay = 5 * time.Second
	setProcAttr(cmd)
	cmd.Cancel = func() error { return killGroup(cmd, true) }
	return cmd.Run()
}

// installState guards (embedded in Manager).
type installState struct {
	setupMu   sync.Mutex
	installMu sync.Mutex
	jobs      map[string]*InstallJob
}

// autoCLI is the tool whose presence on a computer says its user already works with that agent;
// Covey then installs the ACP adapter for it.
var autoCLI = map[string]string{"claude": "claude", "codex": "codex"}

// autoProviders are the agents a device sets up by itself, by platform: a computer takes the
// adapters for the Claude and Codex tools it already has; a phone takes Qwen Code, which has an
// Android build, once Covey's terminal is ready. Anything the user decided stays as decided.
func (m *Manager) autoProviders(s Settings, env []string) []string {
	var ids []string
	decided := func(id string) bool { _, ok := s.Providers[id]; return ok }
	if m.goos() == "android" {
		if m.terminalReady(env) && !decided("qwen") {
			if p, ok := m.provider("qwen"); ok && lookPathIn(p.Command, env) == "" {
				ids = append(ids, "qwen")
			}
		}
		return ids
	}
	base := m.opts.Env()
	for id, cli := range autoCLI {
		p, ok := m.provider(id)
		if !ok || decided(id) || lookPathIn(cli, base) == "" || lookPathIn(p.Command, env) != "" {
			continue
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}
