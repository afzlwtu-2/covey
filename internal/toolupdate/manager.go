// The updater: finds each tool's installed and newest version, keeps the CLIs from updating themselves, installs updates only on unmetered networks (or when the owner says so), and remembers it all in STATE/toolupdate.
package toolupdate

import (
	"context"
	"covey/internal/fileutil"
	gwsocket "covey/internal/netgw/socket"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Settings are the owner's choices (STATE/toolupdate/settings.json).
type Settings struct {
	// Auto installs updates by itself on unmetered networks (default on).
	Auto *bool `json:"auto,omitempty"`
	// Hold stops the CLIs updating themselves (default on).
	Hold *bool `json:"hold,omitempty"`
	// FreeWiFi names the unmetered Wi-Fi networks; empty trusts the system's metered flag.
	FreeWiFi []string `json:"free_wifi,omitempty"`
	// FreeWiFiUpdated is when FreeWiFi was last changed (Unix ms), used for Hub sync.
	FreeWiFiUpdated int64 `json:"free_wifi_updated,omitempty"`
	// FromPeers takes newer installations from paired devices on the same LAN (default on).
	FromPeers *bool `json:"from_peers,omitempty"`
	// Skip lists tools never updated by Covey.
	Skip []string `json:"skip,omitempty"`
}

func on(b *bool) bool { return b == nil || *b }

// ToolStatus is one tool on this device.
type ToolStatus struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Installed string `json:"installed,omitempty"`
	Latest    string `json:"latest,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Path      string `json:"path,omitempty"`
	// Wrapper is the script in front of a native install (Android's glibc loader for Claude);
	// an update points it at the new version.
	Wrapper string `json:"wrapper,omitempty"`
	// Update is true when Latest is newer than Installed (or, for Termux, packages wait).
	Update bool `json:"update"`
	// Packages counts Termux's upgradable packages.
	Packages int `json:"packages,omitempty"`
	// State: current, available, updating, updated, failed, skipped.
	State string `json:"state"`
	Error string `json:"error,omitempty"`
	// Peer names a paired device on the LAN that offers Latest (or newer).
	Peer      string `json:"peer,omitempty"`
	PeerID    string `json:"peer_id,omitempty"`
	CheckedAt int64  `json:"checked_at,omitempty"`
	UpdatedAt int64  `json:"updated_at,omitempty"`
}

// Status is what the API and the app show.
type Status struct {
	Registry  int          `json:"registry"`
	Tools     []ToolStatus `json:"tools"`
	Network   Network      `json:"network"`
	Free      bool         `json:"free"`
	Why       string       `json:"why"`
	Settings  Settings     `json:"settings"`
	Holds     []HoldResult `json:"holds,omitempty"`
	CheckedAt int64        `json:"checked_at,omitempty"`
	Running   string       `json:"running,omitempty"`
	// Plan says in one line what happens next ("3 updates wait for unmetered Wi-Fi").
	Plan string `json:"plan"`
	// Events is the recent updates activity (watch.go), newest last; SeenAt is when the owner
	// last looked at it, so alerts after it are new.
	Events []Event `json:"events,omitempty"`
	SeenAt int64   `json:"seen_at,omitempty"`
	// Sigs is each tool's program as Covey last saw it (watch.go).
	Sigs map[string]string `json:"sigs,omitempty"`
}

// Manager owns the updates of one device.
type Manager struct {
	State   string
	Env     func() []string // the agents' environment (PATH, HOME, Termux variables)
	Shell   string          // runs commands so scripts work (Termux's sh on Android)
	Android bool
	// Busy reports that Covey runs a chat on this tool (it is not replaced under it).
	Busy func(tool string) bool
	// Network overrides the system's (tests).
	Network func() Network
	// HTTP is used for version lookups (tests point it elsewhere).
	HTTP            *http.Client
	NPMBase         string // https://registry.npmjs.org
	Peers           PeerSource
	OnUpdated       func(t ToolStatus)
	OnCoveyArtifact func(peer Peer, art OfferArtifact, filePath string)
	// OnFreeWiFiChanged fires when the owner edits FreeWiFi locally so the Hub can sync it.
	OnFreeWiFiChanged func(list []string, updated int64)

	mu       sync.Mutex
	status   Status
	running  string
	wake     chan struct{}
	lanWake  chan struct{}
	lastFail map[string]time.Time
}

// New creates a manager and loads its last status.
func New(state string, env func() []string, shell string) *Manager {
	m := &Manager{State: state, Env: env, Shell: shell, Android: runtime.GOOS == "android",
		HTTP: gwsocket.HTTPClient(20 * time.Second), NPMBase: "https://registry.npmjs.org",
		wake: make(chan struct{}, 1), lanWake: make(chan struct{}, 1), lastFail: map[string]time.Time{}}
	m.status = m.load()
	return m
}

// TriggerLANSync wakes the background loop to check paired LAN peers for newer tools,
// packages, universal models, and Covey releases without waiting for the 15-minute timer.
func (m *Manager) TriggerLANSync() {
	if m == nil || m.lanWake == nil {
		return
	}
	select {
	case m.lanWake <- struct{}{}:
	default:
	}
}

func (m *Manager) dir() string { return filepath.Join(m.State, "toolupdate") }

func (m *Manager) load() Status {
	var s Status
	if b, err := os.ReadFile(filepath.Join(m.dir(), "status.json")); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	s.Settings = m.Settings()
	return s
}

func (m *Manager) save() {
	m.mu.Lock()
	b, _ := json.MarshalIndent(m.status, "", " ")
	m.mu.Unlock()
	_ = os.MkdirAll(m.dir(), 0o700)
	tmp := filepath.Join(m.dir(), ".status.json")
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, filepath.Join(m.dir(), "status.json"))
	}
}

// Settings reads the owner's choices.
func (m *Manager) Settings() Settings {
	var s Settings
	if b, err := os.ReadFile(filepath.Join(m.dir(), "settings.json")); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

// CleanFreeWiFi trims, validates (1-64 chars), and deduplicates Wi-Fi SSID names.
func CleanFreeWiFi(list []string) ([]string, error) {
	var out []string
	for _, raw := range list {
		n := strings.TrimSpace(raw)
		if n == "" || len(n) > 64 {
			return nil, fmt.Errorf("%w: a Wi-Fi name must be 1–64 characters", ErrBadRequest)
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out, nil
}

// SaveSettings stores the owner's choices and re-plans.
func (m *Manager) SaveSettings(s Settings) error {
	clean, err := CleanFreeWiFi(s.FreeWiFi)
	if err != nil {
		return err
	}
	s.FreeWiFi = clean
	prev := m.Settings()
	wifiChanged := !slices.Equal(prev.FreeWiFi, s.FreeWiFi)
	if wifiChanged {
		if s.FreeWiFiUpdated == 0 {
			s.FreeWiFiUpdated = time.Now().UnixMilli()
		}
	} else if s.FreeWiFiUpdated == 0 {
		s.FreeWiFiUpdated = prev.FreeWiFiUpdated
	}
	if err := m.writeSettings(s); err != nil {
		return err
	}
	if wifiChanged && m.OnFreeWiFiChanged != nil {
		m.OnFreeWiFiChanged(slices.Clone(s.FreeWiFi), s.FreeWiFiUpdated)
	}
	return nil
}

// ApplySyncedFreeWiFi applies an unmetered Wi-Fi list synced from the Hub when it is newer
// than this device's last local edit, preserving all other local toolupdate settings.
func (m *Manager) ApplySyncedFreeWiFi(list []string, updated int64) bool {
	clean, err := CleanFreeWiFi(list)
	if err != nil {
		return false
	}
	cur := m.Settings()
	if updated <= cur.FreeWiFiUpdated && cur.FreeWiFiUpdated > 0 {
		return false
	}
	if slices.Equal(cur.FreeWiFi, clean) && cur.FreeWiFiUpdated >= updated {
		return false
	}
	cur.FreeWiFi = clean
	cur.FreeWiFiUpdated = updated
	return m.writeSettings(cur) == nil
}

func (m *Manager) writeSettings(s Settings) error {
	b, _ := json.MarshalIndent(s, "", " ")
	if err := os.MkdirAll(m.dir(), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(m.dir(), "settings.json"), b, 0o600); err != nil {
		return err
	}
	m.mu.Lock()
	m.status.Settings = s
	m.mu.Unlock()
	m.poke()
	return nil
}

// ErrBadRequest marks a request the owner can fix.
var ErrBadRequest = errors.New("bad request")

func (m *Manager) poke() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) network() Network {
	if m.Network != nil {
		return m.Network()
	}
	return networkFromState(m.State)
}

// Status returns the current status with a fresh look at the network.
func (m *Manager) Status() Status {
	n := m.network()
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.status
	s.Registry = RegistryVersion
	s.Tools = append([]ToolStatus(nil), s.Tools...)
	s.Events = append([]Event(nil), s.Events...)
	s.Sigs = nil
	s.Network, s.Settings = n, m.Settings()
	s.Free, s.Why = n.Free(s.Settings), n.Why(s.Settings)
	s.Running = m.running
	s.Plan = plan(s)
	return s
}

// plan says what happens next, in one line.
func plan(s Status) string {
	n := 0
	fromPeer := ""
	for _, t := range s.Tools {
		if t.Update && t.State != "skipped" {
			n++
			if t.Peer != "" {
				fromPeer = t.Peer
			}
		}
	}
	switch {
	case s.Running != "":
		return "Updating " + s.Running + "…"
	case n == 0:
		return "Everything is up to date"
	case fromPeer != "" && on(s.Settings.FromPeers):
		return fmt.Sprintf("%s: copying from %s on this network", plural(n, "update"), fromPeer)
	case !on(s.Settings.Auto):
		return plural(n, "update") + " available; automatic updates are off"
	case s.Free:
		return plural(n, "update") + " will install now (" + s.Why + ")"
	}
	wait := plural(n, "update") + " wait for an unmetered network"
	if n == 1 {
		wait = "1 update waits for an unmetered network"
	}
	if s.Why == "metered network" {
		return wait
	}
	return wait + " (" + s.Why + ")"
}

func plural(n int, w string) string {
	if n == 1 {
		return "1 " + w
	}
	return fmt.Sprintf("%d %ss", n, w)
}

// envValue reads a variable from an environment list.
func envValue(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && k == key {
			return v
		}
	}
	return ""
}

// signinVars point an agent at one of Covey's sign-ins (the terminal choice); updates run
// without them when they point into Covey's state.
var signinVars = []string{"CODEX_HOME", "CLAUDE_SECURESTORAGE_CONFIG_DIR"}

func (m *Manager) environ() []string {
	var env []string
	if m.Env != nil {
		env = m.Env()
	} else {
		env = os.Environ()
	}
	// Covey's own runs update explicitly: the hold variables are left out so no tool reads
	// them as "updates are off".
	held := map[string]bool{}
	for _, kv := range holdEnv() {
		k, _, _ := strings.Cut(kv, "=")
		held[k] = true
	}
	// Updates belong to the shared install, not to the sign-in new terminals use: Codex run
	// with CODEX_HOME at a Covey sign-in (whose packages folder is a link to the shared one)
	// cannot tell how it was installed and refuses `codex update`.
	covey := filepath.Join(m.State, "agentchat") + string(filepath.Separator)
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if held[k] || slices.Contains(signinVars, k) && m.State != "" && strings.HasPrefix(filepath.Clean(v)+string(filepath.Separator), covey) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// lookPath finds a program on the agents' PATH.
func lookPath(env []string, name string) string {
	for _, dir := range filepath.SplitList(envValue(env, "PATH")) {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// command runs a program the way a terminal on this device would. A bare name is looked up on
// the agents' PATH only (never this process's own, which differs on Android and in tests).
func (m *Manager) command(ctx context.Context, env []string, args ...string) *exec.Cmd {
	if !strings.Contains(args[0], "/") {
		p := lookPath(env, args[0])
		if p == "" {
			p = "/nonexistent/" + args[0] // fails with "no such file", like a shell would
		}
		args = append([]string{p}, args[1:]...)
	}
	var cmd *exec.Cmd
	if m.Shell != "" {
		cmd = exec.CommandContext(ctx, m.Shell, append([]string{"-c", `exec "$0" "$@"`}, args...)...)
	} else {
		cmd = exec.CommandContext(ctx, args[0], args[1:]...)
	}
	cmd.Env = env
	cmd.Dir = envValue(env, "HOME")
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

func (m *Manager) output(ctx context.Context, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	b, err := m.command(ctx, env, args...).CombinedOutput()
	return string(b), err
}

// Check reads every tool's installed and newest version (a few small requests) and, on
// Android, which Termux packages can be upgraded according to the last package lists.
func (m *Manager) Check(ctx context.Context) Status {
	env := m.environ()
	home, prefix := envValue(env, "HOME"), envValue(env, "PREFIX")
	set := m.Settings()
	if on(set.Hold) {
		holds := applyHolds(home, prefix, m.Android)
		m.mu.Lock()
		m.status.Holds = holds
		m.mu.Unlock()
	}
	var out []ToolStatus
	now := time.Now().Unix()
	m.mu.Lock()
	old := map[string]ToolStatus{}
	for _, t := range m.status.Tools {
		old[t.ID] = t
	}
	m.mu.Unlock()
	for _, t := range Tools {
		if t.AndroidOnly && !m.Android {
			continue
		}
		var ts ToolStatus
		if t.ID == "termux" {
			ts = m.checkTermux(ctx, env)
		} else {
			ts = m.checkTool(ctx, t, env, home, prefix)
			if ts.Installed == "" {
				continue // not on this device
			}
		}
		ts.ID, ts.Name, ts.CheckedAt = t.ID, t.Name, now
		o := old[t.ID]
		ts.UpdatedAt, ts.Peer, ts.PeerID = o.UpdatedAt, o.Peer, o.PeerID
		if o.Peer != "" && !newer(o.Latest, ts.Installed) {
			ts.Peer, ts.PeerID = "", ""
		}
		switch {
		case contains(set.Skip, t.ID):
			ts.State = "skipped"
		case ts.Update:
			ts.State = "available"
			if o.State == "failed" && o.Latest == ts.Latest {
				ts.State, ts.Error = "failed", firstNonEmpty(ts.Error, o.Error)
			}
		default:
			ts.State = "current"
		}
		out = append(out, ts)
	}
	m.mu.Lock()
	m.status.Tools = out
	m.status.CheckedAt = now
	m.mu.Unlock()
	m.rebaseline()
	m.save()
	return m.Status()
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func firstNonEmpty(a ...string) string { return fileutil.FirstNonEmpty(a...) }

func (m *Manager) checkTool(ctx context.Context, t Tool, env []string, home, prefix string) ToolStatus {
	var ts ToolStatus
	path := lookPath(env, t.Bin)
	if path == "" {
		return ts
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		resolved = path
	}
	if t.ID == "claude" {
		if target := claudeWrapper(resolved, home); target != "" {
			ts.Wrapper, resolved = resolved, target
		}
	}
	ts.Path = resolved
	termuxOwned := false
	if m.Android && t.Termux != "" && prefix != "" && strings.HasPrefix(resolved, prefix+"/") {
		if out, err := m.output(ctx, env, "dpkg-query", "-W", "-f=${Version}", t.Termux); err == nil && strings.TrimSpace(out) != "" {
			termuxOwned = true
		}
	}
	ts.Kind = kindOf(t, resolved, home, prefix, termuxOwned)
	if out, err := m.output(ctx, env, path, "--version"); err == nil || out != "" {
		ts.Installed = parseVersion(out)
	}
	if ts.Installed == "" {
		ts.Installed = "?"
	}
	switch {
	case ts.Kind == KindTermux:
		ts.Latest, err = m.aptCandidate(ctx, env, firstNonEmpty(t.Termux, t.Bin))
	case ts.Kind == KindNative && t.Native != "":
		// What its own updater installs, on the channel the owner chose.
		ts.Latest, err = m.nativeLatest(ctx, t.Native+"/"+claudeChannel(home))
	case t.NPM != "":
		ts.Latest, err = m.npmLatest(ctx, t.NPM)
	case t.Changelog != "":
		ts.Latest, err = m.changelogLatest(ctx, t.Changelog)
	}
	if err != nil {
		ts.Error = err.Error()
	}
	ts.Update = ts.Installed != "?" && newer(ts.Latest, ts.Installed)
	return ts
}

// nativeLatest reads a release channel's version (a few bytes of text).
func (m *Manager) nativeLatest(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	res, err := m.HTTP.Do(req)
	if err != nil {
		return "", errors.New("could not reach the release channel")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("release channel: %s", res.Status)
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 256))
	v := strings.TrimSpace(string(b))
	if versionRE.FindString(v) != v || v == "" {
		return "", errors.New("release channel: no version")
	}
	return v, nil
}

// claudeChannel is Claude Code's update channel from its settings: "stable" or "latest".
func claudeChannel(home string) string {
	var s struct {
		Channel string `json:"autoUpdatesChannel"`
	}
	if b, err := os.ReadFile(filepath.Join(home, ".claude/settings.json")); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	if s.Channel == "stable" {
		return "stable"
	}
	return "latest"
}

// npmLatest reads a package's "latest" version from the npm registry (a few kilobytes).
func (m *Manager) npmLatest(ctx context.Context, pkg string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.NPMBase+"/"+strings.ReplaceAll(pkg, "/", "%2F")+"/latest", nil)
	if err != nil {
		return "", err
	}
	res, err := m.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("could not reach the npm registry")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("npm registry: %s", res.Status)
	}
	var v struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&v); err != nil || v.Version == "" {
		return "", errors.New("npm registry: no version")
	}
	return v.Version, nil
}

var headingVersion = regexp.MustCompile(`(?m)^#+\s*\[?v?(\d+\.\d+(?:\.\d+)*)`)

// changelogLatest reads the first version heading of a changelog (its first 8 KB only).
func (m *Manager) changelogLatest(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Range", "bytes=0-8191")
	res, err := m.HTTP.Do(req)
	if err != nil {
		return "", errors.New("could not reach the changelog")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent {
		return "", fmt.Errorf("changelog: %s", res.Status)
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8192))
	if v := headingVersion.FindSubmatch(b); v != nil {
		return string(v[1]), nil
	}
	return "", errors.New("changelog: no version heading")
}

// aptCandidate reads the version apt would install from the last package lists.
func (m *Manager) aptCandidate(ctx context.Context, env []string, pkg string) (string, error) {
	out, err := m.output(ctx, env, "apt-cache", "policy", pkg)
	if err != nil {
		return "", errors.New("apt-cache failed")
	}
	for _, l := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "Candidate:"); ok {
			v = strings.TrimSpace(v)
			if v == "(none)" {
				return "", nil
			}
			return v, nil
		}
	}
	return "", nil
}

