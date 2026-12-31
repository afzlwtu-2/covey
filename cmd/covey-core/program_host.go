// The background agent's side of separately installed add-on programs: starts each one on demand or while its add-on is on, passes it Covey's network and key messages, and stops it when idle, turned off or updated.
package main

import (
	"context"
	"covey/internal/addonpack"
	"covey/internal/client"
	"covey/internal/netgw/socket"
	"covey/internal/selfexe"
	"covey/internal/storage"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// programIdle stops an on-demand program that has had no connection for this long.
var programIdle = 5 * time.Minute

const (
	programFirstRetry = time.Second
	programMaxRetry   = time.Minute
	programStopWait   = 8 * time.Second
	featuresFresh     = time.Minute
)

// programMessage is one JSON line from Covey to a program (LAN, key, idle question) or back (busy,
// stay).
type programMessage struct {
	LAN *liveLAN `json:"lan,omitempty"`
	// Announce is the address this agent's requests name for calls back.
	Announce string `json:"announce,omitempty"`
	// Changed: the network changed although interface and address may be the same.
	Changed bool `json:"changed,omitempty"`
	// Key is the app's answer to the hub device key question, passed on unread.
	Key json.RawMessage `json:"key,omitempty"`
	// Idle asks the program to end unless it still works; Stay is its refusal.
	Idle bool `json:"idle,omitempty"`
	Stay bool `json:"stay,omitempty"`
	// Activity is how busy Covey is, for the Relay add-on.
	Activity *activityReport `json:"activity,omitempty"`
	// Busy says whether the device should stay awake for the program's own work.
	Busy *bool `json:"busy,omitempty"`
}

type programHost struct {
	ctx  context.Context
	env  *agentEnv
	args []string
	wg   sync.WaitGroup // keepRunning and follow

	procMu   sync.RWMutex // plugins come and go while it runs
	followMu sync.Mutex   // one followPlugins at a time
	http     map[string]*http.Transport
	procs    map[string]*programProc
	pages    *pluginPages

	mu       sync.Mutex
	paths    map[string]string // resolved programs, valid while active.json is stamp
	stamp    string
	features map[string]*programFeatures
}

type programFeatures struct {
	at      time.Time
	list    []string
	loading chan struct{}
}

// newProgramHost prepares the programs of the add-ons this build does not contain. args are the
// agent's own arguments, which each program gets too.
func newProgramHost(ctx context.Context, env *agentEnv, args []string) *programHost {
	h := &programHost{ctx: ctx, env: env, args: args, http: map[string]*http.Transport{}, procs: map[string]*programProc{},
		features: map[string]*programFeatures{}}
	for _, id := range addonpack.Programs {
		if builtIn[id] {
			continue
		}
		h.add(id, false, slices.Contains(backgroundPrograms, id))
	}
	onLANChange(func(l liveLAN) { h.broadcast(programMessage{LAN: &l, Announce: client.Announced(), Changed: true}) })
	return h
}

// add makes the slot of an add-on's program or a plugin.
func (h *programHost) add(id string, plugin, background bool) *programProc {
	p := &programProc{host: h, id: id, plugin: plugin}
	p.background.Store(background)
	p.cond = sync.NewCond(&p.mu)
	h.procMu.Lock()
	defer h.procMu.Unlock()
	h.procs[id] = p
	h.http[id] = &http.Transport{IdleConnTimeout: 30 * time.Second, DisableCompression: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return p.dial(ctx) }}
	return p
}

func (h *programHost) proc(id string) *programProc {
	h.procMu.RLock()
	defer h.procMu.RUnlock()
	return h.procs[id]
}

func (h *programHost) all() []*programProc {
	h.procMu.RLock()
	defer h.procMu.RUnlock()
	return slices.Collect(maps.Values(h.procs))
}

