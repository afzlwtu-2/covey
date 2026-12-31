//go:build !slim || agents || mcp

// Interactive New chat setup, folder browser/search, paired device switcher, accounts & limits, and link opener for the covey agents terminal UI.
package main

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"covey/internal/agentchat"
)

// newChatDraft holds the choices for a new chat before the user presses Start chat.
type newChatDraft struct {
	device      string
	deviceName  string
	quick       bool
	dir         string
	provider    string
	account     string
	model       string
	effort      string
	mode        string
	interaction string
	loop        bool
	failover    bool
	ov          aiOverview
	agents      []agentchat.ProviderStatus
	browseDir   string
}

func initNewChatDraft(ov aiOverview, agents []agentchat.ProviderStatus, device, deviceName, dir string, quick bool) *newChatDraft {
	d := &newChatDraft{
		device:     device,
		deviceName: deviceName,
		quick:      quick,
		dir:        dir,
		ov:         ov,
		agents:     agents,
	}
	if !quick && d.dir == "" {
		if len(ov.Recent) > 0 {
			d.dir = ov.Recent[0]
		} else {
			d.dir = ov.Home
		}
	}
	// Prefer the last used provider when available, else the first installed agent.
	pick := ""
	if ov.LastProfile != nil {
		if p, err := findAgent(agents, agentFamily(ov.LastProfile.Provider)); err == nil {
			pick = p.ID
		}
	}
	if pick == "" && len(agents) > 0 {
		pick = agents[0].ID
	}
	d.setProvider(pick)
	return d
}

func (d *newChatDraft) setProvider(provider string) {
	d.provider = provider
	list, def := signIns(d.ov, provider)
	acc := ""
	if len(list) > 0 && def >= 1 && def <= len(list) {
		acc = list[def-1].id
	}
	d.setAccount(acc)
}

func (d *newChatDraft) setAccount(account string) {
	d.account = account
	req := newChatRequest(d.ov, d.provider, d.account, d.dir)
	d.model = req.Model
	d.effort = req.Effort
	d.mode = req.Mode
}

func (d *newChatDraft) setModel(model string) {
	d.model = model
	efforts := d.modelEfforts()
	if len(efforts) == 0 {
		d.effort = ""
		return
	}
	if !slices.Contains(efforts, d.effort) {
		if slices.Contains(efforts, "high") {
			d.effort = "high"
		} else {
			d.effort = efforts[0]
		}
	}
}

func (d *newChatDraft) knownModels() []agentchat.Option {
	key := d.provider
	if d.account != "" {
		key += "/" + d.account
	}
	km, ok := d.ov.KnownModels[key]
	if !ok || len(km.Models) == 0 {
		km = d.ov.KnownModels[d.provider]
	}
	return km.Models
}

func (d *newChatDraft) modelEfforts() []string {
	for _, o := range d.knownModels() {
		if o.ID == d.model {
			return o.Efforts
		}
	}
	return nil
}

func (d *newChatDraft) modelLabel() string {
	for _, o := range d.knownModels() {
		if o.ID == d.model && o.Name != "" {
			return o.Name
		}
	}
	return firstNonEmptyString(d.model, "default")
}

func (d *newChatDraft) modeLabel() string {
	for _, o := range d.ov.Modes[d.provider] {
		if o.ID == d.mode {
			if isDefaultWord(o.Name) {
				return "Ask"
			}
			return o.Name
		}
	}
	if isYoloMode(d.mode, d.mode) {
		return "YOLO"
	}
	return firstNonEmptyString(d.mode, "default")
}

func (d *newChatDraft) accountLabel() string {
	list, _ := signIns(d.ov, d.provider)
	for _, a := range list {
		if a.id == d.account {
			return a.label
		}
	}
	return firstNonEmptyString(d.account, "default")
}

func (d *newChatDraft) providerName() string {
	if p, err := findAgent(d.agents, d.provider); err == nil {
		return p.Name
	}
	return agentShort(d.provider)
}

func (d *newChatDraft) toRequest() agentchat.CreateRequest {
	req := agentchat.CreateRequest{
		Provider:    d.provider,
		Cwd:         d.dir,
		Quick:       d.quick,
		Account:     d.account,
		Model:       d.model,
		Effort:      d.effort,
		Mode:        d.mode,
		Interaction: d.interaction,
		Loop:        d.loop,
		Failover:    d.failover,
	}
	if d.quick {
		req.Cwd = ""
	}
	return req
}

