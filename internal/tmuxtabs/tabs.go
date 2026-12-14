// Package tmuxtabs gives every tmux window tab a filled-circle state icon, for the Termux tmux bar.
//
// It is the Go port of the laptop's tmux-agents script
// (~/@Projects/mine/cosmic-extension-osama/tmux/tmux-agents), so a phone needs no Python.
// `covey tmux-tabs refresh [SESSION]` runs from status-right on every status-interval. For each
// pane it finds a coding agent (claude, codex, qwen, ...) in the process tree, reads the bottom of
// its screen and writes window options that ~/.tmux.conf shows on the tab:
//
//	@agent_state       wait | err | done | run | bg | erred | fin | idle  (agent)
//	                   bg: idle screen while the agent waits on a background command
//	                   cmd (program running) | cmddone (finished, not yet seen) | shell
//	@agent_icon        a Nerd Font glyph in a filled circle; @agent_icon_style its colour
//	@agent_style       the label colour
//	@agent_label       the topic, a program and directory, or the directory (compact)
//	@agent_label_cur   a longer label for the selected tab
//
// An agent's topic is its terminal title, its last prompt (hooks), then the title Covey knows
// for its session (Sessions); a session with nothing typed yet is "<agent>·new chat".
//
// Colours are ANSI names, so the bar follows Covey's terminal theme; the global option
// @covey_tabs_palette mocha uses the laptop's Catppuccin Mocha text colours instead.
// @covey_tabs_width and @covey_tabs_width_cur override the label widths. It prints one icon and
// count per agent state for status-right.
package tmuxtabs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// tmuxBin is the tmux program; tests point it at a fake.
var tmuxBin = "tmux"

// Label widths in characters: compact for a phone's bar.
const (
	LabelWidth   = 12
	CurrentWidth = 16
)

var agentNames = []string{"claude", "codex", "qwen", "gemini", "opencode", "agy", "antigravity",
	"aider", "crush", "goose", "cursor-agent", "amp"}

// Package directories of node-launched agents, e.g. node …/qwen-code/lib/cli-entry.js.
var packages = map[string]string{"qwen-code": "qwen", "gemini-cli": "gemini", "claude-code": "claude",
	"codex": "codex", "antigravity": "agy", "opencode": "opencode"}

var shells = map[string]bool{"fish": true, "zsh": true, "bash": true, "sh": true, "dash": true, "nu": true,
	"xonsh": true, "-fish": true, "-zsh": true, "-bash": true}

var filler = map[string]bool{"a": true, "an": true, "and": true, "the": true, "for": true, "with": true,
	"of": true, "to": true, "in": true, "on": true, "via": true}

const sep = "\x1f"

var fields = []string{"session_name", "session_attached", "window_id", "window_index", "window_active",
	"pane_id", "pane_pid", "pane_active", "pane_title", "pane_current_path", "pane_current_command",
	"automatic-rename", "window_name", "host_short", "@agent_hook", "@agent_prompt", "@agent_pane_state",
	"@agent_state", "@agent_icon", "@agent_icon_style", "@agent_style", "@agent_label", "@agent_label_cur",
	"@covey_tabs_width", "@covey_tabs_width_cur", "@covey_tabs_palette"}

