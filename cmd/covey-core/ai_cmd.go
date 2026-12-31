//go:build !slim || agents || mcp

// `covey ai`: a picker sized for a phone's tmux pane (40 columns or fewer) that starts Claude Code, Codex, Antigravity, Qwen and other agents' own CLIs under any Covey sign-in, new or continuing a saved session from any folder, with credentials optionally unlocked for that agent alone.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/term"

	"covey/internal/agentchat"
	"covey/internal/hubstore"
)

// Kept within 40 columns, like everything this command prints.
const aiUsage = `covey agents        every chat here: open
                    one on Covey's chat
                    screen or start one
covey ai            the same
covey ai open CHAT [--device NAME]
                    one chat (another
                    device's with NAME)
covey ai AGENT [options]
  --account NAME    a Covey sign-in
  --dir PATH        folder to run in
  --model NAME      model for a chat
  --effort LEVEL    reasoning effort
  --quick           quick temporary chat
  --new             a new session here
  --last            the latest one here
  --resume ID       a saved session
  --ask             approval prompts (the
                    default is YOLO)
  --unlock          unlock credentials
  --no-unlock       do not ask
covey ai list [AGENT] [--all]
AGENT: claude codex agy qwen gemini
opencode (or the start of a name).`

type aiOverview struct {
	Home          string                     `json:"home"`
	Host          string                     `json:"host"`
	Sessions      []agentchat.Info           `json:"sessions"`
	CLISessions   []agentchat.CLISession     `json:"cli_sessions"`
	Providers     []agentchat.ProviderStatus `json:"providers"`
	Recent        []string                   `json:"recent"`
	PinnedFolders []string                   `json:"pinned_folders"`
	Quotas        []agentchat.Quota          `json:"quotas"`
	// New chat's defaults, as the app reads them.
	KnownModels map[string]agentchat.KnownModels `json:"known_models"`
	LastChoices map[string]agentchat.LastChoice  `json:"last_choices"`
	LastProfile *agentchat.LastProfile           `json:"last_profile"`
	Modes       map[string][]agentchat.Option    `json:"modes"`
	Accounts    []struct {
		Provider     string `json:"provider"`
		Account      string `json:"account"`
		Name         string `json:"name"`
		Active       bool   `json:"active"`
		Group        string `json:"group"`
		BorrowedFrom string `json:"borrowed_from"`
		LentTo       string `json:"lent_to"`
		HoldState    string `json:"hold_state"`
	} `json:"accounts"`
}

// aiUI prints numbered choices one per line and reads one line per answer (Enter takes
// the default), so it works with any phone keyboard inside tmux.
type aiUI struct {
	c             *secretClient
	in            *bufio.Reader
	out           io.Writer
	width, height int
	color         bool
	home, cwd     string
	device        string // optional initial paired device ID
	deviceName    string
	chats         map[string]*chatSession // chats opened on the screen, by device|id
}

var errQuit = errors.New("quit")

func aiCommand(state string, args []string) error {
	w, h := 40, 24
	if tw, th, err := term.GetSize(int(os.Stdout.Fd())); err == nil && tw > 0 {
		w, h = tw, th
	}
	color := term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
	code, err := aiRun(state, args, os.Stdin, os.Stdout, term.IsTerminal(int(os.Stdin.Fd())), w, h, color)
	if err == nil && code != 0 {
		os.Exit(code)
	}
	return err
}

