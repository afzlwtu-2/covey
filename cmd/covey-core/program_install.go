// Downloads the packages an add-on needs when it is turned on and deletes its program when it is turned off (`modules enable|disable`, `covey install|remove`), and keeps the installed ones matching this Covey in the background.
package main

import (
	"cmp"
	"context"
	"covey/internal/addonpack"
	"covey/internal/features"
	"covey/internal/metered"
	"covey/internal/storage"
	"covey/internal/sysstats"
	"covey/protocol"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// neededPackage is one package an add-on uses. Without an optional one it works with less.
type neededPackage struct {
	id       string
	optional bool
	key      string // its repository's key, "" for Covey's own
}

// neededPackages lists what the given add-ons and the ones they build on need here. Add-ons
// compiled into this Covey need nothing.
func neededPackages(ids []string) []neededPackage {
	return neededPackagesOn(addonpack.Target(), ids, builtIn)
}

// neededPackagesOn is the same for another kind of device, whose Covey contains the inside ones.
func neededPackagesOn(target string, ids []string, inside map[string]bool) []neededPackage {
	here := target == addonpack.Target()
	var out []neededPackage
	add := func(p neededPackage) {
		if !slices.ContainsFunc(out, func(q neededPackage) bool { return q.id == p.id }) {
			out = append(out, p)
		}
	}
	programs := map[string]bool{} // of the add-ons and those they belong to
	for _, id := range ids {
		for d, ok := features.Find(id); ok; d, ok = features.Find(d.Parent) {
			programs[d.ID] = true
		}
	}
	goos, _, _ := strings.Cut(target, "-")
	offered := features.CatalogFor(goos)
	for _, id := range ids {
		// A phone updated from a Covey with everything inside has the tray icon on, which no
		// repository has for Android: asking for it would fail the download of all the others.
		if !slices.ContainsFunc(offered, func(d features.Descriptor) bool { return d.ID == id }) {
			continue
		}
		for d, ok := features.Find(id); ok; d, ok = features.Find(d.Parent) {
			program, _, _ := strings.Cut(d.ID, ".")
			if !addonpack.IsProgram(program) || inside[program] || programs[containedIn[program]] {
				continue
			}
			add(neededPackage{id: target + "-" + program})
			switch program {
			case "tailnet":
				// Android has no Tailscale of its own that other apps may use.
				if strings.HasPrefix(target, "android-") {
					add(neededPackage{id: target + "-" + addonpack.KindTailnet})
				}
			case "wireguard":
				add(neededPackage{id: target + "-" + addonpack.KindWireGuard})
			case "sync":
				add(neededPackage{id: target + "-" + addonpack.KindSyncthing})
			case "agents", "monitor":
				if _, err := os.Stat(sysstats.I915PMU); here && err == nil && target == "linux-x86_64" {
					add(neededPackage{id: target + "-" + addonpack.KindGPU, optional: true})
				}
			case "setup":
				// The bare Covey for each other kind of computer it can set up.
				for _, other := range setupTargets {
					if core := other + "-" + addonpack.KindCore; other != target {
						add(neededPackage{id: core, optional: true})
					}
				}
			}
		}
	}
	return out
}

// downloadProgress reports the bytes of all packages of one request together.
type downloadProgress func(name string, done, total int64)

// packageName is what a person calls a package.
func packageName(id string) string {
	_, kind, _ := addonpack.Split(id)
	switch kind {
	case addonpack.KindCore:
		return "Covey for other computers"
	case addonpack.KindSyncthing:
		return "Sync engine"
	case addonpack.KindTailnet:
		return "Tailscale node"
	case addonpack.KindWireGuard:
		return "WireGuard tunnel"
	case addonpack.KindGPU:
		return "GPU readings"
	case addonpack.KindGUI:
		return "Covey app"
	}
	return addonName(kind)
}

// ensurePackages downloads the listed packages that are not installed or not usable.
func ensurePackages(ctx context.Context, state string, needed []neededPackage, progress downloadProgress) error {
	packs := packageStore(state)
	var missing []neededPackage
	for _, p := range needed {
		if _, err := packs.Resolve(p.id); err != nil {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return downloadPackages(ctx, packs, missing, progress)
}

func downloadPackages(ctx context.Context, packs addonpack.Store, list []neededPackage, progress downloadProgress) error {
	catalog, err := packs.Offers(ctx)
	if err != nil {
		return err
	}
	return downloadOffers(ctx, packs, catalog, list, progress)
}

func downloadOffers(ctx context.Context, packs addonpack.Store, catalog addonpack.Offers, list []neededPackage, progress downloadProgress) error {
	var err error
	var offers []addonpack.Offer
	optional := map[string]bool{}
	total := int64(0)
	for _, p := range list {
		o, ok := catalog.Find(p.id, cmp.Or(p.key, packs.Publisher))
		_, kind, _ := addonpack.Split(p.id)
		switch {
		case ok && addonpack.Older(protocol.AppVersion, o.MinCore):
			err = fmt.Errorf("%s there needs Covey %s or newer", packageName(p.id), o.MinCore)
		case ok && addonpack.IsProgram(kind) && o.API != addonpack.ProgramAPI:
			err = fmt.Errorf("%s there is for another version of Covey", packageName(p.id))
		case ok:
			offers = append(offers, o)
			optional[o.ID] = p.optional
			total += o.Packed
			continue
		default:
			err = fmt.Errorf("no repository has %s for this device", packageName(p.id))
			if len(catalog.Problems) > 0 {
				err = fmt.Errorf("%w (%w)", err, errors.Join(catalog.Problems...))
			}
		}
		if !p.optional {
			return err
		}
	}
	done := int64(0)
	for _, o := range offers {
		if err := packs.Download(ctx, o, func(n, _ int64) {
			if progress != nil {
				progress(packageName(o.ID), done+n, total)
			}
		}); err != nil && optional[o.ID] {
			reportPackages(fmt.Errorf("%s: %w", packageName(o.ID), err))
		} else if err != nil {
			return fmt.Errorf("%s: %w", packageName(o.ID), err)
		}
		done += o.Packed
	}
	return nil
}

// dropPackages deletes the packages that only the add-ons no longer on used. Data stays.
func dropPackages(state string, before, after []string) error {
	keep := neededPackages(after)
	packs := packageStore(state)
	entries, err := packs.List()
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range neededPackages(before) {
		if entries[p.id].ID != "" && !slices.ContainsFunc(keep, func(q neededPackage) bool { return q.id == p.id }) {
			if _, err := packs.Change("remove", p.id); err != nil && !errors.Is(err, addonpack.ErrNotInstalled) {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// stderrProgress shows a download on a terminal, and as JSON lines to the app.
func stderrProgress(w io.Writer, terminal bool) downloadProgress {
	var last time.Time
	return func(name string, done, total int64) {
		if time.Since(last) < 150*time.Millisecond && done < total {
			return
		}
		last = time.Now()
		if terminal {
			fmt.Fprintf(w, "\r\x1b[KDownloading %s: %.1f of %.1f MB", name, float64(done)/1e6, float64(total)/1e6)
			if done >= total {
				fmt.Fprintln(w)
			}
			return
		}
		line, _ := json.Marshal(map[string]any{"download": map[string]any{"name": name, "done": done, "total": total}})
		fmt.Fprintln(w, string(line))
	}
}

// packageRetries space the background attempts to complete the installed packages.
var packageRetries = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour}

// followPackages keeps the packages matching the add-ons that are on: a server gets what its
// owner's devices need, an update from a Covey with everything inside gets its programs, and
// packages of an earlier version are renewed. It waits for unmetered data.
func followPackages(ctx context.Context, state string, s *storage.Store) {
	if addonpack.Publisher == "" {
		return
	}
	var before []string
	retry := 0
	for ctx.Err() == nil {
		changed := s.ModulesChanged()
		var again <-chan time.Time
		if inv, err := s.Modules(); err == nil {
			if before != nil {
				if err := dropPackages(state, before, inv.Enabled); err != nil {
					reportPackages(err)
				}
			}
			before = inv.Enabled
			if err := completePackages(ctx, state, inv.Enabled); err != nil {
				if retry == 0 {
					reportPackages(err)
				}
				again = time.After(packageRetries[min(retry, len(packageRetries)-1)])
				retry++
			}
		}
		select {
		case <-ctx.Done():
		case <-changed:
			retry = 0
		case <-again:
		}
	}
}

func reportPackages(err error) {
	msg, _ := json.Marshal(map[string]string{"packages_error": err.Error()})
	fmt.Fprintln(os.Stderr, string(msg))
}

func completePackages(ctx context.Context, state string, enabled []string) error {
	packs := packageStore(state)
	entries, err := packs.List()
	if err != nil {
		return err
	}
	var list []neededPackage
	for _, p := range neededPackages(enabled) {
		if e, ok := entries[p.id]; ok && !addonpack.Older(e.Version, protocol.AppVersion) {
			if _, err := packs.Resolve(p.id); err == nil {
				continue
			}
		} else if !ok && p.optional {
			continue // it was offered when the add-on was turned on
		}
		list = append(list, p)
	}
	for id, e := range entries {
		if _, kind, _ := addonpack.Split(id); addonpack.IsPlugin(kind) {
			continue // plugins have their own versions; the owner updates them
		}
		if addonpack.Older(e.Version, protocol.AppVersion) && !slices.ContainsFunc(list, func(p neededPackage) bool { return p.id == id }) {
			list = append(list, neededPackage{id: id, optional: true})
		}
	}
	if len(list) == 0 {
		return nil
	}
	catalog, err := packs.Offers(ctx)
	if err != nil {
		return err
	}
	var later error
	if on, why := metered.Now(state); on {
		list = slices.DeleteFunc(list, func(p neededPackage) bool {
			// Links are small, and without them nobody may reach this device.
			_, kind, _ := addonpack.Split(p.id)
			o, ok := catalog.Find(p.id, packs.Publisher)
			wait := ok && !o.FromThisDevice() && !ownLink(kind) && kind != addonpack.KindTailnet && kind != addonpack.KindWireGuard
			if wait {
				later = fmt.Errorf("packages wait for unmetered data (%s)", why)
			}
			return wait
		})
	}
	if len(list) == 0 {
		return later
	}
	if err := downloadOffers(ctx, packs, catalog, list, nil); err != nil {
		return err
	}
	touchAgentWake(state, agentWakeModules) // programs start
	return later
}

// installCommand: install|remove NAME… for add-ons, links, the desktop app (gui) and plugins of any
// repository (REPOSITORY/NAME when several have it); install also takes a package file.
func installCommand(state string, s *storage.Store, a []string) error {
	remove := a[0] == "remove"
	if len(a) < 2 {
		return errors.New(a[0] + " NAME…: an add-on, link or plugin (covey store) or gui")
	}
	var modules, files []string
	var packages, plugins []neededPackage
	var wanted []string // names of plugins to look up in the repositories
	packs := packageStore(state)
	installed, err := packs.List()
	if err != nil {
		return err
	}
	for _, name := range a[1:] {
		id := strings.ToLower(name)
		switch {
		case !remove && strings.HasSuffix(name, addonpack.Extension):
			path, err := filepath.Abs(name)
			if err != nil {
				return err
			}
			files = append(files, path)
		case id == addonpack.KindGUI && (runtime.GOOS != "linux"):
			return errors.New("the Covey app is part of this installation")
		case id == addonpack.KindGUI:
			packages = append(packages, neededPackage{id: addonpack.Local(id)})
		default:
			i := slices.IndexFunc(features.CatalogFor(runtime.GOOS), func(d features.Descriptor) bool {
				return d.ID == id || strings.EqualFold(d.Name, name)
			})
			if e, ok := installed[addonpack.Local(id)]; i < 0 && remove {
				if !ok || !addonpack.IsPlugin(id) {
					return fmt.Errorf("%s is not installed", name)
				}
				plugins = append(plugins, neededPackage{id: e.ID})
				continue
			}
			if i < 0 {
				wanted = append(wanted, name)
				continue
			}
			modules = append(modules, features.CatalogFor(runtime.GOOS)[i].ID)
		}
	}
	for _, file := range files {
		if _, err := packs.Change("install", file); err != nil {
			return err
		}
	}
	if remove {
		for _, p := range append(packages, plugins...) {
			if _, err := packs.Change("remove", p.id); err != nil {
				return fmt.Errorf("%s: %w", packageName(p.id), err)
			}
		}
	} else {
		progress := stderrProgress(os.Stderr, stderrIsTerminal())
		if err := installPlugins(context.Background(), packs, wanted, progress); err != nil {
			return err
		}
		if err := ensurePackages(context.Background(), state, packages, progress); err != nil {
			return err
		}
		if err := updatePackages(context.Background(), packs, installed, append(neededPackages(modules), packages...), progress); err != nil {
			return err
		}
	}
	if slices.ContainsFunc(packages, func(p neededPackage) bool { return p.id == addonpack.Local(addonpack.KindGUI) }) {
		if err := followGUI(state, !remove); err != nil {
			return err
		}
	}
	if len(modules) > 0 {
		action := "enable"
		if remove {
			action = "disable"
			modules = withDependents(s, modules)
		}
		return moduleCommand(state, s, append([]string{action}, modules...))
	}
	if len(files)+len(wanted)+len(plugins)+len(packages) > 0 {
		touchAgentWake(state, agentWakeModules)
	}
	return packagesCommand(state, []string{"list"})
}

// updatePackages downloads the newer versions the repositories have of what was installed already.
func updatePackages(ctx context.Context, packs addonpack.Store, installed map[string]addonpack.Entry, list []neededPackage, progress downloadProgress) error {
	list = slices.DeleteFunc(slices.Clone(list), func(p neededPackage) bool { return installed[p.id].ID == "" })
	if len(list) == 0 {
		return nil
	}
	offers, err := packs.Offers(ctx)
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(p neededPackage) bool {
		o, ok := offers.Find(p.id, cmp.Or(p.key, packs.Publisher))
		return !ok || !addonpack.Older(installed[p.id].Version, o.Version)
	})
	if len(list) == 0 {
		return nil
	}
	return downloadOffers(ctx, packs, offers, list, progress)
}

// installPlugins downloads plugins by NAME or REPOSITORY/NAME; an installed one is updated.
func installPlugins(ctx context.Context, packs addonpack.Store, wanted []string, progress downloadProgress) error {
	if len(wanted) == 0 {
		return nil
	}
	repos, err := packs.Repos()
	if err != nil {
		return err
	}
	names := map[string]string{}
	for _, r := range repos {
		names[r.URL] = r.Name
	}
	offers, err := packs.Offers(ctx)
	if err != nil {
		return err
	}
	var list []neededPackage
	for _, name := range wanted {
		o, err := findPlugin(offers, names, name)
		if err != nil {
			return err
		}
		list = append(list, neededPackage{id: o.ID, key: o.Key})
	}
	return downloadOffers(ctx, packs, offers, list, progress)
}

// withDependents adds the add-ons that need the given ones and are on.
func withDependents(s *storage.Store, ids []string) []string {
	inv, err := s.Modules()
	if err != nil {
		return ids
	}
	for _, d := range features.Catalog {
		if slices.Contains(ids, d.Parent) && inv.Has(d.ID) && !slices.Contains(ids, d.ID) {
			ids = append(ids, d.ID)
		}
	}
	return ids
}

func stderrIsTerminal() bool {
	st, err := os.Stderr.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