// path is an installed program, checked once per change of the installed packages.
func (h *programHost) path(id string) (string, error) {
	st, err := os.Stat(filepath.Join(h.env.state, "addons-v1", "active.json"))
	if err != nil {
		return "", notInstalled(id)
	}
	stamp := fmt.Sprint(st.ModTime().UnixNano(), st.Size(), st.Sys().(*syscall.Stat_t).Ino)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stamp != stamp {
		h.stamp, h.paths = stamp, map[string]string{}
		clear(h.features)
	}
	if path := h.paths[id]; path != "" {
		return path, nil
	}
	path, err := programPath(h.env.state, id)
	if err == nil {
		h.paths[id] = path
	}
	return path, err
}

// Installed reports whether an add-on's program is there and usable.
func (h *programHost) Installed(id string) bool {
	if h.proc(id) == nil {
		return false
	}
	_, err := h.path(id)
	return err == nil
}

// Transport reaches the add-on's program, starting it when needed.
func (h *programHost) Transport(id string) http.RoundTripper {
	h.procMu.RLock()
	t := h.http[id]
	h.procMu.RUnlock()
	if t != nil {
		return t
	}
	return missingProgram(id)
}

// missingProgram answers for an add-on this Covey has no program slot for.
type missingProgram string

func (id missingProgram) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, notInstalled(string(id))
}

// Features asks the program which capabilities it can offer now. A recent answer is reused, and
// an older one is given while a new one is fetched.
func (h *programHost) Features(ctx context.Context, id string) []string {
	path, err := h.path(id)
	if err != nil {
		return nil
	}
	h.mu.Lock()
	f := h.features[id]
	if f == nil {
		f = &programFeatures{}
		h.features[id] = f
	}
	if time.Since(f.at) > featuresFresh && f.loading == nil {
		f.loading = make(chan struct{})
		go h.askFeatures(f, path)
	}
	list, loading := f.list, f.loading
	if f.at.IsZero() && loading != nil {
		h.mu.Unlock()
		select {
		case <-loading:
		case <-ctx.Done():
			return nil
		}
		h.mu.Lock()
		list = f.list
	}
	h.mu.Unlock()
	return list
}

