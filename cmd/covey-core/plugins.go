// Runs plugins of any repository (docs/PLUGINS.md): their environment and data folder, `covey run`, `covey open`, and the slots the background agent keeps for the installed ones.
package main

import (
	"bufio"
	"context"
	"covey/internal/addonpack"
	"covey/internal/netgw/socket"
	"covey/internal/selfexe"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// pluginData is the plugin's own folder. It stays when the plugin is removed, until the owner
// deletes it (plugin_data.go).
func pluginData(state, id string) string { return filepath.Join(state, "plugin-data", id) }

// pluginProcess prepares PROGRAM ARGS… in the plugin's folder. Covey's internal settings do not
// reach it; what a plugin may use is in docs/PLUGINS.md.
func pluginProcess(ctx context.Context, state, id, path string, args ...string) (*exec.Cmd, error) {
	state, err := filepath.Abs(state)
	if err != nil {
		return nil, err
	}
	data := pluginData(state, id)
	if err := os.MkdirAll(data, 0o700); err != nil {
		return nil, err
	}
	core, err := selfexe.Path()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, path, args...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "COVEY_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, fmt.Sprintf("COVEY_PLUGIN_API=%d", addonpack.PluginAPI), "COVEY_PLUGIN_ID="+id,
		"COVEY_PLUGIN_DATA="+data, "COVEY_CORE="+core, "COVEY_STATE="+state,
		"COVEY_LINK_INCOMING="+linkIncomingPath(state))
	return cmd, nil
}

// installedPlugin finds an installed plugin and its program.
func installedPlugin(state, id string) (addonpack.Entry, string, error) {
	packs := packageStore(state)
	entries, err := packs.List()
	if err != nil {
		return addonpack.Entry{}, "", err
	}
	e, ok := entries[addonpack.Local(id)]
	if !ok || !addonpack.IsPlugin(id) {
		return e, "", fmt.Errorf("no plugin called %q is installed (covey store)", id)
	}
	path, err := packs.Resolve(e.ID)
	if err != nil {
		return e, "", fmt.Errorf("%s: %w", e.Name, err)
	}
	return e, path, nil
}

// runPluginCommand: run PLUGIN ARGS… in this terminal. `run PLUGIN config get|set` reads and
// writes the settings of every plugin, also of one without commands.
func runPluginCommand(state string, a []string) error {
	if len(a) == 0 {
		return errors.New("run PLUGIN ARGS…")
	}
	e, path, err := installedPlugin(state, a[0])
	if err != nil {
		return err
	}
	if len(a) == 3 && a[1] == "config" && a[2] == "set" {
		settings, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
		if err != nil {
			return err
		}
		if err = configPlugin(state, a[0], settings); err != nil {
			return err
		}
		return output(map[string]string{"saved": a[0]})
	}
	if !e.Command && (len(a) < 2 || a[1] != "config") {
		return fmt.Errorf("%s has no commands", e.Name)
	}
	cmd, err := pluginProcess(context.Background(), state, a[0], path, a[1:]...)
	if err != nil {
		return err
	}
	return syscall.Exec(path, append([]string{a[0]}, a[1:]...), cmd.Env)
}

// configPlugin gives an installed plugin its settings (JSON), as from a preset. When it runs, it
// starts again with them.
func configPlugin(state, id string, settings json.RawMessage) error {
	e, path, err := installedPlugin(state, id)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd, err := pluginProcess(ctx, state, id, path, "config", "set")
	if err != nil {
		return err
	}
	cmd.Stdin = strings.NewReader(string(settings) + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s refused its settings: %s", e.Name, strings.TrimSpace(string(out)))
	}
	if _, err = askAgent(ctx, state, doorRequest{Restart: id}); errors.Is(err, errNoAgent) {
		err = nil
	}
	return err
}

// openPluginCommand: open PLUGIN prints the address of its page, valid for one use within a minute.
func openPluginCommand(state string, a []string) error {
	if len(a) != 1 {
		return errors.New("open PLUGIN")
	}
	e, _, err := installedPlugin(state, a[0])
	if err != nil {
		return err
	}
	if !e.Page {
		return fmt.Errorf("%s has no page", e.Name)
	}
	reply, err := askAgent(context.Background(), state, doorRequest{Page: a[0]})
	if err != nil {
		return err
	}
	return output(map[string]string{"name": e.Name, "url": reply.URL})
}