var (
	// Dialog hints. Only trusted when no input line is visible (dialogs replace it).
	dialog = regexp.MustCompile(`(?i)esc to cancel|enter to select|enter to confirm|enter confirm|↑/↓ navigate|` +
		`\[y/n\]|\(y/n\)|allow (?:once|always)|press enter to continue|waiting for (?:user )?confirmation`)
	// Footer hints while an agent works (Claude, codex).
	running = regexp.MustCompile(`(?i)esc to interrupt|ctrl\+c to interrupt`)
	// Progress lines just above the input: "(1m 59s · ↓ 2.7k tokens)", "⣷  Running command... 4s".
	progress = regexp.MustCompile(`\((?:\d+h\s*)?(?:\d+m\s*)?\d+s\b|^\s*[⠁-⣿]\s`)
	// Errors just above the input: Claude "⎿ API Error", codex "■ …", qwen "✕ …".
	errorLine = regexp.MustCompile(`(?i)^\s*(?:[■✕✖]\s*\S|(?:[⎿●✗×]\s*)?(?:API Error|Request failed|` +
		`Connection error|fetch failed|stream error|rate limit reached|Quota exhausted))`)
	rule = regexp.MustCompile(`^\s*[─━-]{8,}\s*$`)
	// The agent's input line: Claude "❯", codex "›", agy ">", qwen "*   Type your message".
	input  = regexp.MustCompile(`^\s*(?:❯|›|>(?:\s|$)|\*\s{2,}\S)`)
	option = regexp.MustCompile(`^\s*[❯›>●]\s*\d+\.`) // a selected dialog option, e.g. "❯ 1. Yes"
	// Messages Claude delivers as prompts, wrapped in a tag: background-task results
	// (<task-notification>), reminders, slash-command output. They are not the user's topic.
	injected = regexp.MustCompile(`^\s*<[a-z][a-z0-9_-]*>`)
	// Claude sets the title to "<status glyph> <topic>"; drop the glyph.
	titleGlyph = regexp.MustCompile(`^[^\pL\pN_(\["'~/.]+\s*`)
)

var genericTitles = map[string]bool{"claude": true, "claude code": true, "codex": true, "qwen": true,
	"gemini": true, "qwen code": true, "gemini cli": true}

var priority = map[string]int{"wait": 0, "err": 1, "done": 2, "run": 3, "bg": 4, "erred": 5, "fin": 6,
	"idle": 7, "cmddone": 8, "cmd": 9, "shell": 10}

// Colours per state: icon, label. "fin" and "erred" are done and err after you looked.
var colours = map[string][2]string{
	"wait": {"yellow", "yellow"}, "err": {"red", "red"}, "done": {"green", "green"},
	"run": {"blue", "white"}, "bg": {"cyan", "white"}, "erred": {"red", "white"}, "fin": {"green", "white"},
	"idle": {"brightblack", "brightblack"}, "cmd": {"cyan", "white"}, "cmddone": {"green", "green"},
	"shell": {"brightblack", "brightblack"}, "": {"brightblack", "brightblack"},
}

// mocha is the laptop's palette (Catppuccin Mocha text colours, as in alacritty.toml).
var mocha = map[string][2]string{
	"wait": {"#f9e2af", "#f9e2af"}, "err": {"#f38ba8", "#f38ba8"}, "done": {"#a6e3a1", "#a6e3a1"},
	"run": {"#89b4fa", "#a6adc8"}, "bg": {"#74c7ec", "#a6adc8"}, "erred": {"#f38ba8", "#a6adc8"},
	"fin": {"#a6e3a1", "#a6adc8"}, "idle": {"#7f849c", "#7f849c"}, "cmd": {"#94e2d5", "#a6adc8"},
	"cmddone": {"#a6e3a1", "#a6e3a1"}, "shell": {"#7f849c", "#7f849c"}, "": {"#7f849c", "#7f849c"},
}

// Session is what Covey knows about an agent CLI running in a pane.
type Session struct {
	PID   int    `json:"pid"`
	Title string `json:"title"` // the chat's topic; "" while nothing has been typed
}

// Sessions lists Covey's terminal sessions; covey-core sets it. Nil or an error: Covey is not
// running, and labels fall back to the folder.
var Sessions func() ([]Session, error)

// Icons, all filled circles so every tab looks alike: agents use question, times, check, play and
// a dot (not worked yet); a shell shows a prompt chevron; a finished program the agents' check.
var icons = map[string]string{
	"wait": "", "err": "", "done": "", "run": "", "bg": "\U000f0954", "erred": "",
	"fin": "", "idle": "", "cmddone": "", "shell": "",
}

// CmdIcon is a running program whose name does not start with a letter: dots in a circle.
const CmdIcon = "\U000f07c3"

