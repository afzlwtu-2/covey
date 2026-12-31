//go:build !slim || agents || mcp

// Runs the full-screen `covey agents` list in a real terminal: raw keys, taps and wheel turns, a refresh in the background, menus for new chats and rare actions, Covey chats opened on Covey's own chat screen, and leaving the screen while an agent's own CLI runs in it.
package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"covey/internal/agentchat"
)

// How often the open list asks the agent for changes.
var (
	screenRefresh = 4 * time.Second
	savedRefresh  = 60 * time.Second
	messageTime   = 4 * time.Second
)

// screenNext is what the list hands the terminal to: a chat on Covey's chat screen, or
// something that needs the terminal itself (an agent's own CLI).
type screenNext struct {
	chat *chatOpen
	run  func() error
}

// agentsScreen is the home list on a full screen until the owner quits; a chat opens on the
// chat screen, and an agent's own CLI leaves the screen and comes back when it exits.
func (ui *aiUI) agentsScreen(ov aiOverview, agents []agentchat.ProviderStatus, sio screenIO) error {
	l := newAgentList(ui.cwd, ui.home, ui.color)
	var (
		mu         sync.Mutex
		shown      bool // the screen is up, so refreshes may draw
		saved      agentchat.HistoryResult
		latest     = ov
		curAgents  = agents
		device     = ui.device
		deviceName = ui.deviceName
		devices    []agentchat.HubDevice
		draft      *newChatDraft
		timer      noticeTimer
	)
	if device == "" {
		// Saved sessions usually come from the agent's cache at once; wait a moment for them so
		// the first screen is whole, then let the refresh bring them.
		got := make(chan agentchat.HistoryResult, 1)
		go func() { got <- ui.savedSessions() }()
		select {
		case saved = <-got:
		case <-time.After(300 * time.Millisecond):
		}
		l.setPinned(ov.PinnedFolders)
		l.setData(ui.rows(ov, curAgents, saved), ov.Host, "")
	} else {
		l.setData(nil, firstNonEmptyString(deviceName, device), "")
	}
	// Load paired devices in the background so Switch device and New chat → Device are ready.
	loadDevices := func() {
		var out struct {
			Devices []agentchat.HubDevice `json:"devices"`
		}
		if ui.c.call("", http.MethodGet, agentchat.Prefix+"/hub/devices", nil, &out) == nil {
			mu.Lock()
			devices = out.Devices
			mu.Unlock()
		}
	}
	go loadDevices()
	var draw func()
	draw = func() {
		if !shown {
			return
		}
		w, h := sio.size()
		l.width, l.height = max(w, 20), max(h, 4)
		paintScreen(ui.out, l.render(), l.width, nil)
		// A message goes by itself after 4 seconds (or at the next key).
		timer.arm(l.msg, &mu, func(msg string) {
			if l.msg == msg {
				l.msg = ""
				draw()
			}
		})
	}
	// refresh asks for the chats (and, less often, the saved sessions) until stop closes;
	// kick asks at once.
	kicks := make(chan struct{}, 1)
	kick := func() {
		select {
		case kicks <- struct{}{}:
		default:
		}
	}
	refresh := func(stop <-chan struct{}, now bool) {
		lastSaved := time.Time{}
		tick := time.NewTimer(0)
		if !now {
			tick.Reset(screenRefresh)
		}
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			case <-kicks:
			}
			mu.Lock()
			dev := device
			devName := deviceName
			mu.Unlock()
			var o aiOverview
			if err := ui.c.call(dev, http.MethodGet, agentchat.Prefix, nil, &o); err == nil {
				var dm struct{ Mode string }
				_ = ui.c.call(dev, http.MethodGet, agentchat.Prefix+"/mode", nil, &dm)
				var h agentchat.HistoryResult
				fresh := dev == "" && time.Since(lastSaved) > savedRefresh
				if fresh {
					h, lastSaved = ui.savedSessions(), time.Now()
				}
				var devs []agentchat.HubDevice
				var devOut struct {
					Devices []agentchat.HubDevice `json:"devices"`
				}
				if ui.c.call("", http.MethodGet, agentchat.Prefix+"/hub/devices", nil, &devOut) == nil {
					devs = devOut.Devices
				}
				mu.Lock() // saved is shared with an older refresh that may still be finishing
				if dev == device {
					latest = o
					if provs := terminalAgents(o.Providers); len(provs) > 0 {
						curAgents = provs
					}
					if dev != "" {
						saved = agentchat.HistoryResult{}
					} else if fresh {
						saved = h
					}
					if devs != nil {
						devices = devs
					}
					l.setPinned(o.PinnedFolders)
					host := firstNonEmptyString(o.Host, devName)
					l.setData(ui.rows(o, curAgents, saved), host, dm.Mode)
					draw()
				}
				mu.Unlock()
			}
			tick.Reset(screenRefresh)
		}
	}
	// cli continues a chat in its agent's own CLI (the chat screen's menu offers it).
	cli := func(info agentchat.Info) (func() error, error) {
		mu.Lock()
		ov := latest
		mu.Unlock()
		r := aiRow{kind: "chat", chat: info, agent: agentFamily(info.Provider), title: info.Title, cwd: info.Cwd}
		if err := openProblem(r); err != nil {
			return nil, err
		}
		return func() error { return ui.open(ov, agents, r) }, nil
	}

	entered := false
	for first := true; ; first = false {
		if !entered {
			if err := sio.enter(); err != nil {
				sio.leave()
				if first {
					return ui.homeLoop(agents) // a terminal that cannot draw a full screen
				}
				return err
			}
			entered = true
		}
		stop := make(chan struct{})
		mu.Lock()
		shown = true
		draw()
		mu.Unlock()
		go refresh(stop, true)
		screenSignals(stop, func() {
			mu.Lock()
			draw()
			mu.Unlock()
		}, func() {
			mu.Lock()
			shown = false
			sio.leave()
		})
		next, err := ui.screenKeys(l, &mu, draw, kick, &curAgents, &latest, &device, &deviceName, &devices, &draft)
		mu.Lock()
		shown = false
		close(stop)
		mu.Unlock()
		if err != nil {
			sio.leave()
			return err
		}
		if next.chat != nil {
			var cliFn func(agentchat.Info) (func() error, error)
			if next.chat.device == "" {
				cliFn = cli
			}
			// The chat screen draws on the same screen, so nothing flashes in between.
			run, err := ui.chatScreen(sio, *next.chat, cliFn)
			if err != nil {
				mu.Lock()
				l.msg = err.Error()
				mu.Unlock()
			}
			if run == nil {
				continue
			}
			next.run = run
		}
		sio.leave()
		entered = false
		if next.run == nil {
			return errQuit
		}
		if err := next.run(); err != nil && !errors.Is(err, errQuit) {
			mu.Lock()
			l.msg = err.Error()
			mu.Unlock()
		}
	}
}

