// `repo` manages the repositories packages come from; `store` lists everything they offer together with what is installed, for the app's Add-ons screen and `covey store [TEXT]`.
package main

import (
	"context"
	"covey/internal/addonpack"
	"covey/internal/features"
	"covey/internal/storage"
	"covey/protocol"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
)

func init() {
	// Names of Covey's own add-ons, extras and links are not free for plugins.
	for _, d := range features.Catalog {
		id, _, _ := strings.Cut(d.ID, ".")
		addonpack.Reserved[id] = true
	}
	for _, id := range []string{"covey", "lan", "direct", "relay", "adb", "ssh", "hotspot", "wifi_direct", "auto", "tailscale"} {
		addonpack.Reserved[id] = true
	}
}

// repoCommand: repo [list] | look ADDRESS [KEY] | add ADDRESS [KEY] | on|off|remove ADDRESS.
func repoCommand(state string, a []string) error {
	packs := packageStore(state)
	ctx := context.Background()
	if len(a) == 0 {
		a = []string{"list"}
	}
	switch {
	case len(a) == 1 && a[0] == "list":
	case (a[0] == "look" || a[0] == "add") && (len(a) == 2 || len(a) == 3):
		read := packs.Look
		if a[0] == "add" {
			read = packs.AddRepo
		}
		l, err := read(ctx, a[1], strings.Join(a[2:], ""))
		if err != nil {
			return err
		}
		if a[0] == "look" {
			return output(l)
		}
		_, _ = packs.Listings(ctx, true) // the store shows it at once
	case (a[0] == "on" || a[0] == "off" || a[0] == "remove") && len(a) == 2:
		if err := packs.SetRepo(a[1], a[0]); err != nil {
			return err
		}
	default:
		return errors.New("repo [list]|look ADDRESS [KEY]|add ADDRESS [KEY]|on ADDRESS|off ADDRESS|remove ADDRESS")
	}
	repos, err := packs.Repos()
	if err != nil {
		return err
	}
	return output(map[string]any{"repos": repos})
}

// storeItem is one thing the owner can install, or has.
type storeItem struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	About   string `json:"about,omitempty"`
	Type    string `json:"type"` // addon, plugin or app
	Package string `json:"package,omitempty"`
	Website string `json:"website,omitempty"`
	// Repo is the address and RepoName the name of the repository that offers it.
	Repo     string `json:"repo,omitempty"`
	RepoName string `json:"repo_name,omitempty"`
	Key      string `json:"key,omitempty"`
	Version  string `json:"version,omitempty"`
	Size     int64  `json:"size,omitempty"` // download size
	// Installed is its version here ("" when it is not); Update says the offer is newer.
	Installed string `json:"installed,omitempty"`
	Update    bool   `json:"update,omitempty"`
	On        bool   `json:"on"`
	Command   bool   `json:"command,omitempty"`
	Page      bool   `json:"page,omitempty"`
	Running   bool   `json:"background,omitempty"`
	Link      bool   `json:"link,omitempty"`
	// Refused says why this device cannot install the offer.
	Refused string `json:"refused,omitempty"`
	// Data is how many bytes a plugin has saved here, also from before it was removed.
	Data int64 `json:"data,omitempty"`
}

type storeRepo struct {
	addonpack.Repo
	Count int    `json:"count"`
	Seen  int64  `json:"seen,omitempty"`
	Error string `json:"error,omitempty"`
}

type storeReply struct {
	Repos []storeRepo `json:"repos"`
	Items []storeItem `json:"items"`
}

// storeCommand: store [--refresh] [TEXT]. Without --refresh it answers from the last seen lists.
func storeCommand(state string, s *storage.Store, a []string) error {
	refresh := len(a) > 0 && a[0] == "--refresh"
	if refresh {
		a = a[1:]
	}
	reply, err := storeList(context.Background(), state, s, refresh)
	if err != nil {
		return err
	}
	if text := strings.ToLower(strings.Join(a, " ")); text != "" {
		reply.Items = slices.DeleteFunc(reply.Items, func(i storeItem) bool {
			return !strings.Contains(strings.ToLower(i.ID+" "+i.Name+" "+i.About), text)
		})
	}
	return output(reply)
}

func storeList(ctx context.Context, state string, s *storage.Store, refresh bool) (storeReply, error) {
	reply := storeReply{Repos: []storeRepo{}, Items: []storeItem{}}
	packs := packageStore(state)
	inv, err := s.Modules()
	if err != nil {
		return reply, err
	}
	installed, err := packs.List()
	if err != nil {
		return reply, err
	}
	listings, err := packs.Listings(ctx, refresh)
	if err != nil {
		return reply, err
	}
	names := map[string]string{}
	var offers addonpack.Offers
	for _, l := range listings {
		names[l.URL] = l.Name
		r := storeRepo{Repo: l.Repo, Seen: l.Seen, Error: l.Error}
		if l.Enabled {
			offers.All = append(offers.All, l.Packages...)
			for _, o := range l.Packages {
				if target, kind, _ := addonpack.Split(o.ID); o.ID == addonpack.Local(kind) && target != "" && !helperPackage(kind) {
					r.Count++
				}
			}
		}
		reply.Repos = append(reply.Repos, r)
	}
	fill := func(i *storeItem, key string) (offered bool) {
		i.Package = addonpack.Local(i.ID)
		e := installed[i.Package]
		i.Installed = e.Version
		o, ok := offers.Find(i.Package, key)
		if !ok {
			return false
		}
		i.Repo, i.RepoName, i.Version, i.Size = o.Repo, names[o.Repo], o.Version, o.Packed
		i.Update = e.ID != "" && addonpack.Older(e.Version, o.Version)
		i.Refused = refusal(o)
		return true
	}
	for _, d := range features.CatalogFor(runtime.GOOS) {
		if d.Parent != "" {
			continue
		}
		i := storeItem{ID: d.ID, Name: d.Name, About: d.About, Type: "addon", Link: d.Link, On: inv.Has(d.ID)}
		separate := addonpack.IsProgram(d.ID) && !builtIn[d.ID]
		if offered := separate && fill(&i, packs.Publisher); !separate || offered || i.On {
			reply.Items = append(reply.Items, i)
		}
	}
	if runtime.GOOS == "linux" {
		i := storeItem{ID: addonpack.KindGUI, Name: "Covey window", About: "This app, for a computer with a screen", Type: "app"}
		if offered := fill(&i, packs.Publisher); offered || i.Installed != "" {
			i.On = i.Installed != ""
			reply.Items = append(reply.Items, i)
		}
	}
	plugins := pluginItems(installed, offers, names)
	for i := range plugins {
		plugins[i].Data = pluginDataSize(state, plugins[i].ID)
	}
	reply.Items = append(reply.Items, plugins...)
	return reply, nil
}