func (d *newChatDraft) toInitialInfo() agentchat.Info {
	return agentchat.Info{
		Provider:    d.provider,
		Cwd:         d.dir,
		Quick:       d.quick,
		Account:     d.account,
		Model:       d.model,
		Effort:      d.effort,
		Mode:        d.mode,
		Interaction: d.interaction,
		Loop:        d.loop,
		Failover:    d.failover,
		Models:      d.knownModels(),
		Modes:       d.ov.Modes[d.provider],
		Status:      agentchat.StatusStarting,
	}
}

// newChatMenu builds the full New chat setup menu where every choice (location, agent,
// sign-in, model, effort, permissions, questions, device) can be inspected or changed before
// starting the chat.
func (ui *aiUI) newChatMenu(l *agentList, devices []agentchat.HubDevice, d *newChatDraft) *listMenu {
	summary := agentShort(d.provider)
	if m := d.modelLabel(); m != "" && m != "default" {
		summary += " · " + m
	}
	if mode := d.modeLabel(); mode != "" && mode != "default" {
		summary += " · " + mode
	}
	loc := "Quick chat"
	if !d.quick {
		loc = midPath(l.tilde(d.dir), max(l.width/2, 16))
	}
	m := &listMenu{title: "New chat", kind: "new-chat"}
	m.items = append(m.items,
		menuItem{label: "Start chat", right: summary, op: "draft-start"},
		menuItem{label: "Location", right: loc, op: "draft-location"},
		menuItem{label: "Agent", right: d.providerName(), op: "draft-agent"},
	)
	if list, _ := signIns(d.ov, d.provider); len(list) > 1 || d.account != "" {
		accRight := d.accountLabel()
		if lim := quotaSummaryFor(d.ov.Quotas, d.provider, d.account); lim != "" {
			accRight += " · " + lim
		}
		m.items = append(m.items, menuItem{label: "Sign-in", right: accRight, op: "draft-account"})
	}
	if len(d.knownModels()) > 0 || d.model != "" {
		m.items = append(m.items, menuItem{label: "Model", right: d.modelLabel(), op: "draft-model"})
	}
	if len(d.modelEfforts()) > 0 {
		m.items = append(m.items, menuItem{label: "Effort", right: firstNonEmptyString(d.effort, "default"), op: "draft-effort"})
	}
	if len(d.ov.Modes[d.provider]) > 0 {
		m.items = append(m.items, menuItem{label: "Permissions", right: d.modeLabel(), op: "draft-mode"})
	}
	qRight := firstNonEmptyString(d.interaction, "Follow device")
	if d.interaction == "" && l.mode != "" {
		qRight = "Follow (" + l.mode + ")"
	}
	m.items = append(m.items, menuItem{label: "Questions", right: qRight, op: "draft-interaction"})
	if len(devices) > 0 {
		devName := firstNonEmptyString(d.deviceName, "This device")
		m.items = append(m.items, menuItem{label: "Device", right: devName, op: "draft-device"})
	}
	m.items = append(m.items,
		menuItem{label: "Loop", right: onOff(d.loop), op: "draft-loop"},
		menuItem{label: "Failover", right: onOff(d.failover), op: "draft-failover"},
	)
	if d.device == "" && !d.quick {
		m.items = append(m.items, menuItem{label: "Open in " + d.providerName() + "'s own CLI", op: "draft-cli"})
	}
	return m
}

func quotaSummaryFor(quotas []agentchat.Quota, provider, account string) string {
	for _, q := range quotas {
		if q.Provider == provider && q.Account == account && len(q.Limits) > 0 {
			return agentchat.FormatLimits(q.Limits, "", time.Now(), false)
		}
	}
	return ""
}

// locationMenu lists Quick chat, This folder, Browse, Search/type path, and known folders.
func (ui *aiUI) locationMenu(l *agentList, d *newChatDraft) *listMenu {
	m := &listMenu{title: "Location"}
	mark := func(cond bool, right string) string {
		if cond {
			return strings.TrimSpace(right + " •")
		}
		return right
	}
	m.items = append(m.items, menuItem{
		label: "Quick chat",
		right: mark(d.quick, "temporary folder"),
		op:    "draft-set-dir",
		quick: true,
	})
	seen := map[string]bool{}
	addDir := func(label, dir, right string) {
		dir = filepath.Clean(dir)
		if dir == "" || dir == "." || seen[dir] || isQuickDir(dir) {
			return
		}
		seen[dir] = true
		m.items = append(m.items, menuItem{
			label: label,
			right: mark(!d.quick && filepath.Clean(d.dir) == dir, right),
			op:    "draft-set-dir",
			dir:   dir,
		})
	}
	if d.device == "" && ui.cwd != "" {
		addDir("This folder", ui.cwd, midPath(l.tilde(ui.cwd), 28))
	}
	m.items = append(m.items,
		menuItem{label: "Browse folders…", right: "navigate", op: "draft-browse-dir", dir: firstNonEmptyString(d.dir, d.ov.Home, ui.cwd)},
		menuItem{label: "Search or enter path…", right: "type name or path", op: "draft-find-dir"},
	)
	for _, dir := range d.ov.PinnedFolders {
		addDir("★ "+filepath.Base(dir), dir, midPath(l.tilde(filepath.Dir(dir)), 26))
	}
	for _, dir := range d.ov.Recent {
		addDir(filepath.Base(dir), dir, midPath(l.tilde(filepath.Dir(dir)), 26))
	}
	for _, r := range l.rows {
		if r.cwd != "" && !isQuickDir(r.cwd) && len(seen) < 20 {
			addDir(filepath.Base(r.cwd), r.cwd, midPath(l.tilde(filepath.Dir(r.cwd)), 26))
		}
	}
	return m
}

