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
	// Busy says whether the device should stay awake for the program's own work.
	Busy *bool `json:"busy,omitempty"`
}

type programHost struct {
	ctx   context.Context
	env   *agentEnv
	args  []string
	http  map[string]*http.Transport
	procs map[string]*programProc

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
		p := &programProc{host: h, id: id}
		p.cond = sync.NewCond(&p.mu)
		h.procs[id] = p
		h.http[id] = &http.Transport{IdleConnTimeout: 30 * time.Second, DisableCompression: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return p.dial(ctx) }}
	}
	onLANChange(func(l liveLAN) { h.broadcast(programMessage{LAN: &l, Announce: client.Announced(), Changed: true}) })
	return h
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
	if h.procs[id] == nil {
		return false
	}
	_, err := h.path(id)
	return err == nil
}

// Transport reaches the add-on's program, starting it when needed.
func (h *programHost) Transport(id string) http.RoundTripper {
	if t := h.http[id]; t != nil {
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

// start keeps the programs that work in the background running while their add-on is on. The
// returned function waits for every program after the host's context ended.
func (h *programHost) start() func() {
	var wg sync.WaitGroup
	for _, id := range backgroundPrograms {
		if p := h.procs[id]; p != nil && !(id == "agents" && directAgent()) {
			wg.Go(p.keepRunning)
		}
	}
	if h.procs["agents"] != nil {
		// A chat that works keeps the device awake, as it does in one process.
		agentActivity.setBusyCheck(h.busy)
		forwardDeviceKey = func(line []byte) { h.procs["agents"].send(programMessage{Key: slices.Clone(line)}) }
	}
	wg.Go(h.follow)
	return wg.Wait
}

// follow stops programs whose add-on was turned off or updated, and idle ones.
func (h *programHost) follow() {
	tick := time.NewTicker(max(programIdle/5, time.Second))
	defer tick.Stop()
	for h.ctx.Err() == nil {
		changed := h.env.store.ModulesChanged()
		for id, p := range h.procs {
			path, err := h.path(id)
			p.review(!h.env.store.ModuleEnabled(id) || err == nil && path != p.running())
		}
		select {
		case <-h.ctx.Done():
		case <-changed:
		case <-tick.C:
		}
	}
	for _, p := range h.procs {
		p.stop()
	}
}

func (h *programHost) busy() bool {
	for _, p := range h.procs {
		if p.busy.Load() {
			return true
		}
	}
	return false
}

func (h *programHost) broadcast(m programMessage) {
	for _, p := range h.procs {
		p.send(m)
	}
}

// programProc is one add-on's program. Its state changes under mu; cond signals each change.
type programProc struct {
	host *programHost
	id   string
	busy atomic.Bool

	mu   sync.Mutex
	cond *sync.Cond
	cmd  *exec.Cmd // nil: not running
	path string
	in   io.WriteCloser
	// asking: the program decides whether it ends (Idle), so nothing connects meanwhile.
	asking bool
	conns  int
	used   time.Time
	// Failed starts wait longer each time.
	started time.Time
	retry   time.Duration
	notYet  time.Time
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
	for p.asking {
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
	first, _ := json.Marshal(programMessage{LAN: &lan, Announce: client.Announced()})
	cmd := exec.Command(path, append([]string{"agent-program", p.id}, p.host.args...)...)
	cmd.Env = append(selfexe.Environ(os.Environ()), programLANEnv+"="+string(first))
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
	expected := p.asking || p.host.ctx.Err() != nil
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
	idle := !slices.Contains(backgroundPrograms, p.id) && p.conns <= 0 && time.Since(p.used) >= programIdle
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

// keepRunning runs a background program while its add-on is on.
func (p *programProc) keepRunning() {
	h := p.host
	for h.ctx.Err() == nil {
		changed := h.env.store.ModulesChanged()
		var again <-chan time.Time
		if h.env.store.ModuleEnabled(p.id) && h.Installed(p.id) {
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