// aiRun is covey ai with its terminal passed in: input, output, whether someone types the
// answers, and the size. It returns the agent's exit code.
func aiRun(state string, args []string, in io.Reader, out io.Writer, interactive bool, width, height int, color bool) (int, error) {
	flags := map[string]string{}
	bools := map[string]bool{}
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "-h", "--help", "help":
			fmt.Fprintln(out, aiUsage)
			return 0, nil
		case "--new", "--last", "--all", "--unlock", "--no-unlock", "--yolo", "--ask", "--quick":
			bools[a[2:]] = true
		case "--account", "--resume", "--device", "--dir", "--model", "--effort":
			if i+1 >= len(args) {
				return 0, fmt.Errorf("%s needs a value\n%s", a, aiUsage)
			}
			i++
			flags[a[2:]] = args[i]
		default:
			if k, v, ok := strings.Cut(a, "="); ok && (k == "--account" || k == "--resume" || k == "--device" || k == "--dir" || k == "--model" || k == "--effort") {
				flags[k[2:]] = v
			} else if strings.HasPrefix(a, "-") {
				return 0, fmt.Errorf("unknown option %s\n%s", a, aiUsage)
			} else {
				pos = append(pos, a)
			}
		}
	}
	ui := &aiUI{c: newChatClient(state, 30), in: bufio.NewReader(in), out: out,
		width: min(max(width, 24), 100), height: max(height, 10), color: color}
	ui.cwd, _ = os.Getwd()
	if d := strings.TrimSpace(flags["dir"]); d != "" {
		if d == "~" || strings.HasPrefix(d, "~/") {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				d = filepath.Join(home, strings.TrimPrefix(d, "~"))
			}
		}
		if abs, err := filepath.Abs(d); err == nil {
			d = abs
		}
		ui.cwd = d
	}
	var ov aiOverview
	if err := ui.c.call("", http.MethodGet, agentchat.Prefix, nil, &ov); err != nil {
		return 0, fmt.Errorf("the Covey agent is not answering on this device: %w", err)
	}
	ui.home = firstNonEmptyString(ov.Home, os.Getenv("HOME"))
	agents := terminalAgents(ov.Providers)
	if len(agents) == 0 {
		return 0, errors.New("no agent CLI is installed here (claude, codex, agy, qwen, gemini, opencode)")
	}
	if len(pos) > 0 && pos[0] == "list" {
		return 0, ui.list(agents, pos[1:], bools["all"])
	}
	if len(pos) > 0 && pos[0] == "open" {
		return 0, ui.openOne(pos[1:], flags["device"], in, out)
	}
	if len(pos) == 0 && flags["account"] == "" && flags["resume"] == "" && flags["model"] == "" && flags["effort"] == "" && !bools["new"] && !bools["last"] && !bools["quick"] && interactive {
		if d := flags["device"]; d != "" {
			id, err := ui.c.resolveDevice(d)
			if err != nil {
				return 0, err
			}
			ui.device, ui.deviceName = id, d
		}
		// No choice made yet: every chat and session, to open one or start a new one, on a
		// full screen where the terminal allows it.
		var err error
		if sio, ok := realScreen(in, out); ok {
			err = ui.agentsScreen(ov, agents, sio)
		} else {
			err = ui.homeLoop(agents)
		}
		if errors.Is(err, errQuit) {
			return 0, nil
		}
		return 0, err
	}
	code, err := ui.start(ov, agents, pos, flags, bools, interactive)
	if errors.Is(err, errQuit) {
		return 0, nil
	}
	return code, err
}

// openOne shows one chat (of this device, or of a paired one) on the chat screen until the
// owner leaves it.
func (ui *aiUI) openOne(pos []string, device string, in io.Reader, out io.Writer) error {
	if len(pos) != 1 {
		return errors.New("name the chat: covey ai open CHAT [--device NAME]")
	}
	if device != "" {
		id, err := ui.c.resolveDevice(device)
		if err != nil {
			return err
		}
		device = id
	}
	sio, ok := realScreen(in, out)
	if !ok {
		return errors.New("covey ai open needs a terminal that can draw a full screen")
	}
	if err := sio.enter(); err != nil {
		sio.leave()
		return err
	}
	defer sio.leave()
	_, err := ui.chatScreen(sio, chatOpen{device: device, info: agentchat.Info{ID: pos[0]}}, nil)
	return err
}

// terminalAgents are the installed agents with a terminal CLI (the Claude ACP adapter runs
// Claude Code, so it is not listed twice).
func terminalAgents(all []agentchat.ProviderStatus) []agentchat.ProviderStatus {
	var out []agentchat.ProviderStatus
	for _, p := range all {
		if p.Available && len(p.Terminal) > 0 && p.ID != "claude-acp" {
			out = append(out, p)
		}
	}
	return out
}

func findAgent(agents []agentchat.ProviderStatus, q string) (agentchat.ProviderStatus, error) {
	q = strings.ToLower(q)
	for _, p := range agents {
		if p.ID == q {
			return p, nil
		}
	}
	for _, p := range agents {
		if strings.HasPrefix(p.ID, q) || strings.HasPrefix(strings.ToLower(p.Name), q) {
			return p, nil
		}
	}
	names := make([]string, len(agents))
	for i, p := range agents {
		names[i] = p.ID
	}
	return agentchat.ProviderStatus{}, fmt.Errorf("no installed agent %q (here: %s)", q, strings.Join(names, ", "))
}

