//go:build !slim || agents || mcp

// The home screen of `covey agents` (and `covey ai`): Covey's chats, agent CLIs running in other terminals and saved CLI sessions in one list, gathered and opened on Covey's chat screen or in the agent's own CLI with Covey's sign-in, YOLO choice and credentials; this file also has the numbered line-by-line list used where no full screen can be drawn.
package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"covey/internal/agentchat"
)

// aiRow is one line of the home list.
type aiRow struct {
	kind    string // chat, cli, saved
	chat    agentchat.Info
	cli     agentchat.CLISession
	saved   agentchat.HistoryEntry
	agent   string // provider ID
	title   string
	cwd     string
	updated int64 // unix ms
}

// accountLimits is each sign-in's limits text keyed "provider/account", from Covey's last
// readout.
func (ui *aiUI) accountLimits() map[string]string { return ui.limitsText(ui.color) }

func (ui *aiUI) limitsText(color bool) map[string]string { return ui.limitsTextFor("", color) }

func (ui *aiUI) limitsTextFor(device string, color bool) map[string]string {
	var q struct {
		Quotas []agentchat.Quota `json:"quotas"`
	}
	out := map[string]string{}
	if ui.c.call(device, http.MethodGet, agentchat.Prefix+"/quota?accounts=1", nil, &q) != nil {
		return out
	}
	for _, x := range q.Quotas {
		out[x.Provider+"/"+x.Account] = agentchat.FormatLimits(x.Limits, "", time.Now(), color)
	}
	return out
}

// savedSessions is every agent's saved sessions (the agent caches them for a while).
func (ui *aiUI) savedSessions() agentchat.HistoryResult {
	var h agentchat.HistoryResult
	_ = ui.c.call("", http.MethodGet, agentchat.Prefix+"/history", nil, &h)
	return h
}

// rows gathers the list: Covey chats, running CLI sessions and saved sessions no chat holds.
func (ui *aiUI) rows(ov aiOverview, agents []agentchat.ProviderStatus, h agentchat.HistoryResult) []aiRow {
	installed := map[string]bool{}
	for _, p := range agents {
		installed[p.ID] = true
	}
	var rows []aiRow
	held := map[string]bool{} // native sessions already listed
	for _, c := range ov.CLISessions {
		rows = append(rows, aiRow{kind: "cli", cli: c, agent: c.Provider, title: c.Title, cwd: c.Cwd, updated: c.Started})
		if c.NativeID != "" {
			held[c.NativeID] = true
		}
	}
	for _, c := range ov.Sessions {
		if c.InTerminal != "" {
			continue // the CLI row above stands for it
		}
		rows = append(rows, aiRow{kind: "chat", chat: c, agent: agentFamily(c.Provider), title: c.Title, cwd: c.Cwd, updated: c.Updated})
		if c.NativeID != "" {
			held[c.NativeID] = true
		}
	}
	for _, e := range h.Entries {
		if e.Chat != "" || held[e.NativeID] || !installed[e.Provider] {
			continue
		}
		rows = append(rows, aiRow{kind: "saved", saved: e, agent: e.Provider, title: e.Title, cwd: e.Cwd, updated: e.Updated})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].updated > rows[j].updated })
	return rows
}

func (ui *aiUI) under(dir string) bool {
	if dir == "" {
		return false
	}
	d, c := filepath.Clean(dir), filepath.Clean(ui.cwd)
	return d == c || strings.HasPrefix(d, c+"/")
}

func agentShort(id string) string {
	switch agentFamily(id) {
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	case "agy":
		return "Agy"
	case "qwen":
		return "Qwen"
	case "gemini":
		return "Gemini"
	case "opencode":
		return "OpenCode"
	}
	return id
}