// screenKeys handles keys until the owner quits (nothing next) or picks a chat or something
// that needs the terminal itself (an agent's own CLI).
func (ui *aiUI) screenKeys(l *agentList, mu *sync.Mutex, draw, kick func(), agents *[]agentchat.ProviderStatus, latest *aiOverview, device, deviceName *string, devices *[]agentchat.HubDevice, draft **newChatDraft) (screenNext, error) {
	for {
		k, err := readKey(ui.in)
		if err != nil {
			return screenNext{}, nil // input closed: quit
		}
		if k.name == "" {
			continue
		}
		mu.Lock()
		cmd := l.key(k)
		ov := *latest
		curAgents := *agents
		curDev := *device
		curDevName := *deviceName
		curDevices := *devices
		var next screenNext
		switch cmd.op {
		case "quit":
			mu.Unlock()
			return screenNext{}, nil
		case "":
		case "refresh":
			kick()
		case "open":
			next = ui.openRow(l, curDev, cmd.row)
		case "new":
			dir := cmd.dir
			if curDev != "" {
				dir = ""
			}
			*draft = initNewChatDraft(ov, curAgents, curDev, curDevName, dir, false)
			l.menu = nil
			l.openMenu(ui.newChatMenu(l, curDevices, *draft))
		case "menu":
			l.openMenu(ui.actionsMenu(l, ov, curAgents, curDev, curDevName, curDevices))
		case "menu-filter":
			if l.menu != nil && l.menu.kind == "dir-find" && *draft != nil {
				d := *draft
				l.menu.items = ui.findDirItems(l, d.device, d.ov.Home, string(l.menu.query))
				l.menu.sel = 0
			}
		case "dir-up":
			if l.menu != nil && l.menu.kind == "dir-browse" && *draft != nil {
				for _, it := range l.menu.items {
					if it.op == "draft-browse-dir" && it.label == ".." {
						if sub, err := ui.browseDirMenu(l, (*draft).device, it.dir); err == nil {
							sub.parent = l.menu.parent
							l.menu, l.top = sub, 0
						}
						break
					}
				}
			}
		case "choose":
			next = ui.chooseItem(l, ov, curAgents, curDev, curDevName, curDevices, device, deviceName, agents, latest, draft, cmd.item, kick)
			switch cmd.item.op {
			case "quit":
				mu.Unlock()
				return screenNext{}, nil
			case "stop", "mode", "confirm-remove", "pin-folder", "use-signin", "switch-device":
				kick()
			}
		}
		if next.chat != nil || next.run != nil {
			mu.Unlock()
			return next, nil
		}
		draw()
		mu.Unlock()
	}
}

