// Presets: what a Covey has and how it is set up (repositories, add-ons, plugins with their settings, commands), made from this device, saved, and applied to a new one by `covey preset` and the ghost install.
package main

import (
	"context"
	"covey/internal/addonpack"
	"covey/internal/features"
	"covey/internal/fileutil"
	"covey/internal/selfexe"
	"covey/internal/storage"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	presetVersion = 1
	maxPreset     = 1 << 20
)

// preset may hold secrets (a plugin's settings), so it is only passed on standard input and in
// files that nobody else can read.
type preset struct {
	Version int              `json:"covey_preset"`
	Repos   []presetRepo     `json:"repos,omitempty"`
	Addons  []string         `json:"addons,omitempty"` // Covey's own add-ons and links, by ID
	Plugins []presetPlugin   `json:"plugins,omitempty"`
	Run     []presetCommands `json:"run,omitempty"`
}

type presetRepo struct {
	URL   string `json:"url"`
	Key   string `json:"key"`
	Name  string `json:"name"`
	About string `json:"about,omitempty"`
}

type presetPlugin struct {
	ID string `json:"id"`
	// Key is its repository's key, "" for Covey's own.
	Key      string          `json:"key,omitempty"`
	Settings json.RawMessage `json:"settings,omitempty"`
}

// presetCommands is one `covey ARGS…` to run on the new device, with Input on its standard input.
type presetCommands struct {
	Args  []string `json:"args"`
	Input string   `json:"input,omitempty"`
}

type presetResult struct {
	Addons     []string `json:"addons"`
	Plugins    []string `json:"plugins"`
	Configured []string `json:"configured"`
	Ran        int      `json:"ran"`
	Errors     []string `json:"errors"`
}

func readPreset(raw []byte) (preset, error) {
	var p preset
	if err := json.Unmarshal(raw, &p); err != nil || p.Version == 0 {
		return p, errors.New("this is not a Covey preset")
	}
	if p.Version != presetVersion {
		return p, errors.New("this preset needs a newer Covey")
	}
	for _, id := range p.Addons {
		if _, ok := features.Find(id); !ok {
			return p, fmt.Errorf("unknown add-on %q", id)
		}
	}
	for _, x := range p.Plugins {
		if !addonpack.IsPlugin(x.ID) {
			return p, fmt.Errorf("%q cannot be a plugin", x.ID)
		}
	}
	for _, c := range p.Run {
		if len(c.Args) == 0 || strings.HasPrefix(c.Args[0], "-") || c.Args[0] == "preset" || c.Args[0] == "agent" {
			return p, errors.New("a preset can only run Covey commands")
		}
	}
	return p, nil
}

// presetCommand: preset make | apply [--packages DIR] - | list | show NAME | save NAME - | remove NAME.
func presetCommand(state string, s *storage.Store, a []string) error {
	op := ""
	if len(a) > 0 {
		op = a[0]
	}
	switch {
	case op == "make" && len(a) == 1:
		p, err := makePreset(state, s)
		if err != nil {
			return err
		}
		return output(p)
	case op == "apply" && a[len(a)-1] == "-" && (len(a) == 2 || len(a) == 4 && a[1] == "--packages"):
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, maxPreset))
		if err != nil {
			return err
		}
		p, err := readPreset(raw)
		if err != nil {
			return err
		}
		dir := ""
		if len(a) == 4 {
			dir = a[2]
		}
		return output(applyPreset(state, s, p, dir))
	case op == "list" && len(a) == 1:
		names := []string{}
		files, _ := filepath.Glob(filepath.Join(state, "presets", "*.json"))
		for _, f := range files {
			names = append(names, strings.TrimSuffix(filepath.Base(f), ".json"))
		}
		return output(map[string]any{"presets": names})
	case (op == "show" || op == "remove") && len(a) == 2, op == "save" && len(a) == 3 && a[2] == "-":
		path, err := presetPath(state, a[1])
		if err != nil {
			return err
		}
		if op == "remove" {
			if err = os.Remove(path); err != nil {
				return errors.New("no preset with that name")
			}
			return output(map[string]string{"removed": a[1]})
		}
		if op == "show" {
			raw, err := os.ReadFile(path)
			if err != nil {
				return errors.New("no preset with that name")
			}
			return output(json.RawMessage(raw))
		}
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, maxPreset))
		if err != nil {
			return err
		}
		if _, err = readPreset(raw); err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err = fileutil.WriteAtomicSyncDir(path, raw, 0o600); err != nil {
			return err
		}
		return output(map[string]string{"saved": a[1]})
	}
	return errors.New("preset make | list | show NAME | save NAME - | remove NAME | apply [--packages FOLDER] - (JSON on standard input)")
}