// homeLoop shows the list until the owner quits; each pick runs in this terminal and the list
// comes back afterwards.
func (ui *aiUI) homeLoop(agents []agentchat.ProviderStatus) error {
	everywhere, page := false, 0
	for {
		var ov aiOverview
		if err := ui.c.call("", http.MethodGet, agentchat.Prefix, nil, &ov); err != nil {
			return err
		}
		all := ui.rows(ov, agents, ui.savedSessions())
		var list []aiRow
		for _, r := range all {
			if everywhere || ui.under(r.cwd) {
				list = append(list, r)
			}
		}
		if len(list) == 0 && !everywhere && len(all) > 0 {
			everywhere, list = true, all
		}
		per := min(max(ui.height-9, 3), 30)
		if everywhere {
			per = max(per/2, 3)
		}
		from := min(page*per, len(list))
		to := min(from+per, len(list))
		ui.title("Covey agents · " + firstNonEmptyString(ov.Host, "this device"))
		if everywhere {
			ui.dim("All folders")
		} else {
			ui.dim(ui.shortPath(ui.cwd, ui.width-1))
		}
		ui.row("n", "New chat here", "")
		for i, r := range list[from:to] {
			right := shortAge(r.updated)
			switch r.kind {
			case "cli":
				right = "terminal"
			case "chat":
				switch r.chat.Status {
				case agentchat.StatusWorking, agentchat.StatusStarting:
					right = "working"
				case agentchat.StatusWaiting:
					right = "waiting"
				}
				right = "◆ " + right
			}
			ui.row(strconv.Itoa(from+i+1), agentShort(r.agent)+" · "+firstNonEmptyString(oneLine(r.title), "new chat"), right)
			if everywhere {
				ui.dim("    " + ui.shortPath(r.cwd, ui.width-5))
			}
		}
		if to < len(list) {
			ui.row("m", "More ("+strconv.Itoa(len(list)-to)+")", "")
		}
		if !everywhere && len(all) > len(list) {
			ui.row("a", "All folders ("+strconv.Itoa(len(all))+")", "")
		}
		if everywhere {
			ui.row("h", "This folder", "")
		}
		// The device's interaction mode (also `covey mode attended|unattended`): agents ask the
		// owner when attended and decide themselves when unattended.
		var dm struct{ Mode string }
		_ = ui.c.call("", http.MethodGet, agentchat.Prefix+"/mode", nil, &dm)
		other := agentchat.ModeUnattended
		if dm.Mode == agentchat.ModeUnattended {
			other = agentchat.ModeAttended
		}
		if dm.Mode != "" {
			ui.row("u", "Switch agents to "+other, "now "+dm.Mode)
		}
		ui.row("q", "Quit", "")
		for _, r := range list[from:to] {
			if r.kind == "chat" {
				ui.dim("◆ a Covey chat")
				break
			}
		}
		ans, err := ui.ask("Open [n]")
		if err != nil {
			return err
		}
		switch strings.ToLower(ans) {
		case "", "n":
			_, err = ui.start(ov, agents, nil, map[string]string{}, map[string]bool{"new": true, "pick": true}, true)
			if err != nil && !errors.Is(err, errQuit) {
				ui.say(err.Error())
			}
			continue
		case "q":
			return errQuit
		case "m":
			if to < len(list) {
				page++
			} else {
				page = 0
			}
			continue
		case "a":
			everywhere, page = true, 0
			continue
		case "h":
			everywhere, page = false, 0
			continue
		case "u":
			if dm.Mode != "" {
				if err := ui.c.call("", http.MethodPost, agentchat.Prefix+"/mode", map[string]string{"mode": other}, nil); err != nil {
					ui.say(err.Error())
				}
			}
			continue
		}
		n, err := strconv.Atoi(ans)
		if err != nil || n < 1 || n > len(list) {
			ui.dim("Type n, a number, m, a, u or q.")
			continue
		}
		if err := ui.open(ov, agents, list[n-1]); err != nil && !errors.Is(err, errQuit) {
			ui.say(err.Error())
		}
	}
}

// openProblem says why a row cannot be opened in this terminal, before anything runs.
func openProblem(r aiRow) error {
	switch r.kind {
	case "cli":
		where := "pid " + strconv.Itoa(r.cli.PID)
		if r.cli.Remote != "" {
			where += ", over SSH from " + r.cli.Remote
		}
		return errors.New("That session is running in another terminal (" + where + "). Close it there first.")
	case "chat":
		switch r.chat.Status {
		case agentchat.StatusWorking, agentchat.StatusStarting, agentchat.StatusWaiting:
			return errors.New("That chat is " + r.chat.Status + " in Covey. Open it in Covey, or stop it there, then try again.")
		}
		if r.chat.NativeID == "" {
			return errors.New("That chat has no saved session yet; send it a message in Covey first.")
		}
	}
	return nil
}

// open continues a row in its agent's CLI here.
func (ui *aiUI) open(ov aiOverview, agents []agentchat.ProviderStatus, r aiRow) error {
	if err := openProblem(r); err != nil {
		return err
	}
	switch r.kind {
	case "saved":
		p, err := findAgent(agents, r.saved.Provider)
		if err != nil {
			return err
		}
		_, err = ui.start(ov, agents, []string{p.ID}, map[string]string{"resume": r.saved.NativeID}, map[string]bool{}, true)
		return err
	}
	c := r.chat
	p, err := findAgent(agents, agentFamily(c.Provider))
	if err != nil {
		return err
	}
	// Covey's own process for the chat must not write the same session meanwhile.
	if c.Live {
		_ = ui.c.call("", http.MethodPost, agentchat.Prefix+"/sessions/"+c.ID+"/stop", nil, nil)
	}
	yolo := c.Mode == agentchat.CoveyYOLO || c.Mode != "" && c.Mode == p.YOLO
	dir := c.Cwd
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		dir = ""
	}
	_, err = ui.launch(p, c.Account, c.NativeID, dir, yolo, c.ID, map[string]bool{}, true)
	return err
}

// agentsOpensPicker: `covey agents` on a terminal with no subcommand (or an agent name or
// picker options) opens the chat list; elsewhere, and with --json, it prints the alert
// subscriptions as before.
func agentsOpensPicker(args []string) bool {
	if len(args) > 0 {
		switch a := args[0]; {
		case a == "--json", a == "status", a == "subscribe", a == "answer":
			return false
		case strings.HasPrefix(a, "-"), a == "list", a == "open", a == "claude", a == "codex", a == "agy", a == "qwen", a == "gemini", a == "opencode":
		default:
			return false
		}
	}
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

// say prints a message wrapped to the terminal's width (a phone's tmux pane is narrow).
func (ui *aiUI) say(msg string) {
	line := ""
	for _, w := range strings.Fields(msg) {
		if line != "" && len([]rune(line))+1+len([]rune(w)) > ui.width-1 {
			ui.dim(line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += w
	}
	if line != "" {
		ui.dim(line)
	}
}