// pluginItems lists plugins: each installed one, and each offer of a repository.
func pluginItems(installed map[string]addonpack.Entry, offers addonpack.Offers, names map[string]string) []storeItem {
	var out []storeItem
	item := func(m addonpack.Manifest, kind, key string) storeItem {
		return storeItem{ID: kind, Name: m.Name, About: m.About, Type: "plugin", Package: m.ID, Website: m.Website, Key: key,
			Command: m.Command, Page: m.Page, Running: m.Background, Link: m.Link}
	}
	seen := map[string]bool{}
	for _, o := range offers.All {
		_, kind, _ := addonpack.Split(o.ID)
		if o.ID != addonpack.Local(kind) || !addonpack.IsPlugin(kind) || seen[o.Key+o.ID] {
			continue
		}
		seen[o.Key+o.ID] = true
		o, _ = offers.Find(o.ID, o.Key)
		i := item(o.Manifest, kind, o.Key)
		i.Repo, i.RepoName, i.Version, i.Size, i.Refused = o.Repo, names[o.Repo], o.Version, o.Packed, refusal(o)
		if e, ok := installed[o.ID]; ok && pluginKey(e) == o.Key {
			i.Installed, i.On, i.Update = e.Version, true, addonpack.Older(e.Version, o.Version)
		} else if ok {
			i.Refused = "has the same name as a plugin you installed from another repository"
		}
		out = append(out, i)
	}
	for id, e := range installed {
		if _, kind, _ := addonpack.Split(id); id == addonpack.Local(kind) && addonpack.IsPlugin(kind) && !seen[pluginKey(e)+id] {
			i := item(e.Manifest, kind, pluginKey(e))
			i.Installed, i.On = e.Version, true
			out = append(out, i)
		}
	}
	slices.SortFunc(out, func(a, b storeItem) int {
		return strings.Compare(strings.ToLower(a.Name)+a.Key, strings.ToLower(b.Name)+b.Key)
	})
	return out
}

func pluginKey(e addonpack.Entry) string {
	if e.Key == "" {
		return addonpack.Publisher
	}
	return e.Key
}

// helperPackage reports packages that come with an add-on and are not shown on their own.
func helperPackage(kind string) bool {
	return kind == addonpack.KindCore || kind == addonpack.KindSyncthing || kind == addonpack.KindGPU ||
		kind == addonpack.KindTailnet || kind == addonpack.KindWireGuard
}

// refusal says why an offer cannot be installed in this Covey ("" when it can).
func refusal(o addonpack.Offer) string {
	_, kind, _ := addonpack.Split(o.ID)
	switch {
	case addonpack.Older(protocol.AppVersion, o.MinCore):
		return "needs Covey " + o.MinCore + " or newer"
	case addonpack.IsProgram(kind) && o.API != addonpack.ProgramAPI, addonpack.IsPlugin(kind) && o.API > addonpack.PluginAPI:
		return "is for another version of Covey"
	}
	return ""
}

// findPlugin looks a plugin up by NAME or REPOSITORY/NAME in what the repositories offer.
func findPlugin(offers addonpack.Offers, names map[string]string, wanted string) (addonpack.Offer, error) {
	repo, name, split := strings.Cut(wanted, "/")
	if !split {
		repo, name = "", wanted
	}
	var found []addonpack.Offer
	for _, i := range pluginItems(nil, offers, names) {
		if (strings.EqualFold(i.ID, name) || strings.EqualFold(i.Name, name)) && (repo == "" || strings.EqualFold(i.RepoName, repo)) {
			o, _ := offers.Find(i.Package, i.Key)
			found = append(found, o)
		}
	}
	switch len(found) {
	case 0:
		err := fmt.Errorf("no repository has an add-on or plugin called %q (covey store)", wanted)
		if len(offers.Problems) > 0 {
			err = fmt.Errorf("%w; %w", err, errors.Join(offers.Problems...))
		}
		return addonpack.Offer{}, err
	case 1:
		if why := refusal(found[0]); why != "" {
			return found[0], fmt.Errorf("%s %s", found[0].Name, why)
		}
		return found[0], nil
	}
	var from []string
	for _, o := range found {
		from = append(from, names[o.Repo]+"/"+name)
	}
	return addonpack.Offer{}, fmt.Errorf("several repositories have %s, choose one: %s", name, strings.Join(from, ", "))
}