func (ui *aiUI) start(ov aiOverview, agents []agentchat.ProviderStatus, pos []string, flags map[string]string, bools map[string]bool, interactive bool) (int, error) {
	var p agentchat.ProviderStatus
	var err error
	switch {
	case len(pos) > 0:
		if p, err = findAgent(agents, pos[0]); err != nil {
			return 0, err
		}
	case len(agents) == 1:
		p = agents[0]
	case !interactive:
		return 0, errors.New("name the agent: covey ai AGENT --new|--last|--resume ID")
	default:
		ui.title("Covey agents")
		for i, a := range agents {
			n := 0
			for _, x := range ov.Accounts {
				if x.Provider == a.ID && x.Account != "" {
					n++
				}
			}
			ui.row(strconv.Itoa(i+1), a.Name, map[bool]string{true: strconv.Itoa(n+1) + " sign-ins"}[n > 0])
		}
		ui.row("q", "Quit", "")
		i, err := ui.pickNumber("Agent", len(agents), 1)
		if err != nil {
			return 0, err
		}
		p = agents[i-1]
	}

	account, hasAccount := flags["account"]
	if !hasAccount {
		list, def := signIns(ov, p.ID)
		account = list[def-1].id
		if len(list) > 1 && interactive && flags["resume"] == "" && (!bools["new"] || bools["pick"]) && !bools["last"] {
			ui.title(p.Name + " sign-in")
			limits := ui.accountLimits()
			for i, a := range list {
				right := limits[p.ID+"/"+a.id]
				if a.active {
					right = strings.TrimSpace(right + " •")
				}
				ui.row(strconv.Itoa(i+1), a.label, right)
			}
			ui.dim("• the one terminals use")
			i, err := ui.pickNumber("Sign-in", len(list), def)
			if err != nil {
				return 0, err
			}
			account = list[i-1].id
		}
	}

	nativeID, dir := flags["resume"], ""
	switch {
	case nativeID != "":
		for _, e := range ui.history(p.ID) {
			if e.NativeID == nativeID {
				dir = e.Cwd
			}
		}
	case bools["new"]:
	case bools["last"]:
		for _, e := range ui.history(p.ID) {
			if ui.sameDir(e.Cwd) {
				nativeID, dir = e.NativeID, e.Cwd
				break
			}
		}
		if nativeID == "" {
			ui.dim("No saved session here; starting a new one.")
		}
	case !interactive:
		return 0, errors.New("pick a session: --new, --last or --resume ID")
	default:
		label := p.Name
		if account != "" {
			label += " · " + account
		}
		e, err := ui.pickSession(p, label)
		if err != nil {
			return 0, err
		}
		if e != nil {
			nativeID, dir = e.NativeID, e.Cwd
		}
	}

	// YOLO by default, as Covey's own chats start (owner, 2026-12-14); --ask turns it off.
	yolo := aiYOLOAgents[agentFamily(p.ID)] && !bools["ask"]
	return ui.launch(p, account, nativeID, dir, yolo, "", bools, interactive)
}

// signIn is one of an agent's Covey sign-ins ("" is the default one).
type signIn struct {
	id, label string
	active    bool
}

// signIns lists the agent's sign-ins, the default one first, and which one (1-based)
// terminals use.
func signIns(ov aiOverview, provider string) ([]signIn, int) {
	list := []signIn{{"", "default", false}}
	def := 1
	for _, x := range ov.Accounts {
		if x.Provider != provider {
			continue
		}
		if x.Account == "" {
			list[0].active = x.Active
			continue
		}
		label := x.Account
		if _, after, ok := strings.Cut(x.Name, " · "); ok {
			label = after
		}
		list = append(list, signIn{x.Account, label, x.Active})
	}
	for i, a := range list {
		if a.active {
			def = i + 1
		}
	}
	return list, def
}

// aiYOLOAgents have a flag for running without approval prompts in a terminal.
var aiYOLOAgents = map[string]bool{"claude": true, "codex": true, "agy": true, "qwen": true, "gemini": true}

func agentFamily(id string) string {
	if id == "claude-acp" {
		return "claude"
	}
	return id
}