// openRow is Enter on a chat: a Covey chat opens on the chat screen, a saved session
// continues as a Covey chat there, and a session running in another terminal stays there.
func (ui *aiUI) openRow(l *agentList, device string, r aiRow) screenNext {
	switch r.kind {
	case "chat":
		return screenNext{chat: &chatOpen{device: device, info: r.chat}}
	case "saved":
		e := r.saved
		return screenNext{chat: &chatOpen{
			device: device,
			info:   agentchat.Info{Provider: e.Provider, Cwd: e.Cwd, Title: e.Title, Status: agentchat.StatusStarting},
			create: &agentchat.CreateRequest{Provider: e.Provider, Cwd: e.Cwd, Resume: e.NativeID, Title: e.Title},
		}}
	}
	if err := openProblem(r); err != nil {
		l.msg = err.Error()
	}
	return screenNext{}
}

// actionsMenu is what Tab offers for the selected entry and the whole list.
func (ui *aiUI) actionsMenu(l *agentList, ov aiOverview, agents []agentchat.ProviderStatus, device, deviceName string, devices []agentchat.HubDevice) *listMenu {
	m := &listMenu{title: "Menu"}
	e, _ := l.selected()
	dir := ""
	isQuickSel := false
	switch {
	case e.kind == entRow:
		if groupKey(e.row) == quickGroup {
			isQuickSel = true
		} else {
			dir = e.row.cwd
		}
	case e.kind == entFolder || e.kind == entMore:
		if e.group.key == quickGroup {
			isQuickSel = true
		} else {
			dir = e.group.dir
		}
	}
	if dir != "" && (device != "" || isDirLocal(dir)) {
		name, _ := l.groupName(&chatGroup{key: dir, dir: dir})
		m.items = append(m.items, menuItem{label: "New chat in " + name, op: "new", dir: dir})
	} else {
		m.items = append(m.items, menuItem{label: "New chat…", op: "new", dir: ui.cwd})
	}
	m.items = append(m.items, menuItem{label: "New quick chat", right: "temporary folder", op: "new-quick", quick: true})
	if len(devices) > 0 {
		m.items = append(m.items, menuItem{label: "Switch device", right: firstNonEmptyString(deviceName, ov.Host, "This device"), op: "devices"})
	}
	m.items = append(m.items, menuItem{label: "Accounts & limits", op: "accounts"})
	if !isQuickSel && dir != "" {
		pinLabel := "Pin folder"
		if l.pinned[filepath.Clean(dir)] {
			pinLabel = "Unpin folder"
		}
		m.items = append(m.items, menuItem{label: pinLabel, op: "pin-folder", dir: dir, enabled: !l.pinned[filepath.Clean(dir)]})
	}
	if device == "" && e.kind == entRow && (e.row.kind == "chat" || e.row.kind == "saved") {
		if p, err := findAgent(agents, agentFamily(e.row.agent)); err == nil {
			r := e.row
			m.items = append(m.items, menuItem{label: "Open in " + p.Name + "'s own CLI", op: "cli", row: &r})
		}
	}
	if e.kind == entRow && e.row.kind == "chat" && isActive(e.row) {
		m.items = append(m.items, menuItem{label: "Stop this chat", right: e.row.chat.Status, op: "stop", chat: e.row.chat.ID})
	}
	if e.kind == entRow && e.row.kind == "chat" {
		m.items = append(m.items, menuItem{label: "Remove chat", op: "remove-chat", chat: e.row.chat.ID, value: firstNonEmptyString(oneLine(e.row.title), e.row.chat.ID)})
	}
	m.items = append(m.items, menuItem{label: "Show every folder", op: "unfold"}, menuItem{label: "Hide every folder", op: "fold"})
	if l.mode != "" {
		other := agentchat.ModeUnattended
		if l.mode == agentchat.ModeUnattended {
			other = agentchat.ModeAttended
		}
		m.items = append(m.items, menuItem{label: "Switch agents to " + other, right: "now " + l.mode, op: "mode", mode: other})
	}
	m.items = append(m.items, menuItem{label: "Quit", op: "quit"})
	return m
}