// checkTermux counts the upgradable Termux packages (from the last `apt update`).
func (m *Manager) checkTermux(ctx context.Context, env []string) ToolStatus {
	ts := ToolStatus{Kind: KindPackages}
	out, err := m.output(ctx, env, "apt", "list", "--upgradable")
	if err != nil && out == "" {
		ts.Error = "apt failed"
		return ts
	}
	ts.Packages = countUpgradable(out)
	ts.Installed = "installed"
	if ts.Packages > 0 {
		ts.Latest = plural(ts.Packages, "package")
		ts.Update = true
	}
	return ts
}

// countUpgradable counts the package lines of `apt list --upgradable`.
func countUpgradable(out string) int {
	n := 0
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "[upgradable from:") {
			n++
		}
	}
	return n
}

// Update installs one tool's update now (also on a metered network: the owner asked).
func (m *Manager) Update(ctx context.Context, id string) error {
	t, ok := toolByID(id)
	if !ok {
		return fmt.Errorf("%w: unknown tool %q", ErrBadRequest, id)
	}
	m.mu.Lock()
	if m.running != "" {
		m.mu.Unlock()
		return fmt.Errorf("%w: %s is updating; try again when it is done", ErrBadRequest, m.running)
	}
	var ts ToolStatus
	for _, x := range m.status.Tools {
		if x.ID == id {
			ts = x
		}
	}
	m.running = t.Name
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.running = ""
		m.mu.Unlock()
		// An update (or a failed one) may have reset a tool's own check stamp.
		if on(m.Settings().Hold) {
			holdStamps(envValue(m.environ(), "HOME"), "")
		}
	}()
	if m.Busy != nil && m.Busy(id) {
		return fmt.Errorf("%w: a chat is running on %s; stop it first", ErrBadRequest, t.Name)
	}
	fromPeers := m.Peers != nil && peerable(ts.Kind) && on(m.Settings().FromPeers)
	if fromPeers && ts.PeerID == "" {
		// Asked now: a paired device on this LAN may have it before the next look (every 15
		// minutes), and a copy beats a download.
		m.findPeers(ctx)
		m.mu.Lock()
		for _, x := range m.status.Tools {
			if x.ID == id {
				ts = x
			}
		}
		m.mu.Unlock()
	}
	m.setState(id, "updating", "")
	n := m.network()
	m.addEvent(Event{Tool: id, Kind: "started", Text: "Covey started updating " + t.Name + " (" + n.Why(m.Settings()) + ")", Metered: n.Online && !n.Free(m.Settings())})
	var err error
	copied := fromPeers && ts.PeerID != ""
	if copied {
		err = m.pull(ctx, t, ts)
		if err != nil {
			// The copy failed: forget the peer (the next LAN look finds it again), so the
			// automatic updates neither retry it every few minutes nor wake it, and download
			// instead when the network is free.
			err = fmt.Errorf("from %s: %w", ts.Peer, err)
			m.mu.Lock()
			for i, x := range m.status.Tools {
				if x.ID == id {
					m.status.Tools[i].Peer, m.status.Tools[i].PeerID = "", ""
				}
			}
			m.mu.Unlock()
			if n.Free(m.Settings()) && ts.Installed != "" {
				copied = false
				if derr := m.install(ctx, t, ts); derr != nil {
					err = fmt.Errorf("%w; download: %w", err, derr)
				} else {
					err = nil
				}
			}
		}
	} else {
		err = m.install(ctx, t, ts)
	}
	if err != nil {
		m.mu.Lock()
		if m.lastFail == nil {
			m.lastFail = map[string]time.Time{}
		}
		m.lastFail[id] = time.Now()
		m.mu.Unlock()
		m.setState(id, "failed", err.Error())
		m.addEvent(Event{Tool: id, Kind: "failed", Text: t.Name + " update failed: " + err.Error()})
		m.rebaseline()
		m.save()
		return err
	}
	m.Check(ctx)
	m.mu.Lock()
	for i, x := range m.status.Tools {
		if x.ID == id {
			m.status.Tools[i].State, m.status.Tools[i].UpdatedAt = "updated", time.Now().Unix()
			// A copy brings what the other device has, which may still be older than the newest.
			if x.Update && !copied {
				m.status.Tools[i].State = "failed"
				m.status.Tools[i].Error = "still on " + x.Installed + " after the update"
			}
			ts = m.status.Tools[i]
		}
	}
	m.mu.Unlock()
	m.save()
	if ts.State == "updated" {
		m.addEvent(Event{Tool: id, Kind: "updated", Text: t.Name + " updated to " + ts.Installed})
	} else if ts.State == "failed" {
		m.addEvent(Event{Tool: id, Kind: "failed", Text: t.Name + ": " + ts.Error})
	}
	if m.OnUpdated != nil && ts.State == "updated" {
		m.OnUpdated(ts)
	}
	if ts.State == "failed" {
		return errors.New(ts.Error)
	}
	return nil
}