// launch runs the agent's CLI here: a new session in dir, or nativeID continued (chat names
// the Covey chat it continues), with the credentials unlocked for it when the owner wants.
func (ui *aiUI) launch(p agentchat.ProviderStatus, account, nativeID, dir string, yolo bool, chat string, bools map[string]bool, interactive bool) (int, error) {
	grant := ""
	if !bools["no-unlock"] && ui.c.chat == "" {
		var st struct {
			Status hubstore.Status `json:"status"`
		}
		if err := ui.c.call("", http.MethodGet, agentchat.Prefix+"/hub/store", nil, &st); err == nil && st.Status.Exists && !st.Status.Unlocked {
			ask := bools["unlock"]
			if !ask && interactive {
				ui.dim("Credentials are locked.")
				ans, err := ui.ask("Unlock for this agent? [y/N]")
				if err != nil {
					return 0, err
				}
				ask = strings.HasPrefix(strings.ToLower(ans), "y")
			}
			if ask && interactive {
				g, code := ui.c.askGrant(0)
				if g == "" {
					return code, nil
				}
				grant = g
			}
		}
	}

	var cmdOut agentchat.TerminalCommand
	if err := ui.c.call("", http.MethodPost, agentchat.Prefix+"/terminal-command",
		agentchat.TerminalRequest{Provider: p.ID, Account: account, NativeID: nativeID, YOLO: yolo, Chat: chat}, &cmdOut); err != nil {
		if grant != "" {
			_ = ui.c.call("", http.MethodPost, agentchat.Prefix+"/hub/store/lock", map[string]string{"chat": grant}, nil)
		}
		return 0, err
	}
	if len(cmdOut.Argv) == 0 {
		return 0, errors.New("the Covey agent sent no command")
	}
	cmd := exec.Command(cmdOut.Argv[0], cmdOut.Argv[1:]...)
	cmd.Env = os.Environ()
	for k, v := range cmdOut.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if st, err := os.Stat(dir); dir != "" && err == nil && st.IsDir() {
		cmd.Dir = dir
	} else {
		dir = ui.cwd
	}
	what := "New " + p.Name + " session"
	if nativeID != "" {
		what = "Continuing " + p.Name
	}
	ui.dim(ui.clip(what, ui.width-1))
	ui.dim(ui.shortPath(dir, ui.width-3))
	if yolo {
		ui.dim("YOLO: no approval prompts.")
	}
	if grant != "" {
		ui.dim("Credentials unlocked until it exits.")
	}
	return ui.c.runWithGrant(cmd, grant), nil
}

// pickSession lists the agent's saved sessions in this folder (or every folder), a page at a
// time, and returns the pick, or nil for a new session.
func (ui *aiUI) pickSession(p agentchat.ProviderStatus, label string) (*agentchat.HistoryEntry, error) {
	all := ui.history(p.ID)
	var here []agentchat.HistoryEntry
	for _, e := range all {
		if ui.sameDir(e.Cwd) {
			here = append(here, e)
		}
	}
	everywhere := len(here) == 0 && len(all) > 0
	page := 0
	for {
		list := here
		if everywhere {
			list = all
		}
		per := ui.height - 8
		if everywhere {
			per /= 2 // a folder line under each
		}
		per = min(max(per, 3), 20)
		from := min(page*per, len(list))
		to := min(from+per, len(list))
		ui.title(label)
		if everywhere {
			ui.dim("All folders")
		} else {
			ui.dim(ui.shortPath(ui.cwd, ui.width-1))
		}
		ui.row("n", "New session here", "")
		open := false
		for i, e := range list[from:to] {
			age := shortAge(e.Updated)
			if e.Chat != "" {
				age += "*"
				open = true
			}
			ui.row(strconv.Itoa(from+i+1), firstNonEmptyString(oneLine(e.Title), "(untitled)"), age)
			if everywhere {
				ui.dim("    " + ui.shortPath(e.Cwd, ui.width-5))
			}
		}
		if to < len(list) {
			ui.row("m", "More ("+strconv.Itoa(len(list)-to)+")", "")
		}
		if !everywhere && len(all) > len(here) {
			ui.row("a", "All folders ("+strconv.Itoa(len(all))+")", "")
		}
		if everywhere && len(here) > 0 {
			ui.row("h", "This folder ("+strconv.Itoa(len(here))+")", "")
		}
		ui.row("q", "Quit", "")
		if open {
			ui.dim("* open in a Covey chat")
		}
		ans, err := ui.ask("Pick [n]")
		if err != nil {
			return nil, err
		}
		switch strings.ToLower(ans) {
		case "", "n":
			return nil, nil
		case "q":
			return nil, errQuit
		case "m":
			if to < len(list) {
				page++
			}
			continue
		case "a":
			everywhere, page = true, 0
			continue
		case "h":
			everywhere, page = false, 0
			continue
		}
		n, err := strconv.Atoi(ans)
		if err != nil || n < 1 || n > len(list) {
			ui.dim("Type n, a number, m or q.")
			continue
		}
		e := list[n-1]
		return &e, nil
	}
}