// followPlugins makes a slot for each installed plugin and drops the page of a removed one.
func (h *programHost) followPlugins() {
	h.followMu.Lock()
	defer h.followMu.Unlock()
	entries, err := packageStore(h.env.state).List()
	if err != nil {
		return // reported where packages are installed; what runs keeps running
	}
	pages := map[string]bool{}
	for id, e := range entries {
		_, kind, _ := addonpack.Split(id)
		if id != addonpack.Local(kind) || !addonpack.IsPlugin(kind) {
			continue
		}
		pages[kind] = e.Page
		background := e.Background || e.Link
		p := h.proc(kind)
		if p == nil {
			p = h.add(kind, true, background)
		}
		p.background.Store(background)
		if background && !p.kept {
			p.kept = true
			h.wg.Go(p.keepRunning)
		}
	}
	h.pages.keep(pages)
}

// The door is the agent's private socket for this device's own commands: they ask it to start a
// program they want to connect to, or for a plugin's page.
type doorRequest struct {
	Start string `json:"start,omitempty"`
	Page  string `json:"page,omitempty"`
	// Restart lets a plugin read its new settings.
	Restart string `json:"restart,omitempty"`
	// Hold keeps a plugin stopped while the connection stays open.
	Hold string `json:"hold,omitempty"`
}

type doorReply struct {
	URL   string `json:"url,omitempty"`
	Error string `json:"error,omitempty"`
}

func doorPath(state string) string { return filepath.Join(state, "programs", "agent.sock") }

var errNoAgent = errors.New("Covey is not running in the background on this device")

func askAgent(ctx context.Context, state string, req doorRequest) (doorReply, error) {
	var reply doorReply
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var d socket.Dialer
	c, err := d.DialContext(ctx, "unix", doorPath(state))
	if err != nil {
		return reply, errNoAgent
	}
	defer c.Close()
	deadline, _ := ctx.Deadline()
	_ = c.SetDeadline(deadline)
	if err = json.NewEncoder(c).Encode(req); err != nil {
		return reply, err
	}
	if err = json.NewDecoder(io.LimitReader(c, 64<<10)).Decode(&reply); err != nil {
		return reply, fmt.Errorf("Covey did not answer: %w", err)
	}
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	return reply, nil
}

// privateSocket listens on a socket only this user can reach.
func privateSocket(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func (h *programHost) serveDoor() {
	ln, err := privateSocket(doorPath(h.env.state))
	if err != nil {
		fmt.Fprintln(os.Stderr, "local commands cannot reach Covey:", err)
		return
	}
	context.AfterFunc(h.ctx, func() { ln.Close() })
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(10 * time.Second))
			line, err := bufio.NewReader(io.LimitReader(c, 4096)).ReadBytes('\n')
			var req doorRequest
			if err != nil || json.Unmarshal(line, &req) != nil {
				return
			}
			if req.Hold != "" {
				_ = c.SetDeadline(time.Time{}) // as long as the command needs
				defer context.AfterFunc(h.ctx, func() { c.Close() })()
				h.holdFor(req.Hold, c)
				return
			}
			_ = json.NewEncoder(c).Encode(h.answer(req))
		}()
	}
}

func (h *programHost) answer(req doorRequest) doorReply {
	fail := func(err error) doorReply { return doorReply{Error: err.Error()} }
	switch {
	case req.Start != "":
		p := h.proc(req.Start)
		if p == nil {
			h.followPlugins() // installed a moment ago
			if p = h.proc(req.Start); p == nil {
				return fail(notInstalled(req.Start))
			}
		}
		if !p.wanted() {
			return fail(fmt.Errorf("%s is off on this device", addonName(req.Start)))
		}
		if err := p.ensure(); err != nil {
			return fail(err)
		}
		p.released()
		return doorReply{}
	case req.Restart != "":
		if p := h.proc(req.Restart); p != nil && p.plugin {
			p.restart()
		}
		return doorReply{}
	case req.Page != "":
		if h.proc(req.Page) == nil {
			h.followPlugins()
		}
		url, err := h.pages.open(req.Page)
		if err != nil {
			return fail(err)
		}
		return doorReply{URL: url}
	}
	return fail(errors.New("unknown request"))
}
