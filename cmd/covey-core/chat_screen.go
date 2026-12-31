//go:build !slim || agents || mcp

// Runs a Covey chat on the terminal through the running agent's chat API (STATE/chat.sock, or /peer/<id>/ for another device's chat), as the app's chat screen does: it starts or opens the chat, follows the live events long poll, loads earlier pages, sends messages, answers, settings and stops, and goes back to the list or on to the agent's own CLI.
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"covey/internal/agentchat"
)

// chatOpen says which chat the screen shows: an existing one (info.ID), or one to start
// (create) whose info is what is known so far.
type chatOpen struct {
	device string
	info   agentchat.Info
	create *agentchat.CreateRequest
}

// chatSession is one chat's view and the lock every goroutine that touches it takes. It
// outlives the screen while `covey agents` runs, so reopening the chat shows it at once.
type chatSession struct {
	mu        sync.Mutex
	v         *chatView
	shown     bool
	out       io.Writer
	size      func() (int, int)
	timer     noticeTimer
	lastKey   time.Time
	interrupt func() // ends the running poll, which starts again at once
	gen       int    // bumped each time the chat opens; an older follower stops
}

// noticeTimer clears a screen's one-off message 4 seconds after it first shows.
type noticeTimer struct{ timed string }

// arm starts the timer for msg when it is new; clear runs under mu.
func (t *noticeTimer) arm(msg string, mu *sync.Mutex, clear func(msg string)) {
	if msg == "" || msg == t.timed {
		return
	}
	t.timed = msg
	time.AfterFunc(messageTime, func() {
		mu.Lock()
		defer mu.Unlock()
		clear(msg)
		if t.timed == msg {
			t.timed = ""
		}
	})
}

// draw paints the chat; the caller holds mu.
func (s *chatSession) draw() {
	if !s.shown {
		return
	}
	w, h := s.size()
	s.v.width, s.v.height = max(w, 20), max(h, 6)
	lines, cur := s.v.render()
	paintScreen(s.out, lines, s.v.width, cur)
	s.timer.arm(s.v.msg, &s.mu, func(m string) {
		if s.v.msg == m && s.shown {
			s.v.msg = ""
			s.draw()
		}
	})
}

// Chat screen timings; tests shorten them.
var (
	chatPollWait  = 25                     // seconds a long poll waits for news
	chatSlowAfter = 300 * time.Millisecond // a loading line shows only after this
)