// A running program: a circled symbol for well-known kinds, otherwise its first letter in a
// circle (md-alpha_<x>_circle, every third codepoint from U+F0BEC).
var cmdIcons = func() map[string]string {
	m := map[string]string{}
	for icon, names := range map[string]string{
		"\U000f06ff": "nvim vim vi view hx helix nano micro emacs kak",  // pencil
		"\U000f0b94": "man less more bat most",                          // eye
		"\U000f0fe1": "ssh mosh mosh-client et autossh sshfs scp sftp",  // arrows
		"\U000f0aa2": "htop btop top btm nvtop iotop glances",           // pie
		"\U000f03e5": "sleep",                                           // pause
		"\U000f1377": "watch",                                           // refresh
		"\U000f1464": "pacman paru yay makepkg pkg apt curl wget rsync", // download
		"\U000f17dc": "sudo doas run0 su tsu shudo",                     // crown
	} {
		for _, n := range strings.Fields(names) {
			m[n] = icon
		}
	}
	return m
}()

func tmux(args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, tmuxBin, args...).Output()
	return string(out)
}

// processTable maps each visible process to its children, read once per refresh from /proc/*/stat
// (works where /proc/<pid>/task/*/children is missing, as on some Android kernels).
func processTable() map[int][]int {
	children := map[int][]int{}
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		if err != nil {
			continue
		}
		s := string(stat)
		rest := s[strings.LastIndexByte(s, ')')+1:]
		f := strings.Fields(rest)
		if len(f) < 2 {
			continue
		}
		if ppid, err := strconv.Atoi(f[1]); err == nil {
			children[ppid] = append(children[ppid], pid)
		}
	}
	return children
}

func processWords(pid int) []string {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return nil
	}
	s := string(stat)
	words := []string{}
	if i, j := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')'); i >= 0 && j > i {
		words = append(words, s[i+1:j])
	}
	cmdline, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	argv := strings.Split(string(cmdline), "\x00")
	for i, arg := range argv {
		if i >= 2 {
			break
		}
		parts := strings.Split(arg, "/")
		words = append(words, parts[len(parts)-1])
		for _, p := range parts[:len(parts)-1] {
			if a, ok := packages[p]; ok {
				words = append(words, a)
			}
		}
	}
	return words
}

// agentUnder returns the first agent in the process tree below pid: its name and process.
func agentUnder(pid int, children map[int][]int) (string, int) {
	stack := append([]int(nil), children[pid]...)
	for visited := 0; len(stack) > 0 && visited < 400; visited++ {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, w := range processWords(current) {
			w = strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(w), ".js"), ".mjs")
			for _, a := range agentNames {
				if w == a || strings.HasPrefix(w, a+"-") && a != "amp" {
					return a, current
				}
			}
		}
		stack = append(stack, children[current]...)
	}
	return "", 0
}

// sessionUnder finds Covey's session for the agent process or one of its descendants (an agent
// started through a wrapper registers the process that runs it).
func sessionUnder(pid int, children map[int][]int, sessions map[int]Session) (Session, bool) {
	stack := []int{pid}
	for visited := 0; len(stack) > 0 && visited < 200; visited++ {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if s, ok := sessions[current]; ok {
			return s, true
		}
		stack = append(stack, children[current]...)
	}
	return Session{}, false
}

// waitingOnBackground reports whether the agent has a shell child running a command (`zsh -c …`):
// with its screen idle, that is a background command it waits on. MCP and language servers are
// other programs.
func waitingOnBackground(pid int, children map[int][]int) bool {
	for _, c := range children[pid] {
		stat, err := os.ReadFile("/proc/" + strconv.Itoa(c) + "/stat")
		if err != nil {
			continue
		}
		st := string(stat)
		i, j := strings.IndexByte(st, '('), strings.LastIndexByte(st, ')')
		if i < 0 || j <= i || !shells[strings.TrimPrefix(st[i+1:j], "-")] {
			continue
		}
		cmdline, _ := os.ReadFile("/proc/" + strconv.Itoa(c) + "/cmdline")
		argv := strings.Split(string(cmdline), "\x00")
		for k := 1; k < len(argv) && k <= 2; k++ {
			if argv[k] == "-c" {
				return true
			}
		}
	}
	return false
}

func screenTail(pane string) []string {
	var tail []string
	for _, l := range strings.Split(tmux("capture-pane", "-p", "-J", "-t", pane, "-S", "-24"), "\n") {
		if strings.TrimSpace(l) != "" {
			tail = append(tail, l)
		}
	}
	return tail
}