func (m *Manager) setState(id, state, msg string) {
	m.mu.Lock()
	for i, x := range m.status.Tools {
		if x.ID == id {
			m.status.Tools[i].State, m.status.Tools[i].Error = state, msg
		}
	}
	m.mu.Unlock()
	m.save()
}

// install runs the tool's own update (or the package manager).
func (m *Manager) install(ctx context.Context, t Tool, ts ToolStatus) error {
	env := m.environ()
	var cmds [][]string
	if t.ID == "termux" {
		cmds = m.termuxUpgrade()
	} else {
		cmds = updateCommands(t, ts.Kind)
		if ts.Kind == KindTermux {
			cmds = append([][]string{{"apt-get", "update"}}, cmds...)
			cmds = keepDebs(cmds, m.debDir())
		}
	}
	if len(cmds) == 0 {
		return fmt.Errorf("%s cannot update itself here", t.Name)
	}
	_ = os.MkdirAll(m.dir(), 0o700)
	logf, _ := os.OpenFile(filepath.Join(m.dir(), "update.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if logf != nil {
		defer logf.Close()
	}
	runOne := func(c []string) (string, error) {
		cctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
		defer cancel()
		cmd := m.command(cctx, append(env, "DEBIAN_FRONTEND=noninteractive"), c...)
		var tail tailBuffer
		if logf != nil {
			fmt.Fprintf(logf, "\n== %s %s\n", time.Now().UTC().Format(time.RFC3339), strings.Join(c, " "))
			cmd.Stdout = io.MultiWriter(logf, &tail)
		} else {
			cmd.Stdout = &tail
		}
		cmd.Stderr = cmd.Stdout
		cmd.Stdin = nil
		err := cmd.Run()
		return tail.last(), err
	}
	repairedMirror := false
	for _, c := range cmds {
		lastLine, err := runOne(c)
		if err != nil && m.Android && c[0] == "apt-get" && !repairedMirror &&
			(strings.Contains(lastLine, "404") || strings.Contains(lastLine, "Unable to fetch some archives")) {
			if repairBrokenTermuxMirror(env) {
				repairedMirror = true
				_, _ = runOne([]string{"apt-get", "update"})
				lastLine, err = runOne(c)
			}
		}
		if err != nil {
			return fmt.Errorf("%s: %s", strings.Join(c, " "), lastLine)
		}
	}
	if ts.Wrapper != "" {
		return m.retargetWrapper(ctx, env, ts)
	}
	return nil
}

// retargetWrapper points a wrapper script at the newest version its tool's updater left next
// to the old one, and puts the old path back if the new version does not start.
func (m *Manager) retargetWrapper(ctx context.Context, env []string, ts ToolStatus) error {
	dir := filepath.Dir(ts.Path)
	cur := filepath.Base(ts.Path)
	best := cur
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		v := e.Name()
		if fi, err := e.Info(); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o100 == 0 {
			continue
		}
		if parseVersion(v) == v && newer(v, best) {
			best = v
		}
	}
	if best == cur {
		return fmt.Errorf("the update left no newer version in %s", dir)
	}
	old, err := os.ReadFile(ts.Wrapper)
	if err != nil {
		return err
	}
	from, to := "/.local/share/claude/versions/"+cur, "/.local/share/claude/versions/"+best
	if err := editFile(ts.Wrapper, func(b []byte) ([]byte, error) {
		return []byte(strings.ReplaceAll(string(b), from, to)), nil
	}); err != nil {
		return err
	}
	out, _ := m.output(ctx, env, ts.Wrapper, "--version")
	if parseVersion(out) != best {
		_ = editFile(ts.Wrapper, func([]byte) ([]byte, error) { return old, nil })
		return fmt.Errorf("%s did not start (%s); kept %s", best, strings.TrimSpace(tailOf(out, 200)), cur)
	}
	// Claude's updater stops cleaning up behind a wrapper; keep the new version and the one
	// before it (to go back to), and free the rest (about 300 MB each).
	for _, e := range entries {
		if v := e.Name(); v != best && v != cur && parseVersion(v) == v && newer(best, v) {
			_ = os.Remove(filepath.Join(dir, v))
		}
	}
	return nil
}