// chatScreen shows a chat on the screen (already entered) until the owner goes back. It
// returns what to run off the screen (the agent's own CLI) or nil to go back to the list.
// cli, when set, says how to continue a chat in its agent's CLI.
func (ui *aiUI) chatScreen(sio screenIO, open chatOpen, cli func(agentchat.Info) (func() error, error)) (func() error, error) {
	if ui.chats == nil {
		ui.chats = map[string]*chatSession{}
	}
	s := ui.chats[open.device+"|"+open.info.ID]
	if open.info.ID == "" || s == nil {
		s = &chatSession{v: newChatView(ui.color, ui.home, open.device)}
		s.v.info = open.info
	}
	v := s.v
	device := open.device
	ctx, cancel := context.WithCancel(context.Background())
	stop := make(chan struct{})

	s.mu.Lock()
	s.out, s.size, s.shown, s.lastKey = ui.out, sio.size, true, time.Now()
	s.gen++
	gen := s.gen
	v.msg, v.armed, v.cliOK = "", false, cli != nil
	s.draw()
	s.mu.Unlock()
	time.AfterFunc(chatSlowAfter, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !v.loaded && s.shown {
			v.slow = true
			s.draw()
		}
	})
	screenSignals(stop, func() {
		s.mu.Lock()
		s.draw()
		s.mu.Unlock()
	}, func() {
		s.mu.Lock()
		s.shown = false
		sio.leave()
	})
	// The time and the spinner move once a second while something counts.
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				s.mu.Lock()
				i := v.info
				if v.working() || i.Retrying > 0 || i.QuotaWait > 0 || i.AgentRetry > 0 || v.timerRuns() {
					s.draw()
				}
				s.mu.Unlock()
			}
		}
	}()
	go ui.followChat(ctx, s, open, gen)

	var next func() error
	for {
		k, err := readKey(ui.in)
		if err != nil {
			break // input closed
		}
		if k.name == "" {
			continue
		}
		s.mu.Lock()
		if time.Since(s.lastKey) >= 2*time.Minute && s.interrupt != nil {
			s.interrupt() // the owner is back: poll again as present
		}
		s.lastKey = time.Now()
		entered := v.answering()
		cmd := v.key(k)
		if v.stopTimer(entered) && cmd.op != "answer" {
			go ui.chatAct(s, device, v.info.ID, chatCmd{op: "typing"})
		}
		done := false
		switch cmd.op {
		case "":
		case "back":
			done = true
		case "cli":
			if cli == nil {
				v.msg = "This chat cannot open in its agent's own CLI here."
				break
			}
			run, err := cli(v.info)
			if err != nil {
				v.msg = err.Error()
				break
			}
			next, done = run, true
		case "open-url":
			if err := openBrowserURL(cmd.text); err != nil {
				v.msg = err.Error()
			} else {
				v.msg = "Opened link."
			}
		case "open-chat": // a background chat, or the chat that started it
			delete(ui.chats, device+"|"+v.info.ID)
			v.switchTo(agentchat.Info{ID: cmd.item, Cwd: v.info.Cwd})
			if s.interrupt != nil {
				s.interrupt()
			}
		case "refresh":
			v.seq = 0
			if s.interrupt != nil {
				s.interrupt()
			}
		default:
			if cmd.op == "edit-queued" {
				if i := v.find(cmd.item); i >= 0 {
					cmd.text = v.items[i].Text
				}
			}
			go ui.chatAct(s, device, v.info.ID, cmd)
		}
		if done {
			s.mu.Unlock()
			break
		}
		s.draw()
		s.startOlder(ui, ctx, device)
		s.mu.Unlock()
	}
	s.mu.Lock()
	s.shown = false
	close(stop)
	cancel()
	v.sel, v.menu = "", nil
	if id := v.info.ID; id != "" {
		ui.chats[device+"|"+id] = s
	}
	s.mu.Unlock()
	return next, nil
}

