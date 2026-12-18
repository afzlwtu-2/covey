// Runs the full-screen `covey agents` list in a real terminal: raw keys, taps and wheel turns, a refresh in the background, menus for new chats and rare actions, Covey chats opened on Covey's own chat screen, and leaving the screen while an agent's own CLI runs in it.
package main

import (
	"errors"
	"net/http"
	"os"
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
		mu     sync.Mutex
		shown  bool // the screen is up, so refreshes may draw
		saved  agentchat.HistoryResult
		latest = ov
		timer  noticeTimer
	)
	// Saved sessions usually come from the agent's cache at once; wait a moment for them so
	// the first screen is whole, then let the refresh bring them.
	got := make(chan agentchat.HistoryResult, 1)
	go func() { got <- ui.savedSessions() }()
	select {
	case saved = <-got:
	case <-time.After(300 * time.Millisecond):
	}
	l.setData(ui.rows(ov, agents, saved), ov.Host, "")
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
			var o aiOverview
			if err := ui.c.call("", http.MethodGet, agentchat.Prefix, nil, &o); err == nil {
				var dm struct{ Mode string }
				_ = ui.c.call("", http.MethodGet, agentchat.Prefix+"/mode", nil, &dm)
				var h agentchat.HistoryResult
				fresh := time.Since(lastSaved) > savedRefresh
				if fresh {
					h, lastSaved = ui.savedSessions(), time.Now()
				}
				mu.Lock() // saved is shared with an older refresh that may still be finishing
				latest = o
				if fresh {
					saved = h
				}
				l.setData(ui.rows(o, agents, saved), o.Host, dm.Mode)
				draw()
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
		next, err := ui.screenKeys(l, &mu, draw, kick, agents, &latest)
		mu.Lock()
		shown = false
		close(stop)
		mu.Unlock()
		if err != nil {
			sio.leave()
			return err
		}
		if next.chat != nil {
			// The chat screen draws on the same screen, so nothing flashes in between.
			run, err := ui.chatScreen(sio, *next.chat, cli)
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
func (ui *aiUI) screenKeys(l *agentList, mu *sync.Mutex, draw, kick func(), agents []agentchat.ProviderStatus, latest *aiOverview) (screenNext, error) {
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
		var next screenNext
		switch cmd.op {
		case "quit":
			mu.Unlock()
			return screenNext{}, nil
		case "":
		case "refresh":
			kick()
		case "open":
			next = ui.openRow(l, cmd.row)
		case "new":
			next = ui.newChatStep(l, ov, agents, menuItem{op: "new", dir: cmd.dir})
		case "menu":
			l.openMenu(ui.actionsMenu(l, agents))
		case "choose":
			next = ui.chooseItem(l, ov, agents, cmd.item)
			switch cmd.item.op {
			case "quit":
				mu.Unlock()
				return screenNext{}, nil
			case "stop", "mode":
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
func (ui *aiUI) openRow(l *agentList, r aiRow) screenNext {
	switch r.kind {
	case "chat":
		return screenNext{chat: &chatOpen{info: r.chat}}
	case "saved":
		e := r.saved
		return screenNext{chat: &chatOpen{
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
func (ui *aiUI) actionsMenu(l *agentList, agents []agentchat.ProviderStatus) *listMenu {
	m := &listMenu{title: "Menu"}
	e, _ := l.selected()
	dir := ""
	switch {
	case e.kind == entRow:
		dir = e.row.cwd
		if isQuickDir(dir) {
			dir = ""
		}
	case e.kind == entFolder || e.kind == entMore:
		dir = e.group.dir
	}
	if dir != "" {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			name, _ := l.groupName(&chatGroup{key: dir, dir: dir})
			m.items = append(m.items, menuItem{label: "New chat in " + name, op: "new", dir: dir})
		}
	}
	if e.kind == entRow && (e.row.kind == "chat" || e.row.kind == "saved") {
		if p, err := findAgent(agents, agentFamily(e.row.agent)); err == nil {
			r := e.row
			m.items = append(m.items, menuItem{label: "Open in " + p.Name + "'s own CLI", op: "cli", row: &r})
		}
	}
	if e.kind == entRow && e.row.kind == "chat" && isActive(e.row) {
		m.items = append(m.items, menuItem{label: "Stop this chat", right: e.row.chat.Status, op: "stop", chat: e.row.chat.ID})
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

// chooseItem acts on a menu choice; what needs the terminal or the chat screen comes back.
func (ui *aiUI) chooseItem(l *agentList, ov aiOverview, agents []agentchat.ProviderStatus, it menuItem) screenNext {
	switch it.op {
	case "new", "agent", "account":
		return ui.newChatStep(l, ov, agents, it)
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
		if err := ui.c.call("", http.MethodPost, agentchat.Prefix+"/sessions/"+it.chat+"/stop", nil, nil); err != nil {
			l.msg = "Could not stop the chat: " + err.Error()
		}
	case "mode":
		l.menu = nil
		if err := ui.c.call("", http.MethodPost, agentchat.Prefix+"/mode", map[string]string{"mode": it.mode}, nil); err != nil {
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

// newChatStep walks a new chat through its choices on the screen: the agent (when more than
// one is installed), then the sign-in (when it has several), then starts it as a Covey chat
// in dir with the model, effort and permissions last used with that sign-in.
func (ui *aiUI) newChatStep(l *agentList, ov aiOverview, agents []agentchat.ProviderStatus, it menuItem) screenNext {
	if it.op == "new" {
		if len(agents) == 1 {
			it.agent, it.op = agents[0].ID, "agent"
		} else {
			name, _ := l.groupName(&chatGroup{key: it.dir, dir: it.dir})
			m := &listMenu{title: "New chat in " + name}
			for _, a := range agents {
				right := ""
				if list, _ := signIns(ov, a.ID); len(list) > 1 {
					right = strconv.Itoa(len(list)) + " sign-ins"
				}
				m.items = append(m.items, menuItem{label: a.Name, right: right, op: "agent", agent: a.ID, dir: it.dir})
			}
			l.openMenu(m)
			return screenNext{}
		}
	}
	p, err := findAgent(agents, it.agent)
	if err != nil {
		l.msg = err.Error()
		return screenNext{}
	}
	if it.op == "agent" {
		list, def := signIns(ov, p.ID)
		if len(list) > 1 {
			limits := ui.limitsText(false)
			m := &listMenu{title: p.Name + " sign-in", sel: def - 1}
			for _, a := range list {
				right := limits[p.ID+"/"+a.id]
				if a.active {
					right = strings.TrimSpace(right + " •")
				}
				m.items = append(m.items, menuItem{label: a.label, right: right, op: "account", agent: p.ID, account: a.id, dir: it.dir})
			}
			l.openMenu(m)
			return screenNext{}
		}
		it.account = list[def-1].id
	}
	l.menu = nil
	req := newChatRequest(ov, p.ID, it.account, it.dir)
	return screenNext{chat: &chatOpen{
		info:   agentchat.Info{Provider: p.ID, Cwd: it.dir, Account: it.account, Model: req.Model, Effort: req.Effort, Mode: req.Mode, Status: agentchat.StatusStarting},
		create: &req,
	}}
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
	known, ok := ov.KnownModels[key]
	if !ok {
		known = ov.KnownModels[provider]
	}
	for _, m := range []string{exact.Model, prov.Model, known.Model} {
		if !isDefaultWord(m) {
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
	for _, e := range []string{exact.Effort, prov.Effort, known.Effort} {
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