// browseDirMenu lists subdirectories of path from GET /v1/chat/dirs.
func (ui *aiUI) browseDirMenu(l *agentList, device, dir string) (*listMenu, error) {
	q := url.Values{}
	if dir != "" {
		q.Set("path", dir)
	}
	var res struct {
		Path   string   `json:"path"`
		Parent string   `json:"parent"`
		Dirs   []string `json:"dirs"`
		Git    bool     `json:"git"`
	}
	path := agentchat.Prefix + "/dirs"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	if err := ui.c.call(device, http.MethodGet, path, nil, &res); err != nil {
		return nil, err
	}
	title := midPath(l.tilde(res.Path), max(l.width-4, 16))
	if res.Git {
		title += " (git)"
	}
	m := &listMenu{title: title, kind: "dir-browse"}
	m.items = append(m.items, menuItem{label: "✓ Use this folder", right: filepath.Base(res.Path), op: "draft-set-dir", dir: res.Path})
	if res.Parent != "" && res.Parent != res.Path {
		m.items = append(m.items, menuItem{label: "..", right: "parent", op: "draft-browse-dir", dir: res.Parent})
	}
	for _, name := range res.Dirs {
		m.items = append(m.items, menuItem{label: name + "/", op: "draft-browse-dir", dir: filepath.Join(res.Path, name)})
	}
	return m, nil
}

// findDirItems populates a searchable folder menu using GET /v1/chat/dirs/find?q=… and direct path entry.
func (ui *aiUI) findDirItems(l *agentList, device, home, query string) []menuItem {
	q := strings.TrimSpace(query)
	var items []menuItem
	// Allow typing an explicit absolute or ~/ path directly.
	if strings.HasPrefix(q, "/") || q == "~" || strings.HasPrefix(q, "~/") {
		expanded := q
		if home != "" && (expanded == "~" || strings.HasPrefix(expanded, "~/")) {
			expanded = filepath.Join(home, strings.TrimPrefix(expanded, "~"))
		}
		expanded = filepath.Clean(expanded)
		items = append(items, menuItem{label: "Use " + midPath(l.tilde(expanded), max(l.width-12, 16)), right: "path", op: "draft-set-dir", dir: expanded})
	}
	var res struct {
		Folders []agentchat.FolderHit `json:"folders"`
	}
	if err := ui.c.call(device, http.MethodGet, agentchat.Prefix+"/dirs/find?q="+url.QueryEscape(q), nil, &res); err == nil {
		for _, f := range res.Folders {
			right := f.Source
			if f.Git {
				right = strings.TrimSpace("git · " + right)
			}
			items = append(items, menuItem{
				label: filepath.Base(f.Path) + "  " + midPath(l.tilde(filepath.Dir(f.Path)), max(l.width/3, 12)),
				right: right,
				op:    "draft-set-dir",
				dir:   f.Path,
			})
		}
	}
	if len(items) == 0 {
		items = append(items, menuItem{label: "No matching folders", disabled: true})
	}
	return items
}

// devicesMenu lists This device and every paired device.
func (ui *aiUI) devicesMenu(title, op, current string, devices []agentchat.HubDevice) *listMenu {
	m := &listMenu{title: title}
	mark := func(id string) string {
		if id == current {
			return "•"
		}
		return ""
	}
	m.items = append(m.items, menuItem{label: "This device", right: mark(""), op: op, value: ""})
	for i, dev := range devices {
		if dev.ID == current {
			m.sel = i + 1
		}
		m.items = append(m.items, menuItem{label: firstNonEmptyString(dev.Name, dev.ID[:min(8, len(dev.ID))]), right: mark(dev.ID), op: op, value: dev.ID})
	}
	return m
}