// inputLine is the index of the agent's input line near the bottom, or -1.
func inputLine(tail []string) int {
	for i := len(tail) - 1; i > len(tail)-9 && i >= 0; i-- {
		if !input.MatchString(tail[i]) || option.MatchString(tail[i]) {
			continue
		}
		framed := i > 0 && rule.MatchString(tail[i-1])
		if framed || strings.HasPrefix(strings.TrimLeft(tail[i], " \t"), "›") { // codex has no frame
			return i
		}
	}
	return -1
}

func lastN(lines []string, n int) []string {
	if len(lines) > n {
		return lines[len(lines)-n:]
	}
	return lines
}

// Classify returns the state shown by the bottom of an agent's screen and whether a dialog is up.
func Classify(tail []string, hook string) (string, bool) {
	footer := strings.Join(lastN(tail, 5), "\n")
	line := inputLine(tail)
	var above []string
	if line >= 0 {
		for _, t := range tail[max(0, line-7):line] {
			if !rule.MatchString(t) {
				above = append(above, t)
			}
		}
	}
	if line < 0 && dialog.MatchString(strings.Join(lastN(tail, 14), "\n")) {
		return "wait", true
	}
	busy := running.MatchString(footer) || line >= 0 && strings.Contains(strings.ToLower(footer), "esc to cancel")
	for _, t := range lastN(above, 4) {
		busy = busy || progress.MatchString(t)
	}
	if busy {
		return "run", false
	}
	if hook == "wait" {
		return "wait", false
	}
	failed := hook == "err"
	for _, t := range lastN(above, 4) {
		failed = failed || errorLine.MatchString(t)
	}
	if failed {
		return "err", false
	}
	if hook == "run" {
		return "done", false // the hook saw work start and the screen is idle now
	}
	return "idle", false
}

// AgentState carries a classified state over from the last refresh and the user's view: a finished
// or failed agent keeps its icon after you look ("fin", "erred") until its next turn starts.
func AgentState(state string, dialogUp bool, previous string, seen bool) string {
	if state == "idle" && (previous == "run" || previous == "done") {
		state = "done" // finished since the user last looked
	}
	if state == "idle" && previous == "err" {
		state = "err"
	}
	if (state == "idle" || state == "done" || state == "err") && (previous == "fin" || previous == "erred") {
		state = previous
	}
	if seen && state == "wait" && !dialogUp {
		if previous == "fin" || previous == "erred" {
			state = previous
		} else {
			state = "idle"
		}
	}
	if seen && state == "done" {
		state = "fin"
	}
	if seen && state == "err" {
		state = "erred"
	}
	return state
}

// PlainState is the state of a window without an agent: a running program, a program that
// finished while you were elsewhere, or the shell prompt.
func PlainState(command, previous string, seen bool) string {
	if command != "" && !shells[command] {
		return "cmd"
	}
	if !seen && (previous == "cmd" || previous == "cmddone") {
		return "cmddone"
	}
	return "shell"
}

// CommandIcon is the circled glyph for a running program.
func CommandIcon(command string) string {
	name := strings.ToLower(command)
	if icon, ok := cmdIcons[name]; ok {
		return icon
	}
	if name != "" && name[0] >= 'a' && name[0] <= 'z' {
		return string(rune(0xF0BEC + 3*int(name[0]-'a')))
	}
	return CmdIcon
}

func compactDir(path string) string {
	if home, _ := os.UserHomeDir(); path == home || path == os.Getenv("HOME") {
		return "~"
	}
	if b := filepath.Base(strings.TrimRight(path, "/")); b != "" && b != "." && b != "/" {
		return b
	}
	return path
}

// Compact shortens a label to width characters at a word boundary, dropping filler words.
func Compact(text string, width int) string {
	var kept []string
	for i, w := range strings.Fields(text) {
		if i == 0 || !filler[strings.ToLower(w)] {
			kept = append(kept, w)
		}
	}
	r := []rune(strings.Join(kept, " "))
	if len(r) <= width {
		return string(r)
	}
	cut := string(r[:width-1])
	if r[width-1] != ' ' {
		if i := strings.LastIndexByte(cut, ' '); i >= 0 && len([]rune(cut[:i])) >= width/2 {
			cut = cut[:i]
		}
	}
	return strings.TrimRight(cut, " -:,") + "…"
}