func (h *programHost) askFeatures(f *programFeatures, path string) {
	ctx, cancel := context.WithTimeout(h.ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--state", h.env.state, "program-features")
	cmd.Env = selfexe.Environ(os.Environ())
	out, err := cmd.Output()
	var list []string
	if err == nil {
		err = json.Unmarshal(out, &list)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err == nil {
		f.list = list
	}
	f.at = time.Now()
	close(f.loading)
	f.loading = nil
}

// start keeps the programs that work in the background running while their add-on is on, and
// plugins while they are installed. The returned function waits for every program after the
// host's context ended.
func (h *programHost) start() func() {
	for _, p := range h.all() {
		if p.background.Load() && !(p.id == "agents" && directAgent()) {
			h.wg.Go(p.keepRunning)
		}
	}
	if p := h.proc("agents"); p != nil {
		// A chat that works keeps the device awake, as it does in one process.
		agentActivity.setBusyCheck(h.busy)
		forwardDeviceKey = func(line []byte) { p.send(programMessage{Key: slices.Clone(line)}) }
	}
	if !directAgent() { // Android's second agent only serves a direct link
		h.pages = newPluginPages(h)
		h.wg.Go(h.serveDoor)
	}
	if !builtIn[relayLink] {
		h.wg.Go(h.followActivity)
	}
	h.wg.Go(h.follow)
	return h.wg.Wait
}

// followActivity tells the Android app and the Relay add-on when Covey starts and stops working.
func (h *programHost) followActivity() {
	var last activityReport
	first := true
	for {
		now := agentActivity.report()
		if first || now.Busy != last.Busy {
			fmt.Fprintf(os.Stderr, "{\"agent_busy\":%t}\n", now.Busy)
		}
		const step = 2000 // ms: small steps are not worth waking the program for
		if p := h.proc(relayLink); first || now.Busy != last.Busy || now.Last > last.Last+step || now.Hold > last.Hold+step {
			if p != nil {
				p.send(programMessage{Activity: &now})
			}
			last, first = now, false
		}
		var again <-chan time.Time
		if now.Busy {
			again = time.After(3 * time.Second)
		}
		select {
		case <-h.ctx.Done():
			return
		case <-agentActivity.kick:
		case <-again:
		}
	}
}

// follow stops programs whose add-on was turned off or updated, and idle ones.
func (h *programHost) follow() {
	tick := time.NewTicker(max(programIdle/5, time.Second))
	defer tick.Stop()
	for h.ctx.Err() == nil {
		changed := h.env.store.ModulesChanged()
		if !directAgent() {
			h.followPlugins()
		}
		for _, p := range h.all() {
			if ownLink(p.id) {
				p.background.Store(h.linkUsable(p.id))
			}
			path, err := h.path(p.id)
			p.review(!p.wanted() || err == nil && path != p.running())
		}
		select {
		case <-h.ctx.Done():
		case <-changed:
		case <-tick.C:
		}
	}
	for _, p := range h.all() {
		p.stop()
	}
}

func (h *programHost) busy() bool {
	for _, p := range h.all() {
		if p.busy.Load() {
			return true
		}
	}
	return false
}

func (h *programHost) broadcast(m programMessage) {
	for _, p := range h.all() {
		p.send(m)
	}
}

// programProc is one add-on's program or a plugin. Its state changes under mu; cond signals each change.
type programProc struct {
	host   *programHost
	id     string
	plugin bool
	kept   bool // keepRunning looks after it (guarded by followMu)
	busy   atomic.Bool
	// background: it runs all the time, not only for a request.
	background atomic.Bool

	mu   sync.Mutex
	cond *sync.Cond
	cmd  *exec.Cmd // nil: not running
	path string
	in   io.WriteCloser
	// asking: the program decides whether it ends (Idle), so nothing connects meanwhile.
	asking bool
	// held: a command works with the plugin's data, so it stays stopped (plugin_data.go).
	held  bool
	conns int
	used  time.Time
	// Failed starts wait longer each time.
	started time.Time
	retry   time.Duration
	notYet  time.Time
}

// wanted: its add-on is on, or the plugin is installed.
func (p *programProc) wanted() bool {
	if p.plugin {
		return p.host.Installed(p.id)
	}
	return p.host.env.store.ModuleEnabled(p.id)
}

func (p *programProc) running() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.path
}

func (p *programProc) socket() string {
	name := p.id
	if directAgent() {
		name = "direct-" + name // Android's two agents share the state folder
	}
	return filepath.Join(p.host.env.state, "programs", name+".sock")
}

// dial connects to the program, starting it first when it does not run.
func (p *programProc) dial(ctx context.Context) (net.Conn, error) {
	if err := p.ensure(); err != nil {
		return nil, err
	}
	var d socket.Dialer
	c, err := d.DialContext(ctx, "unix", p.socket())
	if err != nil {
		p.released()
		return nil, err
	}
	return &programConn{Conn: c, p: p}, nil
}

type programConn struct {
	net.Conn
	p    *programProc
	once sync.Once
}

func (c *programConn) Close() error {
	c.once.Do(c.p.released)
	return c.Conn.Close()
}

// CloseWrite passes the end of one direction on (terminal streams need it).
func (c *programConn) CloseWrite() error {
	if w, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return errors.ErrUnsupported
}

func (p *programProc) released() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.conns--
	p.used = time.Now()
}

// ensure starts the program when needed and counts the caller's connection.
func (p *programProc) ensure() error {
	path, err := p.host.path(p.id)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for p.asking || p.held {
		p.cond.Wait()
	}
	if p.cmd == nil {
		if wait := time.Until(p.notYet); wait > 0 {
			return fmt.Errorf("%s stopped unexpectedly and starts again in %s", addonName(p.id), wait.Round(time.Second))
		}
		if err := p.launch(path); err != nil {
			p.failed()
			return err
		}
	}
	p.conns++
	return nil
}