func isDirLocal(dir string) bool {
	st, err := os.Stat(dir)
	return err == nil && st.IsDir()
}

// chooseItem acts on a menu choice; what needs the terminal or the chat screen comes back.
func (ui *aiUI) chooseItem(l *agentList, ov aiOverview, agents []agentchat.ProviderStatus, curDev, curDevName string, devices []agentchat.HubDevice, device, deviceName *string, curAgents *[]agentchat.ProviderStatus, latest *aiOverview, draft **newChatDraft, it menuItem, kick func()) screenNext {
	refreshDraftMenu := func() {
		if *draft == nil {
			return
		}
		m := ui.newChatMenu(l, devices, *draft)
		l.menu, l.top = m, 0
	}
	switch it.op {
	case "new", "new-quick":
		dir := it.dir
		if it.quick || curDev != "" && dir == ui.cwd {
			dir = ""
		}
		*draft = initNewChatDraft(ov, agents, curDev, curDevName, dir, it.quick)
		l.menu = nil
		l.openMenu(ui.newChatMenu(l, devices, *draft))
	case "draft-start":
		if *draft == nil {
			return screenNext{}
		}
		d := *draft
		if !d.quick && d.dir == "" {
			l.msg = "Pick a folder or Quick chat first."
			return screenNext{}
		}
		l.menu = nil
		req := d.toRequest()
		return screenNext{chat: &chatOpen{
			device: d.device,
			info:   d.toInitialInfo(),
			create: &req,
		}}
	case "draft-location":
		if *draft != nil {
			l.openMenu(ui.locationMenu(l, *draft))
		}
	case "draft-set-dir":
		if *draft != nil {
			(*draft).quick = it.quick
			if it.quick {
				(*draft).dir = ""
			} else {
				(*draft).dir = it.dir
			}
			refreshDraftMenu()
		}
	case "draft-browse-dir":
		if *draft != nil {
			sub, err := ui.browseDirMenu(l, (*draft).device, it.dir)
			if err != nil {
				l.msg = "Could not open folder: " + err.Error()
				return screenNext{}
			}
			if l.menu != nil && l.menu.kind == "dir-browse" {
				sub.parent = l.menu.parent
				l.menu, l.top = sub, 0
			} else {
				l.openMenu(sub)
			}
		}
	case "draft-find-dir":
		if *draft != nil {
			d := *draft
			m := &listMenu{
				title:       "Find folder",
				kind:        "dir-find",
				searchable:  true,
				placeholder: "type folder name or ~/path",
				items:       ui.findDirItems(l, d.device, d.ov.Home, ""),
			}
			l.openMenu(m)
		}
	case "draft-agent":
		if *draft != nil {
			d := *draft
			m := &listMenu{title: "Agent"}
			for i, a := range d.agents {
				right := ""
				if list, _ := signIns(d.ov, a.ID); len(list) > 1 {
					right = strconv.Itoa(len(list)) + " sign-ins"
				}
				if a.ID == d.provider {
					m.sel = i
					right = strings.TrimSpace(right + " •")
				}
				m.items = append(m.items, menuItem{label: a.Name, right: right, op: "draft-set-agent", agent: a.ID})
			}
			l.openMenu(m)
		}
	case "draft-set-agent":
		if *draft != nil {
			(*draft).setProvider(it.agent)
			refreshDraftMenu()
		}
	case "draft-account":
		if *draft != nil {
			d := *draft
			list, _ := signIns(d.ov, d.provider)
			limits := ui.limitsTextFor(d.device, false)
			m := &listMenu{title: d.providerName() + " sign-in"}
			for i, a := range list {
				right := limits[d.provider+"/"+a.id]
				if a.id == d.account {
					m.sel = i
					right = strings.TrimSpace(right + " •")
				}
				m.items = append(m.items, menuItem{label: a.label, right: right, op: "draft-set-account", account: a.id})
			}
			l.openMenu(m)
		}
	case "draft-set-account":
		if *draft != nil {
			(*draft).setAccount(it.account)
			refreshDraftMenu()
		}
	case "draft-model":
		if *draft != nil {
			d := *draft
			m := &listMenu{title: "Model"}
			models := d.knownModels()
			for i, o := range models {
				right := ""
				if len(o.Efforts) > 0 {
					right = strings.Join(o.Efforts, "/")
				}
				if o.ID == d.model {
					m.sel = i
					right = strings.TrimSpace(right + " •")
				}
				m.items = append(m.items, menuItem{label: firstNonEmptyString(o.Name, o.ID), right: right, op: "draft-set-model", value: o.ID})
			}
			if len(m.items) == 0 {
				m.items = append(m.items, menuItem{label: firstNonEmptyString(d.model, "Default model"), right: "•", op: "draft-set-model", value: d.model})
			}
			l.openMenu(m)
		}
	case "draft-set-model":
		if *draft != nil {
			(*draft).setModel(it.value)
			refreshDraftMenu()
		}
	case "draft-effort":
		if *draft != nil {
			d := *draft
			m := &listMenu{title: "Effort"}
			for i, e := range d.modelEfforts() {
				right := ""
				if e == d.effort {
					m.sel, right = i, "•"
				}
				m.items = append(m.items, menuItem{label: e, right: right, op: "draft-set-effort", value: e})
			}
			l.openMenu(m)
		}
	case "draft-set-effort":
		if *draft != nil {
			(*draft).effort = it.value
			refreshDraftMenu()
		}
	case "draft-mode":
		if *draft != nil {
			d := *draft
			m := &listMenu{title: "Permissions"}
			for i, o := range d.ov.Modes[d.provider] {
				right := ""
				if isYoloMode(o.ID, o.Name) {
					right = "no prompts"
				}
				if o.ID == d.mode {
					m.sel = i
					right = strings.TrimSpace(right + " •")
				}
				name := o.Name
				if isDefaultWord(name) {
					name = "Ask"
				}
				m.items = append(m.items, menuItem{label: name, right: right, op: "draft-set-mode", value: o.ID})
			}
			l.openMenu(m)
		}
	case "draft-set-mode":
		if *draft != nil {
			(*draft).mode = it.value
			refreshDraftMenu()
		}
	case "draft-interaction":
		if *draft != nil {
			d := *draft
			m := &listMenu{title: "Questions"}
			for i, opt := range []menuItem{
				{label: "Follow the device", value: ""},
				{label: "Attended", right: "waits for you", value: agentchat.ModeAttended},
				{label: "Unattended", right: "picks the default", value: agentchat.ModeUnattended},
			} {
				opt.op = "draft-set-interaction"
				if opt.value == d.interaction {
					m.sel = i
					opt.right = strings.TrimSpace(opt.right + " •")
				}
				m.items = append(m.items, opt)
			}
			l.openMenu(m)
		}
	case "draft-set-interaction":
		if *draft != nil {
			(*draft).interaction = it.value
			refreshDraftMenu()
		}
	case "draft-loop":
		if *draft != nil {
			(*draft).loop = !(*draft).loop
			refreshDraftMenu()
		}
	case "draft-failover":
		if *draft != nil {
			(*draft).failover = !(*draft).failover
			refreshDraftMenu()
		}
	case "draft-device":
		if *draft != nil {
			l.openMenu(ui.devicesMenu("Device for new chat", "draft-set-device", (*draft).device, devices))
		}
	case "draft-set-device":
		if *draft != nil {
			var remoteOv aiOverview
			if err := ui.c.call(it.value, http.MethodGet, agentchat.Prefix, nil, &remoteOv); err != nil {
				l.msg = "Could not reach device: " + err.Error()
				return screenNext{}
			}
			provs := terminalAgents(remoteOv.Providers)
			if len(provs) == 0 {
				l.msg = "No agent CLI is installed on that device."
				return screenNext{}
			}
			devName := ""
			if it.value != "" {
				devName = firstNonEmptyString(remoteOv.Host, it.label)
			}
			dir := ""
			if it.value == "" {
				dir = ui.cwd
			}
			*draft = initNewChatDraft(remoteOv, provs, it.value, devName, dir, (*draft).quick)
			refreshDraftMenu()
		}
	case "draft-cli":
		if *draft != nil && (*draft).device == "" {
			d := *draft
			p, err := findAgent(d.agents, d.provider)
			if err != nil {
				l.msg = err.Error()
				return screenNext{}
			}
			l.menu = nil
			yolo := isYoloMode(d.mode, d.modeLabel())
			return screenNext{run: func() error {
				_, err := ui.launch(p, d.account, "", d.dir, yolo, "", map[string]bool{}, true)
				return err
			}}
		}
	case "devices":
		l.openMenu(ui.devicesMenu("Device", "switch-device", curDev, devices))
	case "switch-device":
		var remoteOv aiOverview
		if err := ui.c.call(it.value, http.MethodGet, agentchat.Prefix, nil, &remoteOv); err != nil {
			l.msg = "Could not reach device: " + err.Error()
			return screenNext{}
		}
		*device = it.value
		if it.value == "" {
			*deviceName = ""
		} else {
			*deviceName = firstNonEmptyString(remoteOv.Host, it.label)
		}
		*latest = remoteOv
		if provs := terminalAgents(remoteOv.Providers); len(provs) > 0 {
			*curAgents = provs
		}
		l.menu = nil
		l.setPinned(remoteOv.PinnedFolders)
		l.setData(ui.rows(remoteOv, *curAgents, agentchat.HistoryResult{}), firstNonEmptyString(remoteOv.Host, *deviceName), "")
		kick()
	case "accounts":
		l.openMenu(ui.accountsMenu(curDev, ov))
	case "use-signin":
		l.menu = nil
		if err := ui.c.call(curDev, http.MethodPost, agentchat.Prefix+"/signins/use",
			map[string]string{"provider": it.agent, "account": it.account}, nil); err != nil {
			l.msg = "Could not switch sign-in: " + err.Error()
		} else {
			l.msg = "Terminals now use " + it.label + "."
		}
	case "pin-folder":
		l.menu = nil
		if err := ui.c.call(curDev, http.MethodPost, agentchat.Prefix+"/folders/pin",
			map[string]any{"path": it.dir, "pinned": it.enabled}, nil); err != nil {
			l.msg = "Could not update pin: " + err.Error()
		} else {
			l.pinned[filepath.Clean(it.dir)] = it.enabled
			l.build()
		}
	case "remove-chat":
		l.openMenu(&listMenu{title: "Remove " + fitWidth(it.value, 24) + "?", items: []menuItem{
			{label: "Remove chat", right: "cannot be undone", op: "confirm-remove", chat: it.chat},
			{label: "Cancel", op: "cancel-menu"},
		}})
	case "confirm-remove":
		l.menu = nil
		if err := ui.c.call(curDev, http.MethodDelete, agentchat.Prefix+"/sessions/"+it.chat, nil, nil); err != nil {
			l.msg = "Could not remove chat: " + err.Error()
		}
	case "cancel-menu":
		l.menu = nil
	case "cli":
		l.menu = nil
		r := *it.row
		if err := openProblem(r); err != nil {
			l.msg = err.Error()
			return screenNext{}
		}
		return screenNext{run: func() error { return ui.open(ov, agents, r) }}
	case "stop":
		l.menu = nil
		if err := ui.c.call(curDev, http.MethodPost, agentchat.Prefix+"/sessions/"+it.chat+"/stop", nil, nil); err != nil {
			l.msg = "Could not stop the chat: " + err.Error()
		}
	case "mode":
		l.menu = nil
		if err := ui.c.call(curDev, http.MethodPost, agentchat.Prefix+"/mode", map[string]string{"mode": it.mode}, nil); err != nil {
			l.msg = "Could not switch the agents: " + err.Error()
		} else {
			l.mode = it.mode
		}
	case "fold", "unfold":
		l.menu = nil
		for _, e := range l.entries {
			if e.kind == entFolder {
				l.open[e.group.key] = it.op == "unfold"
			}
		}
		l.build()
	}
	return screenNext{}
}