// followChat starts the chat when it is new, then follows its events until ctx ends.
func (ui *aiUI) followChat(ctx context.Context, s *chatSession, open chatOpen, gen int) {
	v, device := s.v, open.device
	if open.create != nil {
		var info agentchat.Info
		err := ui.c.callCtx(ctx, device, http.MethodPost, agentchat.Prefix+"/sessions", open.create, &info)
		s.mu.Lock()
		if err != nil {
			if ctx.Err() == nil {
				v.connErr = ""
				v.loaded, v.gone = true, false
				v.msg = "Could not start the chat: " + err.Error()
				v.info.Status = agentchat.StatusError
				v.info.Error = "The chat did not start: " + err.Error()
				s.draw()
			}
			s.mu.Unlock()
			return
		}
		v.info = info
		s.draw()
		s.mu.Unlock()
	}
	var dm struct{ Mode string }
	if ui.c.callCtx(ctx, device, http.MethodGet, agentchat.Prefix+"/mode", nil, &dm) == nil {
		s.mu.Lock()
		v.deviceMode = dm.Mode
		s.draw()
		s.mu.Unlock()
	}
	backoff := time.Second
	for ctx.Err() == nil {
		s.mu.Lock()
		id, seq := v.info.ID, v.seq
		active := time.Since(s.lastKey) < 2*time.Minute
		pctx, pcancel := context.WithCancel(ctx)
		s.interrupt = pcancel
		s.mu.Unlock()
		wait := chatPollWait
		if seq == 0 {
			wait = 0
		}
		q := url.Values{"after": {strconv.FormatInt(seq, 10)}, "wait": {strconv.Itoa(wait)}, "active": {map[bool]string{true: "1", false: "0"}[active]}}
		if device != "" {
			q.Set("keep", "60") // another device's chat opens with its recent part (saves data)
		}
		var ev agentchat.Events
		err := ui.c.callCtx(pctx, device, http.MethodGet, agentchat.Prefix+"/sessions/"+url.PathEscape(id)+"/events?"+q.Encode(), nil, &ev)
		interrupted := pctx.Err() != nil
		pcancel()
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		if s.gen != gen { // the chat was closed and opened again meanwhile
			s.mu.Unlock()
			return
		}
		switch {
		case interrupted, v.info.ID != id: // polls again, for the chat now on screen
		case err != nil && isCode(err, "chat_gone"):
			v.gone, v.loaded = true, true
			s.draw()
			s.mu.Unlock()
			return
		case err != nil:
			v.connErr = err.Error()
			v.loaded = v.loaded || len(v.items) > 0
			s.draw()
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, 10*time.Second)
			continue
		default:
			backoff = time.Second
			v.connErr = ""
			before, first, previousNext := v.info.Status, !v.loaded, v.info.Next
			v.apply(ev)
			if nextID := v.info.Next; !first && nextID != "" && nextID != previousNext && nextID != v.info.ID {
				// Follow a sign-in or failover handoff to the replacement chat in place.
				v.switchTo(agentchat.Info{ID: nextID, Cwd: v.info.Cwd})
				s.draw()
				s.mu.Unlock()
				continue
			}
			// A chat the owner sees has been read: when it opens unread, and when a turn ends
			// while it is on screen.
			ended := before != v.info.Status && (v.info.Status == agentchat.StatusIdle || v.info.Status == agentchat.StatusWaiting)
			if ev.Info != nil && v.info.Unread && (first || ended) {
				go func() {
					_ = ui.c.callCtx(ctx, device, http.MethodPost, agentchat.Prefix+"/sessions/"+url.PathEscape(id)+"/read", struct{}{}, nil)
				}()
			}
			v.resetDock(v.openRequest())
			s.draw()
			s.startOlder(ui, ctx, device)
		}
		s.mu.Unlock()
	}
}

// startOlder loads the page before the first item when the owner scrolled near it; the
// caller holds mu.
func (s *chatSession) startOlder(ui *aiUI, ctx context.Context, device string) {
	v := s.v
	if !s.shown || !v.needOlder() {
		return
	}
	v.loadingOlder = true
	first, id := v.items[0].ID, v.info.ID
	go func() {
		t := time.AfterFunc(chatSlowAfter, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if v.loadingOlder {
				v.slowOlder = true
				s.draw()
			}
		})
		limit := "100"
		if device != "" {
			limit = "30"
		}
		var page struct {
			Items []agentchat.Item `json:"items"`
			More  bool             `json:"more"`
		}
		err := ui.c.callCtx(ctx, device, http.MethodGet, agentchat.Prefix+"/sessions/"+url.PathEscape(id)+"/items?"+
			url.Values{"before": {first}, "limit": {limit}}.Encode(), nil, &page)
		t.Stop()
		s.mu.Lock()
		defer s.mu.Unlock()
		v.loadingOlder, v.slowOlder = false, false
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			v.msg = "Could not load earlier messages: " + err.Error()
		case v.find(first) >= 0: // the timeline was not read again meanwhile
			v.prepend(page.Items, page.More)
		}
		s.draw()
	}()
}