// accountsMenu fetches live account quotas and lets the user switch the active terminal sign-in.
func (ui *aiUI) accountsMenu(device string, ov aiOverview) *listMenu {
	var q struct {
		Quotas []agentchat.Quota `json:"quotas"`
	}
	_ = ui.c.call(device, http.MethodGet, agentchat.Prefix+"/quota?accounts=1", nil, &q)
	quotas := q.Quotas
	if len(quotas) == 0 {
		quotas = ov.Quotas
	}
	m := &listMenu{title: "Accounts & limits"}
	byKey := map[string]agentchat.Quota{}
	for _, x := range quotas {
		byKey[x.Provider+"/"+x.Account] = x
	}
	seen := map[string]bool{}
	for _, a := range ov.Accounts {
		key := a.Provider + "/" + a.Account
		seen[key] = true
		label := firstNonEmptyString(a.Name, agentShort(a.Provider))
		var notes []string
		if lim := agentchat.FormatLimits(byKey[key].Limits, "", time.Now(), false); lim != "" {
			notes = append(notes, lim)
		} else if byKey[key].Error != "" {
			notes = append(notes, oneLine(byKey[key].Error))
		}
		if a.LentTo != "" {
			notes = append(notes, "→ "+a.LentTo)
		} else if a.BorrowedFrom != "" {
			notes = append(notes, "← "+a.BorrowedFrom)
		}
		if a.Active {
			notes = append(notes, "•")
		}
		m.items = append(m.items, menuItem{
			label:   label,
			right:   strings.Join(notes, " "),
			op:      "use-signin",
			agent:   a.Provider,
			account: a.Account,
		})
	}
	for _, x := range quotas {
		key := x.Provider + "/" + x.Account
		if seen[key] {
			continue
		}
		label := firstNonEmptyString(x.Name, agentShort(x.Provider))
		right := agentchat.FormatLimits(x.Limits, "", time.Now(), false)
		if x.Active {
			right = strings.TrimSpace(right + " •")
		}
		m.items = append(m.items, menuItem{
			label:   label,
			right:   right,
			op:      "use-signin",
			agent:   x.Provider,
			account: x.Account,
		})
	}
	if len(m.items) == 0 {
		m.items = append(m.items, menuItem{label: "No accounts reported yet", disabled: true})
	}
	return m
}

// ---- chat links ----

type chatLink struct {
	label string
	url   string
}

var (
	mdLinkRE  = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://[^\s)\]]+)\)`)
	rawLinkRE = regexp.MustCompile(`https?://[^\s<>"'` + "`" + `]+`)
)

// extractChatLinks collects safe http/https URLs from a chat's messages and CLI notices,
// newest first and deduplicated.
func extractChatLinks(items []agentchat.Item) []chatLink {
	seen := map[string]bool{}
	var out []chatLink
	add := func(label, raw string) {
		raw = strings.TrimRight(raw, ".,;:!?)]}")
		if !isSafeLink(raw) || seen[raw] {
			return
		}
		seen[raw] = true
		label = oneLine(label)
		if label == "" || label == raw {
			label = raw
		}
		out = append(out, chatLink{label: label, url: raw})
	}
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		switch it.Kind {
		case agentchat.KindText, agentchat.KindNotice, agentchat.KindUser, agentchat.KindError:
		default:
			continue
		}
		for _, m := range mdLinkRE.FindAllStringSubmatch(it.Text, -1) {
			add(m[1], m[2])
		}
		for _, u := range rawLinkRE.FindAllString(it.Text, -1) {
			add("", u)
		}
	}
	return out
}

// openBrowserURL opens a safe http/https URL using the platform's browser launcher.
var openBrowserURL = func(raw string) error {
	if !isSafeLink(raw) {
		return errors.New("only http and https links can be opened")
	}
	var candidates [][]string
	if runtime.GOOS == "android" || os.Getenv("TERMUX_VERSION") != "" {
		candidates = append(candidates, []string{"termux-open-url", raw})
	}
	if runtime.GOOS == "darwin" {
		candidates = append(candidates, []string{"open", raw})
	}
	candidates = append(candidates, []string{"xdg-open", raw})
	for _, argv := range candidates {
		bin, err := exec.LookPath(argv[0])
		if err != nil {
			continue
		}
		cmd := exec.Command(bin, argv[1:]...)
		if err := cmd.Start(); err == nil {
			go func() { _ = cmd.Wait() }()
			return nil
		}
	}
	return errors.New("no browser opener found; link: " + raw)
}