// PromptWidth is how much of a prompt is kept on the pane for its tab label.
const PromptWidth = 120

// PromptLabel turns a submitted prompt into the pane's @agent_prompt: one line, at most
// PromptWidth characters, or "" for a message Claude injected (keep the last real prompt; the
// tab's state icon already shows that a task finished).
func PromptLabel(prompt string) string {
	if injected.MatchString(prompt) {
		return ""
	}
	r := []rune(strings.Join(strings.Fields(prompt), " "))
	if len(r) > PromptWidth {
		r = r[:PromptWidth]
	}
	return string(r)
}

// SetPanePrompt records a submitted prompt on a tmux pane (TMUX_PANE in an agent's hook) and marks
// the agent as working, so its tab shows the topic and the run icon at once.
func SetPanePrompt(pane, prompt string) {
	if pane == "" {
		return
	}
	args := []string{"set", "-pq", "-t", pane, "@agent_hook", "run"}
	if label := PromptLabel(prompt); label != "" {
		args = append(args, ";", "set", "-pq", "-t", pane, "@agent_prompt", label)
	}
	tmux(args...)
}

func agentLabel(p map[string]string, agent string, s *Session) string {
	title := strings.TrimSpace(titleGlyph.ReplaceAllString(p["pane_title"], ""))
	lower := strings.ToLower(title)
	generic := genericTitles[lower] || strings.HasPrefix(lower, agent+" - ")
	if title != "" && !generic && title != p["host_short"] {
		return title
	}
	if prompt := PromptLabel(p["@agent_prompt"]); prompt != "" {
		return prompt
	}
	if s != nil {
		if t := strings.Join(strings.Fields(s.Title), " "); t != "" {
			return t
		}
		return agent + "·new chat"
	}
	return agent + "·" + compactDir(p["pane_current_path"])
}

func plainLabel(p map[string]string) string {
	if p["automatic-rename"] != "1" {
		return p["window_name"]
	}
	dir := compactDir(p["pane_current_path"])
	if c := p["pane_current_command"]; c != "" && !shells[c] {
		return c + ":" + dir
	}
	return dir
}

