// Runs the full-screen `covey agents` list in a real terminal: raw keys, taps and wheel turns, a refresh in the background, menus for new chats and rare actions, and leaving the screen while an agent's CLI runs in it.
package main

import (
	"bufio"
	"errors"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"

	"covey/internal/agentchat"
)

// screenIO is the terminal the list draws on; tests pass a fake one.
type screenIO struct {
	enter func() error // raw mode, alternate screen, mouse reports
	leave func()       // back to the normal screen and line mode
	size  func() (int, int)
}

// How often the open list asks the agent for changes.
var (
	screenRefresh = 4 * time.Second
	savedRefresh  = 60 * time.Second
	messageTime   = 4 * time.Second
)

// realScreen is in and out when both are a terminal that can draw a full screen.
func realScreen(in io.Reader, out io.Writer) (screenIO, bool) {
	fi, ok1 := in.(*os.File)
	fo, ok2 := out.(*os.File)
	if !ok1 || !ok2 || !term.IsTerminal(int(fi.Fd())) || !term.IsTerminal(int(fo.Fd())) || os.Getenv("TERM") == "dumb" {
		return screenIO{}, false
	}
	fd := int(fi.Fd())
	var old *term.State
	return screenIO{
		enter: func() error {
			st, err := term.MakeRaw(fd)
			if err != nil {
				return err
			}
			old = st
			// Alternate screen, no cursor, no line wrap, mouse and touch reports (SGR).
			_, err = io.WriteString(fo, "\x1b[?1049h\x1b[?25l\x1b[?7l\x1b[?1000h\x1b[?1006h")
			return err
		},
		leave: func() {
			_, _ = io.WriteString(fo, "\x1b[?1006l\x1b[?1000l\x1b[?7h\x1b[?25h\x1b[?1049l")
			if old != nil {
				_ = term.Restore(fd, old)
				old = nil
			}
		},
		size: func() (int, int) {
			if w, h, err := term.GetSize(int(fo.Fd())); err == nil && w > 0 && h > 0 {
				return w, h
			}
			return 40, 24
		},
	}, true
}

// readKey reads one key from a terminal in raw mode. An escape sequence arrives in one
// write, so a lone Esc is an Esc byte with nothing buffered after it.
func readKey(in *bufio.Reader) (tkey, error) {
	r, _, err := in.ReadRune()
	if err != nil {
		return tkey{}, err
	}
	switch r {
	case '\r', '\n':
		return tkey{name: "enter"}, nil
	case '\t':
		return tkey{name: "tab"}, nil
	case 0x7f, 0x08:
		return tkey{name: "bs"}, nil
	case 0x03:
		return tkey{name: "ctrl-c"}, nil
	case 0x04:
		return tkey{name: "ctrl-d"}, nil
	case 0x0e:
		return tkey{name: "down"}, nil // Ctrl-N
	case 0x10:
		return tkey{name: "up"}, nil // Ctrl-P
	case 0x12:
		return tkey{name: "ctrl-r"}, nil
	case 0x0c:
		return tkey{name: "ctrl-l"}, nil
	case 0x15:
		return tkey{name: "ctrl-u"}, nil
	case 0x17:
		return tkey{name: "ctrl-w"}, nil
	case 0x1b:
		if in.Buffered() == 0 {
			return tkey{name: "esc"}, nil
		}
		return readEscape(in)
	}
	if r < 0x20 {
		return tkey{}, nil
	}
	return tkey{name: "rune", r: r}, nil
}

func readEscape(in *bufio.Reader) (tkey, error) {
	b, err := in.ReadByte()
	if err != nil {
		return tkey{}, err
	}
	switch b {
	case 'O': // SS3: arrows and Home/End in application mode
		c, err := in.ReadByte()
		if err != nil {
			return tkey{}, err
		}
		return tkey{name: map[byte]string{'A': "up", 'B': "down", 'C': "right", 'D': "left", 'H': "home", 'F': "end"}[c]}, nil
	case '[':
	default:
		if b < 0x20 || b == 0x7f { // Esc, then another Esc or a control key in the same read
			_ = in.UnreadByte()
			return tkey{name: "esc"}, nil
		}
		return tkey{}, nil // Alt with a key
	}
	var params []byte
	for {
		c, err := in.ReadByte()
		if err != nil {
			return tkey{}, err
		}
		if c >= 0x40 && c <= 0x7e && !(c == '<' && len(params) == 0) {
			return csiKey(string(params), c), nil
		}
		params = append(params, c)
		if len(params) > 32 {
			return tkey{}, nil
		}
	}
}

func csiKey(params string, final byte) tkey {
	if rest, ok := strings.CutPrefix(params, "<"); ok {
		// SGR mouse: button;x;y, M pressed and m released.
		f := strings.Split(rest, ";")
		if len(f) != 3 || final != 'M' {
			return tkey{}
		}
		b, _ := strconv.Atoi(f[0])
		x, _ := strconv.Atoi(f[1])
		y, _ := strconv.Atoi(f[2])
		switch {
		case b&64 != 0 && b&1 == 0:
			return tkey{name: "wheelup"}
		case b&64 != 0:
			return tkey{name: "wheeldown"}
		case b&32 != 0 || b&3 != 0:
			return tkey{} // a drag or another button
		}
		return tkey{name: "click", x: x, y: y}
	}
	switch final {
	case 'A':
		return tkey{name: "up"}
	case 'B':
		return tkey{name: "down"}
	case 'C':
		return tkey{name: "right"}
	case 'D':
		return tkey{name: "left"}
	case 'H':
		return tkey{name: "home"}
	case 'F':
		return tkey{name: "end"}
	case 'Z':
		return tkey{name: "tab"} // Shift-Tab
	case '~':
		n, _, _ := strings.Cut(params, ";")
		return tkey{name: map[string]string{"1": "home", "7": "home", "4": "end", "8": "end", "5": "pgup", "6": "pgdn", "3": "del"}[n]}
	}
	return tkey{}
}