// list prints saved sessions without asking anything.
func (ui *aiUI) list(agents []agentchat.ProviderStatus, pos []string, all bool) error {
	if len(pos) > 0 {
		p, err := findAgent(agents, pos[0])
		if err != nil {
			return err
		}
		agents = []agentchat.ProviderStatus{p}
	}
	for _, p := range agents {
		var rows []agentchat.HistoryEntry
		for _, e := range ui.history(p.ID) {
			if all || ui.sameDir(e.Cwd) {
				rows = append(rows, e)
			}
		}
		if len(rows) == 0 {
			continue
		}
		ui.title(p.Name)
		for _, e := range rows {
			ui.row("", firstNonEmptyString(oneLine(e.Title), "(untitled)"), shortAge(e.Updated))
			ui.dim("   " + ui.clip(e.NativeID, ui.width-4))
			if all {
				ui.dim("   " + ui.shortPath(e.Cwd, ui.width-4))
			}
		}
	}
	return nil
}

func (ui *aiUI) history(provider string) []agentchat.HistoryEntry {
	var h agentchat.HistoryResult
	if err := ui.c.call("", http.MethodGet, agentchat.Prefix+"/history?provider="+url.QueryEscape(provider), nil, &h); err != nil {
		fmt.Fprintln(os.Stderr, "covey ai: saved sessions:", err)
	}
	return h.Entries
}

func (ui *aiUI) sameDir(dir string) bool {
	return dir != "" && filepath.Clean(dir) == filepath.Clean(ui.cwd)
}

// ---- output sized to the terminal ----

func (ui *aiUI) style(code, s string) string {
	if !ui.color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (ui *aiUI) title(s string) {
	fmt.Fprintln(ui.out)
	fmt.Fprintln(ui.out, ui.style("1", ui.clip(s, ui.width-1)))
}

func (ui *aiUI) dim(s string) { fmt.Fprintln(ui.out, ui.style("2", ui.clip(s, ui.width-1))) }

// row prints " key  text … right" in one line of the terminal's width; text is clipped first.
func (ui *aiUI) row(key, text, right string) {
	lead := fmt.Sprintf("%2s  ", key)
	room := ui.width - 1 - len([]rune(lead))
	if right != "" {
		room -= len([]rune(right)) + 1
	}
	text = ui.clip(text, max(room, 4))
	line := lead + text
	if right != "" {
		line += strings.Repeat(" ", max(room-len([]rune(text)), 0)+1) + ui.style("2", right)
	}
	if key != "" {
		line = ui.style("1", lead[:2]) + line[2:]
	}
	fmt.Fprintln(ui.out, line)
}

func (ui *aiUI) clip(s string, n int) string {
	r := []rune(s)
	if n <= 0 || len(r) <= n {
		return s
	}
	return string(r[:max(n-1, 0)]) + "…"
}

// shortPath writes dir with ~ for home and, when it is too long, keeps its last folders.
func (ui *aiUI) shortPath(dir string, n int) string {
	if dir == "" {
		return ""
	}
	if ui.home != "" && (dir == ui.home || strings.HasPrefix(dir, ui.home+"/")) {
		dir = "~" + dir[len(ui.home):]
	}
	if len([]rune(dir)) <= n {
		return dir
	}
	parts := strings.Split(dir, "/")
	out := parts[len(parts)-1]
	for i := len(parts) - 2; i >= 0; i-- {
		next := parts[i] + "/" + out
		if len([]rune(next))+2 > n {
			break
		}
		out = next
	}
	return ui.clip("…/"+out, n)
}

func (ui *aiUI) ask(prompt string) (string, error) {
	fmt.Fprint(ui.out, ui.style("1", prompt)+": ")
	line, err := ui.in.ReadString('\n')
	if err != nil && line == "" {
		fmt.Fprintln(ui.out)
		return "", errQuit
	}
	return strings.TrimSpace(line), nil
}

func (ui *aiUI) pickNumber(prompt string, n, def int) (int, error) {
	for {
		ans, err := ui.ask(prompt + " [" + strconv.Itoa(def) + "]")
		if err != nil {
			return 0, err
		}
		if ans == "" {
			return def, nil
		}
		if strings.EqualFold(ans, "q") {
			return 0, errQuit
		}
		if i, err := strconv.Atoi(ans); err == nil && i >= 1 && i <= n {
			return i, nil
		}
		ui.dim("Type 1–" + strconv.Itoa(n) + " or q.")
	}
}

// oneLine keeps a title printable on one line.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// shortAge is at most four characters: now, 5m, 3h, 2d, 6w, 1y.
func shortAge(ms int64) string {
	if ms <= 0 {
		return ""
	}
	d := time.Since(time.UnixMilli(ms))
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h"
	case d < 14*24*time.Hour:
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	case d < 365*24*time.Hour:
		return strconv.Itoa(int(d/(7*24*time.Hour))) + "w"
	}
	return strconv.Itoa(int(d/(365*24*time.Hour))) + "y"
}