// newChatRequest starts a chat as the app's New chat does: the model and effort last used
// with the sign-in (else the agent's), never "default", and its last permission mode, else
// YOLO, else the agent's first.
func newChatRequest(ov aiOverview, provider, account, dir string) agentchat.CreateRequest {
	req := agentchat.CreateRequest{Provider: provider, Cwd: dir, Account: account}
	key := provider
	if account != "" {
		key += "/" + account
	}
	exact, prov := ov.LastChoices[key], ov.LastChoices[provider]
	known, own := ov.KnownModels[key]
	if own = own && len(known.Models) > 0; !own {
		known = ov.KnownModels[provider]
	}
	// Another profile's models may not be offered here (a free and a paid plan). Claude Code also
	// takes full model names that its list leaves out.
	offered := func(m string, typed bool) bool {
		return !own || typed && strings.HasPrefix(provider, "claude") ||
			slices.ContainsFunc(known.Models, func(o agentchat.Option) bool { return o.ID == strings.TrimSpace(m) })
	}
	// The profile's own default comes before what another profile used last.
	models, levels := []string{exact.Model, prov.Model, known.Model}, []string{exact.Effort, prov.Effort, known.Effort}
	if own {
		models, levels = []string{exact.Model, known.Model, prov.Model}, []string{exact.Effort, known.Effort, prov.Effort}
	}
	for i, m := range models {
		if !isDefaultWord(m) && offered(m, i == 0) {
			req.Model = strings.TrimSpace(m)
			break
		}
	}
	if req.Model == "" {
		for _, o := range known.Models {
			if !isDefaultWord(o.ID) {
				req.Model = o.ID
				break
			}
		}
	}
	var efforts []string
	for _, o := range known.Models {
		if o.ID == req.Model {
			efforts = o.Efforts
		}
	}
	for _, e := range levels {
		if !isDefaultWord(e) && (len(efforts) == 0 || slices.Contains(efforts, e)) {
			req.Effort = strings.TrimSpace(e)
			break
		}
	}
	if req.Effort == "" && slices.Contains(efforts, "high") {
		req.Effort = "high"
	}
	modes := ov.Modes[provider]
	has := func(id string) bool {
		for _, m := range modes {
			if id != "" && m.ID == id {
				return true
			}
		}
		return false
	}
	cands := []string{exact.Mode}
	if ov.LastProfile != nil && ov.LastProfile.Provider == provider {
		cands = append(cands, ov.LastProfile.Mode)
	}
	cands = append(cands, prov.Mode)
	for _, m := range modes {
		if isYoloMode(m.ID, m.Name) {
			cands = append(cands, m.ID)
			break
		}
	}
	if len(modes) > 0 {
		cands = append(cands, modes[0].ID)
	}
	for _, c := range cands {
		if has(c) {
			req.Mode = c
			break
		}
	}
	return req
}