// launch starts the program with its listening socket. p.mu is held.
func (p *programProc) launch(path string) error {
	if p.host.ctx.Err() != nil {
		return p.host.ctx.Err()
	}
	sock := p.socket()
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		return err
	}
	if err := os.Remove(sock); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		return err
	}
	defer ln.Close() // only the program keeps it open, so a dead one refuses connections
	ln.SetUnlinkOnClose(false)
	if err = os.Chmod(sock, 0o600); err != nil {
		return err
	}
	file, err := ln.File()
	if err != nil {
		return err
	}
	defer file.Close()
	var lan liveLAN
	lan.Interface, lan.CIDR = p.host.env.route()
	hello := programMessage{LAN: &lan, Announce: client.Announced()}
	if p.id == relayLink {
		now := agentActivity.report()
		hello.Activity = &now
	}
	first, _ := json.Marshal(hello)
	cmd := exec.Command(path, append([]string{"agent-program", p.id}, p.host.args...)...)
	cmd.Env = append(selfexe.Environ(os.Environ()), programLANEnv+"="+string(first))
	if p.plugin {
		if cmd, err = pluginProcess(context.Background(), p.host.env.state, p.id, path, "serve"); err != nil {
			return err
		}
	}
	cmd.Stderr = os.Stderr
	cmd.ExtraFiles = []*os.File{file}
	cmd.WaitDelay = 2 * time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("%s did not start: %w", addonName(p.id), err)
	}
	now := time.Now()
	p.cmd, p.path, p.in, p.started, p.used = cmd, path, in, now, now
	go p.watch(cmd, out)
	return nil
}

// watch reads what the program reports until it ends.
func (p *programProc) watch(cmd *exec.Cmd, out io.Reader) {
	dec := json.NewDecoder(out)
	for {
		var m programMessage
		if dec.Decode(&m) != nil {
			break
		}
		if m.Busy != nil && p.busy.Swap(*m.Busy) != *m.Busy {
			agentActivity.kickBusy()
		}
		if m.Stay {
			p.mu.Lock()
			p.asking, p.used = false, time.Now()
			p.cond.Broadcast()
			p.mu.Unlock()
		}
	}
	err := cmd.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	_ = p.in.Close()
	expected := p.asking || p.held || p.host.ctx.Err() != nil
	p.cmd, p.path, p.in, p.asking = nil, "", nil, false
	if p.busy.Swap(false) {
		agentActivity.kickBusy()
	}
	if expected {
		p.retry = 0
	} else {
		msg, _ := json.Marshal(map[string]string{"program_stopped": p.id, "error": fmt.Sprint(err)})
		fmt.Fprintln(os.Stderr, string(msg))
		p.failed()
	}
	p.cond.Broadcast()
}

// failed delays the next start; a program that had run for a while starts again at once.
func (p *programProc) failed() {
	if p.retry = min(max(p.retry*2, programFirstRetry), programMaxRetry); time.Since(p.started) > programMaxRetry && !p.started.IsZero() {
		p.retry = 0
	}
	p.notYet = time.Now().Add(p.retry)
}

func (p *programProc) send(m programMessage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.write(m)
}

func (p *programProc) write(m programMessage) {
	if p.in == nil {
		return
	}
	line, err := json.Marshal(m)
	if err == nil {
		_, _ = p.in.Write(append(line, '\n'))
	}
}

// review asks a program to end that is no longer wanted (its add-on is off, or it was updated)
// or has been idle. One that still works answers that it stays.
func (p *programProc) review(unwanted bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd == nil || p.asking {
		return
	}
	idle := !p.background.Load() && p.conns <= 0 && time.Since(p.used) >= programIdle
	if !idle && !(unwanted && p.conns <= 0) {
		return
	}
	p.asking = true
	p.write(programMessage{Idle: true})
	cmd := p.cmd
	time.AfterFunc(programStopWait, func() { // connections wait for its answer
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.cmd == cmd && p.asking {
			_ = cmd.Process.Kill()
		}
	})
}

