//go:build !slim || setup

// What an install over SSH puts on the new device besides Covey itself: the chosen preset (or one that matches this device's add-ons) with the packages it needs, fetched here for the target's kind of computer.
package main

import (
	"context"
	"covey/internal/addonpack"
	"covey/internal/bootstrap"
	"covey/internal/features"
	"covey/internal/storage"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// ghostPreset decides the preset of an install. chosen is JSON from the app or a saved one's
// name, or empty.
func ghostPreset(state string, s *storage.Store, req bootstrap.Request) (preset, bool, error) {
	p := preset{Version: presetVersion}
	given := false
	switch {
	case len(req.Preset) > 0 && string(req.Preset) != "null":
		var err error
		if p, err = readPreset(req.Preset); err != nil {
			return p, false, err
		}
		given = true
	case req.PresetName != "":
		path, err := presetPath(state, req.PresetName)
		if err != nil {
			return p, false, err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return p, false, fmt.Errorf("no preset called %q", req.PresetName)
		}
		if p, err = readPreset(raw); err != nil {
			return p, false, err
		}
		given = true
	}
	inv, err := s.Modules()
	if err != nil {
		return p, false, err
	}
	need := func(id string) {
		if !slices.Contains(p.Addons, id) {
			p.Addons = append(p.Addons, id)
		}
	}
	// Whatever the preset says, the new device must be reachable the ways this one is.
	for _, link := range []string{"tailnet", "wireguard"} {
		if inv.Has(link) {
			need(link)
		}
	}
	if len(req.RelayJoin) > 0 || req.RelayName != "" {
		need(relayLink)
	}
	if !given && !req.Server {
		// It offers what this device's add-ons use, without anybody having to turn that on there.
		for _, id := range features.PartsFor(features.NeedServer(inv.Enabled)) {
			if id != relayLink {
				need(id)
			}
		}
	}
	return p, given, nil
}

// packPreset fetches the packages of p for target into dir. What cannot be had here is left to
// the new device, which asks the repositories itself; a plugin nobody made for it is dropped.
func packPreset(ctx context.Context, state string, p preset, target, dir string) (preset, []string, []string, error) {
	packs := packageStore(state)
	entries, err := packs.List()
	if err != nil {
		return p, nil, nil, err
	}
	inside := map[string]bool{}
	if target == addonpack.Target() && builtIn["files"] {
		inside = builtIn // a full Covey installs itself, with everything in it
	}
	list := neededPackagesOn(target, p.Addons, inside)
	for _, x := range p.Plugins {
		list = append(list, neededPackage{id: target + "-" + x.ID, key: x.Key})
	}
	if len(list) == 0 {
		return p, nil, nil, nil
	}
	var offers addonpack.Offers
	asked := false
	var files, notes []string
	keys := map[string]bool{}
	for _, need := range list {
		_, kind, _ := addonpack.Split(need.id)
		if e, ok := entries[need.id]; ok && e.Key == need.key {
			if file, err := packs.Export(need.id, dir); err == nil {
				files = append(files, file)
				keys[need.key] = true
				continue
			}
		}
		if !asked {
			if offers, err = packs.Offers(ctx); err != nil {
				return p, nil, nil, err
			}
			asked = true
		}
		key := need.key
		if key == "" {
			key = packs.Publisher
		}
		o, ok := offers.Find(need.id, key)
		if !ok {
			if !need.optional && addonpack.IsPlugin(kind) {
				p.Plugins = slices.DeleteFunc(p.Plugins, func(x presetPlugin) bool { return x.ID == kind })
				notes = append(notes, kind+" is not made for "+target)
			} else if !need.optional {
				notes = append(notes, packageName(need.id)+" is not here for "+target+"; the new device downloads it itself")
			}
			continue
		}
		file, err := packs.Fetch(ctx, o, dir, nil)
		if err != nil {
			if ctx.Err() != nil {
				return p, nil, nil, ctx.Err()
			}
			notes = append(notes, packageName(need.id)+": "+err.Error()+"; the new device downloads it itself")
			continue
		}
		named := filepath.Join(dir, need.id+addonpack.Extension)
		if err = os.Rename(file, named); err != nil {
			return p, nil, nil, err
		}
		files = append(files, named)
		keys[need.key] = true
	}
	// The new device must know who signed the plugins, and where their updates are.
	repos, err := packs.Repos()
	if err != nil {
		return p, nil, nil, err
	}
	for _, r := range repos {
		used := slices.ContainsFunc(p.Plugins, func(x presetPlugin) bool { return x.Key == r.Key })
		listed := slices.ContainsFunc(p.Repos, func(x presetRepo) bool { return x.URL == r.URL })
		if used && !listed && !r.Builtin {
			p.Repos = append(p.Repos, presetRepo{URL: r.URL, Key: r.Key, Name: r.Name, About: r.About})
		}
	}
	return p, files, notes, nil
}

// presetForInstall gives Bootstrap the function that prepares the target's preset.
func presetForInstall(state string, s *storage.Store, req *bootstrap.Request) error {
	if req.Reinstall {
		return nil
	}
	p, given, err := ghostPreset(state, s, *req)
	if err != nil {
		return err
	}
	req.PresetGiven = given
	req.PreparePreset = func(ctx context.Context, target, dir string) ([]byte, []string, []string, error) {
		if target == "" {
			return nil, nil, nil, errors.New("there are no packages for this kind of computer")
		}
		p, files, notes, err := packPreset(ctx, state, p, target, dir)
		if err != nil || len(p.Addons)+len(p.Plugins)+len(p.Repos)+len(p.Run) == 0 {
			return nil, nil, notes, err
		}
		raw, err := json.Marshal(p)
		return raw, files, notes, err
	}
	return nil
}
