// Local module administration, capability discovery and command requirements.
package main

import (
	"context"
	"covey/internal/devmode"
	"covey/internal/features"
	"covey/internal/storage"
	"covey/protocol"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
)

func moduleCommand(state string, s *storage.Store, a []string) error {
	var inv features.Inventory
	var err error
	if len(a) == 0 {
		a = []string{"list"}
	}
	old, _ := s.Modules()
	trayBefore := old.Has("tray")
	mcpBefore := old.Has("mcp")
	switch a[0] {
	case "list", "bootstrap":
		if a[0] == "bootstrap" {
			if err = s.BootstrapModules(); err != nil {
				return err
			}
		}
		inv, err = s.Modules()
	case "enable", "disable", "restore":
		ids := a[1:]
		var rev uint64
		if len(ids) > 0 && strings.HasPrefix(ids[0], "--revision=") {
			rev, err = strconv.ParseUint(strings.TrimPrefix(ids[0], "--revision="), 10, 64)
			if err != nil || rev == 0 {
				return errors.New("invalid service revision")
			}
			ids = ids[1:]
		}
		if (a[0] == "restore") != (len(ids) == 0) {
			return errors.New("choose one or more services to change")
		}
		if a[0] == "enable" {
			ids = old.WithRecommended(ids)
			// Its program first: an add-on that is on must work.
			if err = ensurePackages(context.Background(), state, neededPackages(ids), stderrProgress(os.Stderr, stderrIsTerminal())); err != nil {
				return err
			}
		}
		inv, err = s.ChangeModules(ids, a[0] == "enable", a[0] == "restore", rev)
	default:
		return errors.New("modules list|bootstrap|enable ID...|disable ID...|restore")
	}
	if err != nil {
		return err
	}
	if a[0] != "list" && !inv.Has("sync") {
		// Folders stay registered; a sync still running on this device ends.
		if err = stopSyncJobs(state, s); err != nil {
			fmt.Fprintln(os.Stderr, "stop folder sync:", err)
		}
	}
	if a[0] != "list" && !inv.Has("developer") && devmode.Enabled(state) {
		// The app follows this switch, and nothing could turn it off without the add-on.
		if _, err = devmode.Set(state, false); err != nil {
			fmt.Fprintln(os.Stderr, "developer mode:", err)
		}
	}
	if on := inv.Has("tray"); a[0] != "list" && a[0] != "bootstrap" && on != trayBefore {
		if err = followTray(state, on); err != nil {
			fmt.Fprintln(os.Stderr, "tray icon:", err)
		}
	}
	if on := inv.Has("mcp"); a[0] != "list" && a[0] != "bootstrap" && on != mcpBefore {
		// The coding agents on this device get Covey's server, or lose it before its program goes.
		op := map[bool]string{true: "connect", false: "disconnect"}[on]
		if err = runAddonSetup(state, "mcp", op); err != nil {
			fmt.Fprintln(os.Stderr, "coding agents:", err)
		}
	}
	if a[0] != "list" {
		// Last: the running agent deletes the programs of add-ons that are off, which the steps
		// above still need.
		touchAgentWake(state, agentWakeModules)
	}
	if a[0] == "disable" {
		if err = dropPackages(state, old.Enabled, inv.Enabled); err != nil {
			fmt.Fprintln(os.Stderr, "delete add-on programs:", err)
		}
	}
	theme := ""
	if a[0] == "bootstrap" {
		// The app reads its saved theme at the same moment.
		theme, _ = s.Theme("")
	}
	return output(struct {
		features.Inventory
		Catalog []features.Descriptor `json:"catalog"`
		// Links names the links that plugins add.
		Links map[string]string `json:"plugin_links,omitempty"`
		Theme string            `json:"theme,omitempty"`
	}{inv, features.CatalogFor(runtime.GOOS), pluginLinkNames(state), theme})
}
func localFeatures(s *storage.Store) []string {
	v, _ := s.Modules()
	out := []string{}
	if v.Has("files.host") {
		out = append(out, "remote-files-v1")
	}
	if v.Has("share.receive") {
		out = append(out, protocol.TextShareFeature)
	}
	return out
}

// moduleCommands lists the commands an add-on provides. Permissions, stopping and connectivity
// commands stay out: they must work when a service is off.
var moduleCommands = func() map[string]string {
	out := map[string]string{}
	for module, ops := range map[string]string{
		"share": "send-text share-inbox share-forget-text",
		"files": "share-files send-file send-folder pull pull-tar roots list preview stat terminal-files file-push " +
			"file-remove local-files archive fs media-serve",
		"media":     "stream-serve",
		"sync":      "syncthing sync-pairs sync-control sync-local sync-worker",
		"vaults":    "vault",
		"public":    "public-share",
		"desktop":   "desktop",
		"actions":   "agent-actions action ring action-inbox action-approve",
		"monitor":   "monitor monitor-peer",
		"setup":     "ssh-bootstrap",
		"agents":    "agents project",
		"mcp":       "mcp",
		"terminal":  "agent-terminal",
		"developer": "dev",
	} {
		for _, op := range strings.Fields(ops) {
			out[op] = module
		}
	}
	return out
}()