// Refresh updates every window's tab options and returns the status-right summary.
func Refresh(currentSession string) string {
	format := "#{" + strings.Join(fields, "}"+sep+"#{") + "}"
	var panes []map[string]string
	for _, line := range strings.Split(tmux("list-panes", "-a", "-F", format), "\n") {
		parts := strings.Split(line, sep)
		if len(parts) != len(fields) {
			continue
		}
		p := map[string]string{}
		for i, f := range fields {
			p[f] = parts[i]
		}
		panes = append(panes, p)
	}
	if len(panes) == 0 {
		return ""
	}
	procs := processTable()
	var sessions map[int]Session
	loadSessions := func() map[int]Session {
		if sessions == nil {
			sessions = map[int]Session{}
			if Sessions != nil {
				if list, err := Sessions(); err == nil {
					for _, s := range list {
						sessions[s.PID] = s
					}
				}
			}
		}
		return sessions
	}
	var commands []string
	set := func(scope, target, name, value, current string) {
		if value == current {
			return
		}
		if value != "" {
			commands = append(commands, "set", scope, "-q", "-t", target, name, value, ";")
		} else {
			commands = append(commands, "set", scope, "-qu", "-t", target, name, ";")
		}
	}
	type pick struct {
		rank     int
		inactive bool
		state    string
		label    string
		pane     map[string]string
	}
	windows := map[string]pick{}
	var order []string
	for _, p := range panes {
		pid, _ := strconv.Atoi(p["pane_pid"])
		agent, agentPID := agentUnder(pid, procs)
		hook := p["@agent_hook"]
		seen := p["session_attached"] != "0" && p["window_active"] == "1" && p["pane_active"] == "1"
		var state, label string
		if agent != "" {
			classified, dialogUp := Classify(screenTail(p["pane_id"]), hook)
			state = AgentState(classified, dialogUp, p["@agent_pane_state"], seen)
			if (state == "done" || state == "fin" || state == "idle") && waitingOnBackground(agentPID, procs) {
				state = "bg" // the turn ended, but a background command it started still runs
			}
			// Hook signals are one-shot hints; the screen and pane state carry them on.
			newHook := hook
			if state == "run" && hook != "run" {
				newHook = "run"
			} else if (state == "idle" || state == "fin" || state == "erred") && hook != "" {
				newHook = ""
			}
			set("-p", p["pane_id"], "@agent_hook", newHook, hook)
			// Drop an injected message stored by an older hook; the label falls back meanwhile.
			if p["@agent_prompt"] != "" && PromptLabel(p["@agent_prompt"]) == "" {
				set("-p", p["pane_id"], "@agent_prompt", "", p["@agent_prompt"])
			}
			var sp *Session
			if s, ok := sessionUnder(agentPID, procs, loadSessions()); ok {
				sp = &s
			}
			label = agentLabel(p, agent, sp)
		} else {
			state = PlainState(p["pane_current_command"], p["@agent_pane_state"], seen)
			set("-p", p["pane_id"], "@agent_hook", "", hook)
			set("-p", p["pane_id"], "@agent_prompt", "", p["@agent_prompt"])
			label = plainLabel(p)
		}
		set("-p", p["pane_id"], "@agent_pane_state", state, p["@agent_pane_state"])
		c := pick{priority[state], p["pane_active"] != "1", state, label, p}
		best, ok := windows[p["window_id"]]
		if !ok {
			order = append(order, p["window_id"])
		}
		if !ok || c.rank < best.rank || c.rank == best.rank && !c.inactive && best.inactive {
			windows[p["window_id"]] = c
		}
	}

	summary := map[string]int{}
	summaryColour := map[string]string{}
	for _, id := range order {
		w := windows[id]
		p := w.pane
		icon := icons[w.state]
		if w.state == "cmd" {
			icon = CommandIcon(p["pane_current_command"])
		}
		palette := colours
		if p["@covey_tabs_palette"] == "mocha" {
			palette = mocha
		}
		col := palette[w.state]
		width, widthCur := LabelWidth, CurrentWidth
		if n, err := strconv.Atoi(p["@covey_tabs_width"]); err == nil && n > 3 {
			width = n
		}
		if n, err := strconv.Atoi(p["@covey_tabs_width_cur"]); err == nil && n > 3 {
			widthCur = n
		}
		set("-w", id, "@agent_state", w.state, p["@agent_state"])
		set("-w", id, "@agent_icon", icon, p["@agent_icon"])
		set("-w", id, "@agent_icon_style", "fg="+col[0]+",bold", p["@agent_icon_style"])
		set("-w", id, "@agent_style", "fg="+col[1], p["@agent_style"])
		set("-w", id, "@agent_label", Compact(w.label, width), p["@agent_label"])
		set("-w", id, "@agent_label_cur", Compact(w.label, widthCur), p["@agent_label_cur"])
		summaryColour[w.state] = col[0]
		switch w.state {
		case "wait", "err", "done", "run", "bg": // agents only
			other := currentSession != "" && p["session_name"] != currentSession
			if !other || w.state == "wait" || w.state == "err" { // other sessions: only what needs you
				summary[w.state]++
			}
		}
	}
	if len(commands) > 0 {
		tmux(commands[:len(commands)-1]...)
	}
	var out strings.Builder
	for _, s := range []string{"wait", "err", "done", "run", "bg"} {
		if n := summary[s]; n > 0 {
			out.WriteString("#[fg=" + summaryColour[s] + ",bold]" + icons[s] + "  " + strconv.Itoa(n) + "#[default] ")
		}
	}
	return strings.TrimRight(out.String(), " ")
}

// Main runs `tmux-tabs refresh [SESSION]` and returns what the status line prints. It never fails:
// the bar must not show an error.
func Main(args []string) (out string) {
	if len(args) < 1 || args[0] != "refresh" || len(args) > 2 {
		return "usage: covey tmux-tabs refresh [SESSION]"
	}
	defer func() {
		if recover() != nil {
			out = ""
		}
	}()
	session := ""
	if len(args) == 2 {
		session = args[1]
	}
	return Refresh(session)
}