func tailOf(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

// termuxUpgrade refreshes the lists and upgrades every package, keeping the downloaded
// packages so a device on the same LAN can take them.
func (m *Manager) termuxUpgrade() [][]string {
	return keepDebs([][]string{
		{"apt-get", "update"},
		{"apt-get", "-y", "--with-new-pkgs", "-o", "Dpkg::Options::=--force-confold", "upgrade"},
	}, m.debDir())
}

func (m *Manager) debDir() string { return filepath.Join(m.dir(), "debs") }

// keepDebs makes apt-get keep what it downloads in dir.
func keepDebs(cmds [][]string, dir string) [][]string {
	_ = os.MkdirAll(filepath.Join(dir, "partial"), 0o700)
	var out [][]string
	for _, c := range cmds {
		if c[0] == "apt-get" && !contains(c, "update") {
			c = append([]string{c[0], "-o", "Dir::Cache::Archives=" + dir, "-o", "APT::Keep-Downloaded-Packages=true"}, c[1:]...)
		}
		out = append(out, c)
	}
	return out
}

// tailBuffer keeps the end of a command's output for its error message.
type tailBuffer struct{ b []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 4096 {
		t.b = t.b[len(t.b)-4096:]
	}
	return len(p), nil
}

func (t *tailBuffer) last() string {
	lines := strings.Split(strings.TrimSpace(string(t.b)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			if len(l) > 200 {
				l = l[:200]
			}
			return l
		}
	}
	return "failed"
}

// Run checks every few hours, takes newer installations from paired devices on the LAN, and
// installs updates whenever the network is unmetered.
func (m *Manager) Run(ctx context.Context) {
	// Before the first check (a minute away): the agents' limit readings start the CLIs at
	// once, and some look for updates on every start.
	check := time.NewTimer(time.Minute)
	defer check.Stop()
	tick := time.NewTicker(3 * time.Minute)
	defer tick.Stop()
	var lastPeers time.Time
	if on(m.Settings().Hold) {
		holdStamps(envValue(m.environ(), "HOME"), "")
	}
	for {
		lanTriggered := false
		select {
		case <-ctx.Done():
			return
		case <-check.C:
			m.Check(ctx)
			check.Reset(6 * time.Hour)
		case <-tick.C:
		case <-m.wake:
		case <-m.lanWake:
			lanTriggered = true
		}
		set := m.Settings()
		// Keep the CLIs' own update-check stamps fresh (every 3 minutes) so a CLI started
		// outside Covey, in a terminal, does not look for an update by itself either.
		if on(set.Hold) {
			holdStamps(envValue(m.environ(), "HOME"), "")
		}
		m.watchSelfUpdates(ctx)
		// Never run periodic background LAN scans against paired devices: polling sleeping
		// phones on LAN wakes their radios or extends their awake window. On Android, a single
		// LAN check still runs when the phone itself actively joins a new LAN (so it can pull
		// from an always-on laptop); desktops check peers strictly on demand (explicit Check or
		// Update).
		if m.Peers != nil && on(set.FromPeers) && m.Android && lanTriggered && time.Since(lastPeers) > 20*time.Second {
			lastPeers = time.Now()
			m.findPeers(ctx)
		}
		m.autoUpdate(ctx)
	}
}

// autoUpdate installs what waits: copies from a LAN peer on any network, downloads only on an
// unmetered one. Previously failed updates retry after 30 minutes (or at once from a LAN peer).
func (m *Manager) autoUpdate(ctx context.Context) {
	st := m.Status()
	if !on(st.Settings.Auto) || st.Running != "" {
		return
	}
	for _, t := range st.Tools {
		if !t.Update || t.State == "skipped" {
			continue
		}
		fromPeer := t.PeerID != "" && on(st.Settings.FromPeers) && peerable(t.Kind)
		if t.State == "failed" && !fromPeer {
			m.mu.Lock()
			failedAt := m.lastFail[t.ID]
			m.mu.Unlock()
			if !failedAt.IsZero() && time.Since(failedAt) < 30*time.Minute {
				continue
			}
		}
		if !fromPeer && !st.Free {
			continue
		}
		if m.Busy != nil && m.Busy(t.ID) {
			continue
		}
		_ = m.Update(ctx, t.ID)
	}
}