// chatAct sends one of the owner's actions to the agent; what fails is said in plain words.
func (ui *aiUI) chatAct(s *chatSession, device, id string, cmd chatCmd) {
	path := agentchat.Prefix + "/sessions/" + url.PathEscape(id)
	var err error
	what := ""
	switch cmd.op {
	case "send":
		what = "Could not send the message: "
		err = ui.c.call(device, http.MethodPost, path+"/prompt", map[string]any{"text": cmd.text, "now": cmd.now}, nil)
	case "typing": // stops an open question's timer; an older Covey has none
		_ = ui.c.call(device, http.MethodPost, path+"/typing", struct{}{}, nil)
	case "cancel":
		what = "Could not stop the turn: "
		err = ui.c.call(device, http.MethodPost, path+"/cancel", struct{}{}, nil)
	case "retry-now", "stop-all", "keep":
		what = map[string]string{"retry-now": "Could not send it again: ", "stop-all": "Could not stop everything: ", "keep": "Could not keep it: "}[cmd.op]
		err = ui.c.call(device, http.MethodPost, path+"/"+cmd.op, struct{}{}, nil)
	case "fetch-children":
		what = "Could not load the background chats: "
		var list []agentchat.Info
		if err = ui.c.call(device, http.MethodGet, path+"/children", nil, &list); err == nil {
			s.mu.Lock()
			m := &listMenu{title: "Background chats"}
			for _, i := range list {
				state := map[string]string{"working": "working", "waiting_for_owner": "waiting for you", "failed": "failed"}[agentchat.ChildState(i)]
				m.items = append(m.items, menuItem{label: i.Title, right: strings.Trim(agentShort(i.Provider)+" · "+state, " ·"), op: "open-chat", value: i.ID})
			}
			if len(m.items) == 0 {
				m.items = append(m.items, menuItem{label: "None left", disabled: true})
			}
			s.v.openMenu(m)
			s.draw()
			s.mu.Unlock()
		}
	case "answer":
		what = "Could not answer: "
		err = ui.c.call(device, http.MethodPost, path+"/answer", cmd.answer, nil)
	case "config":
		what = "Could not change the chat: "
		var info agentchat.Info
		if err = ui.c.call(device, http.MethodPost, path+"/config", cmd.config, &info); err == nil && info.ID == id {
			s.mu.Lock()
			cmds := s.v.info.Commands
			s.v.info = info
			if info.Commands == nil {
				s.v.info.Commands = cmds
			}
			s.draw()
			s.mu.Unlock()
		}
	case "queued", "edit-queued":
		what = "Could not change the queued message: "
		err = ui.c.call(device, http.MethodPost, path+"/queued/"+url.PathEscape(cmd.item),
			map[string]any{"remove": cmd.remove || cmd.op == "edit-queued", "now": cmd.now}, nil)
		if err == nil && cmd.op == "edit-queued" {
			// The message comes back into the box to edit and send again.
			s.mu.Lock()
			if now := s.v.comp.text(); now != "" {
				s.v.comp.set(cmd.text + "\n" + now)
			} else {
				s.v.comp.set(cmd.text)
			}
			s.draw()
			s.mu.Unlock()
		}
	case "fetch-mcp", "toggle-mcp":
		what = "Could not load MCP servers: "
		var res agentchat.MCPList
		if cmd.op == "toggle-mcp" {
			what = "Could not update MCP server: "
			err = ui.c.call(device, http.MethodPost, path+"/mcp", map[string]any{"name": cmd.item, "enabled": cmd.enabled}, &res)
		} else {
			err = ui.c.call(device, http.MethodGet, path+"/mcp", nil, &res)
		}
		if err == nil {
			s.mu.Lock()
			m := &listMenu{title: "MCP servers"}
			for _, sv := range res.Servers {
				right := sv.Status
				if len(sv.Tools) > 0 {
					right = strings.TrimSpace(right + " · " + strconv.Itoa(len(sv.Tools)) + " tools")
				}
				it := menuItem{label: sv.Name, right: right, value: sv.Name, enabled: !sv.Enabled}
				if res.CanToggle {
					it.op = "toggle-mcp"
				} else {
					it.disabled = true
				}
				m.items = append(m.items, it)
			}
			if len(m.items) == 0 {
				m.items = append(m.items, menuItem{label: firstNonEmptyString(res.Note, "No MCP servers configured"), disabled: true})
			}
			if s.v.menu != nil && s.v.menu.title == "MCP servers" {
				m.parent = s.v.menu.parent
				s.v.menu, s.v.menuTop = m, 0
			} else {
				s.v.openMenu(m)
			}
			s.draw()
			s.mu.Unlock()
		}
	case "fetch-instructions":
		what = "Could not load instruction files: "
		var res agentchat.Instructions
		err = ui.c.call(device, http.MethodGet, path+"/instructions", nil, &res)
		if err == nil {
			s.mu.Lock()
			m := &listMenu{title: "Instructions"}
			for _, f := range res.Files {
				right := f.Scope
				if f.Size > 0 {
					right = fmt.Sprintf("%s · %d B", f.Scope, f.Size)
				}
				m.items = append(m.items, menuItem{label: midPath(s.v.tilde(f.Path), max(s.v.width-20, 16)), right: right, disabled: true})
			}
			if len(m.items) == 0 {
				m.items = append(m.items, menuItem{label: firstNonEmptyString(res.Note, "No rule files found"), disabled: true})
			}
			s.v.openMenu(m)
			s.draw()
			s.mu.Unlock()
		}
	case "fetch-processes", "stop-proc":
		what = "Could not read background processes: "
		if cmd.op == "stop-proc" {
			what = "Could not stop process: "
			pid, _ := strconv.Atoi(cmd.item)
			err = ui.c.call(device, http.MethodPost, path+"/processes/stop", map[string]int{"pid": pid}, nil)
		}
		if err == nil {
			var res struct {
				Processes []struct {
					PID     int     `json:"pid"`
					Name    string  `json:"name"`
					Command string  `json:"command"`
					CPU     float64 `json:"cpu_percent"`
					RSS     int64   `json:"rss_bytes"`
				} `json:"processes"`
			}
			err = ui.c.call(device, http.MethodGet, path+"/processes", nil, &res)
			if err == nil {
				s.mu.Lock()
				m := &listMenu{title: "Processes (Enter stops)"}
				for _, p := range res.Processes {
					label := firstNonEmptyString(oneLine(p.Command), p.Name, "pid "+strconv.Itoa(p.PID))
					right := fmt.Sprintf("pid %d", p.PID)
					if p.RSS > 0 {
						right += fmt.Sprintf(" · %d MiB", p.RSS>>20)
					}
					m.items = append(m.items, menuItem{label: label, right: right, op: "stop-proc", value: strconv.Itoa(p.PID)})
				}
				if len(m.items) == 0 {
					m.items = append(m.items, menuItem{label: "No running background jobs", disabled: true})
				}
				if s.v.menu != nil && strings.HasPrefix(s.v.menu.title, "Processes") {
					m.parent = s.v.menu.parent
					s.v.menu, s.v.menuTop = m, 0
				} else {
					s.v.openMenu(m)
				}
				s.draw()
				s.mu.Unlock()
			}
		}
	case "fetch-limits":
		what = "Could not load usage limits: "
		var q struct {
			Quotas []agentchat.Quota `json:"quotas"`
		}
		err = ui.c.call(device, http.MethodGet, agentchat.Prefix+"/quota?accounts=1", nil, &q)
		if err == nil {
			s.mu.Lock()
			m := &listMenu{title: "Usage limits"}
			for _, x := range q.Quotas {
				label := firstNonEmptyString(x.Name, agentShort(x.Provider))
				right := agentchat.FormatLimits(x.Limits, "", time.Now(), false)
				if right == "" && x.Error != "" {
					right = oneLine(x.Error)
				}
				if x.Active {
					right = strings.TrimSpace(right + " •")
				}
				m.items = append(m.items, menuItem{label: label, right: right, disabled: true})
			}
			if len(m.items) == 0 {
				m.items = append(m.items, menuItem{label: "No usage limits reported yet", disabled: true})
			}
			s.v.openMenu(m)
			s.draw()
			s.mu.Unlock()
		}
	}
	if err == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" {
		what = "The chat has not started yet: "
	}
	s.v.msg = what + err.Error()
	if cmd.op == "send" && s.v.comp.empty() {
		s.v.comp.set(cmd.text) // nothing is lost
	}
	s.draw()
}