// agentsScreen is the home list on a full screen until the owner quits; opening a chat
// leaves the screen for the agent's CLI and comes back when it exits.
func (ui *aiUI) agentsScreen(ov aiOverview, agents []agentchat.ProviderStatus, sio screenIO) error {
	l := newAgentList(ui.cwd, ui.home, ui.color)
	var (
		mu     sync.Mutex
		shown  bool // the screen is up, so refreshes may draw
		saved  agentchat.HistoryResult
		latest = ov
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
	timed := "" // the message whose 4-second timer runs
	var draw func()
	draw = func() {
		if l.msg != "" && l.msg != timed && shown {
			// A message goes by itself after 4 seconds (or at the next key).
			msg := l.msg
			timed = msg
			time.AfterFunc(messageTime, func() {
				mu.Lock()
				defer mu.Unlock()
				if l.msg == msg && shown {
					l.msg = ""
					draw()
				}
				if timed == msg {
					timed = ""
				}
			})
		}
		w, h := sio.size()
		l.width, l.height = max(w, 20), max(h, 4)
		var b strings.Builder
		b.WriteString("\x1b[H")
		for i, line := range l.render() {
			if i > 0 {
				b.WriteString("\r\n")
			}
			b.WriteString(line)
			b.WriteString("\x1b[K")
		}
		b.WriteString("\x1b[J")
		_, _ = io.WriteString(ui.out, b.String())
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
				if shown {
					draw()
				}
				mu.Unlock()
			}
			tick.Reset(screenRefresh)
		}
	}
	resize := make(chan os.Signal, 1)
	signal.Notify(resize, syscall.SIGWINCH)
	defer signal.Stop(resize)
	ended := make(chan os.Signal, 1)
	signal.Notify(ended, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(ended)

	for first := true; ; first = false {
		if err := sio.enter(); err != nil {
			sio.leave()
			if first {
				return ui.homeLoop(agents) // a terminal that cannot draw a full screen
			}
			return err
		}
		stop := make(chan struct{})
		mu.Lock()
		shown = true
		draw()
		mu.Unlock()
		go refresh(stop, true)
		go func() {
			for {
				select {
				case <-stop:
					return
				case <-resize:
					mu.Lock()
					if shown {
						draw()
					}
					mu.Unlock()
				case <-ended:
					mu.Lock()
					shown = false
					sio.leave()
					os.Exit(0)
				}
			}
		}()
		run, err := ui.screenKeys(l, &mu, draw, kick, agents, &latest)
		mu.Lock()
		shown = false
		close(stop)
		mu.Unlock()
		sio.leave()
		if err != nil {
			return err
		}
		if run == nil {
			return errQuit
		}
		if err := run(); err != nil && !errors.Is(err, errQuit) {
			mu.Lock()
			l.msg = err.Error()
			mu.Unlock()
		}
	}
}

// screenKeys handles keys until the owner quits (nil) or picks something that needs the
// terminal itself (an agent's CLI), which it returns to run off the screen.
func (ui *aiUI) screenKeys(l *agentList, mu *sync.Mutex, draw, kick func(), agents []agentchat.ProviderStatus, latest *aiOverview) (func() error, error) {
	for {
		k, err := readKey(ui.in)
		if err != nil {
			return nil, nil // input closed: quit
		}
		if k.name == "" {
			continue
		}
		mu.Lock()
		cmd := l.key(k)
		ov := *latest
		var run func() error
		switch cmd.op {
		case "quit":
			mu.Unlock()
			return nil, nil
		case "":
		case "refresh":
			kick()
		case "open":
			if err := openProblem(cmd.row); err != nil {
				l.msg = err.Error()
			} else {
				r := cmd.row
				run = func() error { return ui.open(ov, agents, r) }
			}
		case "new":
			run = ui.newChatStep(l, ov, agents, menuItem{op: "new", dir: cmd.dir})
		case "menu":
			l.openMenu(ui.actionsMenu(l, agents))
		case "choose":
			run = ui.chooseItem(l, ov, agents, cmd.item)
			switch cmd.item.op {
			case "quit":
				mu.Unlock()
				return nil, nil
			case "stop", "mode":
				kick()
			}
		}
		if run != nil {
			mu.Unlock()
			return run, nil
		}
		draw()
		mu.Unlock()
	}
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

// chooseItem acts on a menu choice; what needs the terminal comes back to run.
func (ui *aiUI) chooseItem(l *agentList, ov aiOverview, agents []agentchat.ProviderStatus, it menuItem) func() error {
	switch it.op {
	case "new", "agent", "account":
		return ui.newChatStep(l, ov, agents, it)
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
	return nil
}

// newChatStep walks a new chat through its choices on the screen: the agent (when more than
// one is installed), then the sign-in (when it has several), then runs it in dir.
func (ui *aiUI) newChatStep(l *agentList, ov aiOverview, agents []agentchat.ProviderStatus, it menuItem) func() error {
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
			return nil
		}
	}
	p, err := findAgent(agents, it.agent)
	if err != nil {
		l.msg = err.Error()
		return nil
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
			return nil
		}
		it.account = list[def-1].id
	}
	l.menu = nil
	dir := it.dir
	yolo := aiYOLOAgents[agentFamily(p.ID)]
	return func() error {
		_, err := ui.launch(p, it.account, "", dir, yolo, "", map[string]bool{}, true)
		return err
	}
}