var presetName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} _.-]{0,39}$`)

func presetPath(state, name string) (string, error) {
	if !presetName.MatchString(name) {
		return "", errors.New("a preset's name has up to 40 letters, digits and spaces")
	}
	return filepath.Join(state, "presets", name+".json"), nil
}

// makePreset describes this device: its repositories, add-ons and plugins with their settings.
func makePreset(state string, s *storage.Store) (preset, error) {
	p := preset{Version: presetVersion}
	packs := packageStore(state)
	inv, err := s.Modules()
	if err != nil {
		return p, err
	}
	p.Addons = inv.Enabled
	entries, err := packs.List()
	if err != nil {
		return p, err
	}
	for id, e := range entries {
		_, kind, _ := addonpack.Split(id)
		if id != addonpack.Local(kind) || !addonpack.IsPlugin(kind) {
			continue
		}
		settings, _ := pluginSettings(state, kind) // a plugin without settings has none to pass on
		p.Plugins = append(p.Plugins, presetPlugin{ID: kind, Key: e.Key, Settings: settings})
	}
	slices.SortFunc(p.Plugins, func(a, b presetPlugin) int { return strings.Compare(a.ID, b.ID) })
	p.Repos, err = presetRepos(packs)
	return p, err
}

func presetRepos(packs addonpack.Store) ([]presetRepo, error) {
	repos, err := packs.Repos()
	if err != nil {
		return nil, err
	}
	var out []presetRepo
	for _, r := range repos {
		if !r.Builtin && r.Enabled {
			out = append(out, presetRepo{URL: r.URL, Key: r.Key, Name: r.Name, About: r.About})
		}
	}
	return out, nil
}

func pluginSettings(state, id string) (json.RawMessage, error) {
	_, path, err := installedPlugin(state, id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd, err := pluginProcess(ctx, state, id, path, "config", "get")
	if err != nil {
		return nil, err
	}
	out, err := cmd.Output()
	if err != nil || !json.Valid(out) {
		return nil, errors.New("this plugin has no settings")
	}
	return json.RawMessage(strings.TrimSpace(string(out))), nil
}

// applyPreset makes this device what the preset says. dir may hold its packages, so that nothing
// is downloaded here. One part that fails does not stop the others.
func applyPreset(state string, s *storage.Store, p preset, dir string) presetResult {
	res := presetResult{Addons: []string{}, Plugins: []string{}, Configured: []string{}, Errors: []string{}}
	failed := func(what string, err error) { res.Errors = append(res.Errors, what+": "+err.Error()) }
	ctx := context.Background()
	packs := packageStore(state)
	for _, r := range p.Repos {
		if err := packs.TrustRepo(addonpack.Repo{URL: r.URL, Key: r.Key, Name: r.Name, About: r.About}); err != nil {
			failed("repository "+r.Name, err)
		}
	}
	if dir != "" {
		files, _ := filepath.Glob(filepath.Join(dir, "*"+addonpack.Extension))
		for _, f := range files {
			if _, err := packs.Change("install", f); err != nil {
				failed(strings.TrimSuffix(filepath.Base(f), addonpack.Extension), err)
			}
		}
	}
	progress := stderrProgress(os.Stderr, stderrIsTerminal())
	var available []string
	for _, d := range features.CatalogFor(runtime.GOOS) { // parents first
		if !slices.Contains(p.Addons, d.ID) {
			continue
		}
		if err := ensurePackages(ctx, state, neededPackages([]string{d.ID}), progress); err != nil {
			failed(d.Name, err)
			continue
		}
		available = append(available, d.ID)
	}
	if len(available) > 0 {
		inv, err := s.ChangeModules(available, true, false, 0)
		if err != nil {
			failed("add-ons", err)
		} else {
			res.Addons = inv.Enabled
		}
	}
	for _, x := range p.Plugins {
		if err := ensurePackages(ctx, state, []neededPackage{{id: addonpack.Local(x.ID), key: x.Key}}, progress); err != nil {
			failed(x.ID, err)
			continue
		}
		res.Plugins = append(res.Plugins, x.ID)
		if len(x.Settings) == 0 || string(x.Settings) == "null" {
			continue
		}
		if err := configPlugin(state, x.ID, x.Settings); err != nil {
			failed(x.ID, err)
			continue
		}
		res.Configured = append(res.Configured, x.ID)
	}
	touchAgentWake(state, agentWakeModules)
	for _, c := range p.Run {
		if err := runOwn(ctx, state, c); err != nil {
			failed("covey "+c.Args[0], err)
			continue
		}
		res.Ran++
	}
	return res
}

// runOwn runs one Covey command of a preset.
func runOwn(ctx context.Context, state string, c presetCommands) error {
	core, err := selfexe.Path()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, core, append([]string{"--state", state}, c.Args...)...)
	cmd.Stdin = strings.NewReader(c.Input)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err = cmd.Run(); err != nil {
		if said := strings.TrimSpace(stderr.String()); said != "" {
			return errors.New(said)
		}
		return err
	}
	return nil
}