// stop ends the program with the agent: its input closes, and a stuck one is killed.
func (p *programProc) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd == nil {
		return
	}
	proc := p.cmd.Process
	_ = p.in.Close()
	kill := time.AfterFunc(programStopWait, func() { _ = proc.Kill() })
	defer kill.Stop()
	for p.cmd != nil {
		p.cond.Wait()
	}
}

// restart ends the program so that it reads its settings again when it starts next.
func (p *programProc) restart() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd == nil || p.asking {
		return
	}
	p.asking = true
	_ = p.in.Close()
	cmd := p.cmd
	time.AfterFunc(programStopWait, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.cmd == cmd {
			_ = cmd.Process.Kill()
		}
	})
}

// linkUsable reports whether one of Covey's own links has something to carry: relays that are set
// up, or a tunnel. Without that its program would only take memory.
func (h *programHost) linkUsable(id string) bool {
	if id == relayLink {
		return *h.env.flags.relayName != "" || relayReady(h.env.store)
	}
	return tunnelPresent(h.env.state, id)
}

// keepRunning runs a background program while its add-on is on or the plugin is installed.
func (p *programProc) keepRunning() {
	h := p.host
	for h.ctx.Err() == nil {
		changed := h.env.store.ModulesChanged()
		var again <-chan time.Time
		if ownLink(p.id) {
			p.background.Store(h.linkUsable(p.id))
			if !p.background.Load() {
				again = time.After(tunnelLook)
			}
		}
		if p.id == "mcp" { // agents in a terminal start it themselves; a key needs it all the time
			p.background.Store(mcpKeysExist(h.env.state))
		}
		if p.background.Load() && p.wanted() && h.Installed(p.id) {
			if err := p.ensure(); err == nil {
				p.released()
				p.waitEnd()
				continue
			}
			p.mu.Lock()
			again = time.After(max(time.Until(p.notYet), programFirstRetry))
			p.mu.Unlock()
		}
		select {
		case <-h.ctx.Done():
		case <-changed:
		case <-again:
		}
	}
}

func (p *programProc) waitEnd() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for p.cmd != nil {
		p.cond.Wait()
	}
}

// programCommand runs a command in an add-on's program from inside Covey itself.
func programCommand(ctx context.Context, state, id string, args ...string) (*exec.Cmd, error) {
	path, err := programPath(state, id)
	if builtIn[id] {
		path, err = os.Executable()
	}
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, path, append([]string{"--state", state}, args...)...)
	cmd.Env = selfexe.Environ(os.Environ())
	return cmd, nil
}

// runInProgram runs a command of an add-on that may be built in (then: builtin) or separate.
// Without its program there is nothing to do.
func runInProgram(state, id string, builtin func() error, args ...string) error {
	if builtin != nil {
		return builtin()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd, err := programCommand(ctx, state, id, args...)
	if err != nil {
		return nil
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// mcpKeysExist reports whether an agent connects to Covey's MCP server with a key.
func mcpKeysExist(state string) bool {
	st, err := os.Stat(filepath.Join(state, "mcp", "keys.json"))
	return err == nil && st.Size() > 0
}

// runAddonSetup runs a command of an add-on's program, which another program may contain.
func runAddonSetup(state, id string, args ...string) error {
	self, err := selfexe.Path()
	if err != nil {
		return err
	}
	if !builtIn[id] {
		if self, err = commandProgram(state, id); err != nil {
			return nil // nothing was set up without it
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, append([]string{"--state", state, id}, args...)...)
	cmd.Env = selfexe.Environ(os.Environ())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// stopBuiltInSync ends this device's folder syncs; nil when the add-on has its own program.
var stopBuiltInSync func(state string, s *storage.Store) error

// stopSyncJobs ends the syncs this device started. Its folders stay registered.
func stopSyncJobs(state string, s *storage.Store) error {
	var builtin func() error
	if stopBuiltInSync != nil {
		builtin = func() error { return stopBuiltInSync(state, s) }
	}
	return runInProgram(state, "sync", builtin, "sync-owner-stop")
}
