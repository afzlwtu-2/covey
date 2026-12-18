// Notices when a chat's agent keeps hitting the same failure (the same tool and normalised error, hashed with XXH64) so the owner can give it a stronger model, and counts it per agent and model in STATE/agentchat/stuck.json for comparison.
package agentchat

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/cespare/xxhash/v2"
)

// DefaultStuckAfter is how many attempts with the same failure mark a chat stuck. Measured on
// this laptop's 54 chats (17,300 tool calls): 3 marked three real loops (the same test, a hung
// driver, the same end-to-end failure) and nothing else; 2 marked 21, mostly a single retry.
const DefaultStuckAfter = 3

const (
	// stuckWindow is how many finished tool calls a failure is remembered without coming back.
	stuckWindow = 40
	// stuckRecent is how many stuck events the benchmark keeps.
	stuckRecent = 50
)

// Stuck is a failure the agent keeps repeating.
type Stuck struct {
	Signature string `json:"signature"` // XXH64 of the tool and the normalised error, hex
	Tool      string `json:"tool"`      // the tool, with a command's program (Bash: go test)
	Error     string `json:"error"`     // the error line as the agent last saw it
	Count     int    `json:"count"`     // attempts that failed this way
	Since     int64  `json:"since"`     // the first of them (unix ms)
	At        int64  `json:"at"`        // when the chat was marked stuck (unix ms)
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
}

// StuckAfterN is the device's threshold (0: off).
func (s Settings) StuckAfterN() int {
	if s.StuckAfter == nil {
		return DefaultStuckAfter
	}
	return *s.StuckAfter
}

// failTrack remembers a chat's recent failures by signature. It lives only in memory: after a
// restart a chat starts counting again (its Stuck mark stays until that tool succeeds).
type failTrack struct {
	calls int // finished top-level tool calls
	sigs  map[uint64]*failSeen
}

type failSeen struct {
	key      string
	count    int   // attempts
	first    int64 // the first attempt's start (unix ms)
	lastDone int64 // when the last attempt's failure came in (unix ms)
	lastCall int   // failTrack.calls then
	flagged  bool  // the chat was marked stuck on it
}

// toolNote is what a finished tool call means for the stuck check (handled outside s.mu).
type toolNote struct {
	failed  bool
	key     string
	sig     uint64
	line    string
	count   int // attempts so far with this signature (0: not counted)
	first   int64
	cleared bool // the chat's Stuck mark no longer holds
}

func toolStatus(it *Item) string {
	if it == nil || it.Tool == nil {
		return ""
	}
	return it.Tool.Status
}

// noteToolLocked follows a top-level tool call that just finished (running → done or failed).
// History an agent replays never ran here, so it never counts. s.mu must be held.
func (s *Session) noteToolLocked(was string, it *Item) (toolNote, bool) {
	if s.quiet || it.Kind != KindTool || it.Tool == nil || it.Parent != "" || was != "running" {
		return toolNote{}, false
	}
	st := it.Tool.Status
	if st != "done" && st != "failed" {
		return toolNote{}, false
	}
	stuckSig, stuckTool := "", ""
	if s.info.Stuck != nil {
		stuckSig, stuckTool = s.info.Stuck.Signature, s.info.Stuck.Tool
	}
	return s.fails.observe(it.Tool, it.Time, s.m.stuckNow(), stuckSig, stuckTool), true
}

// observe counts one finished tool call (t.Status done or failed) that started at start (unix
// ms, 0: unknown) and whose result came in at now. stuckSig and stuckTool are the current stuck
// mark, which the note reports as cleared when it no longer holds.
func (f *failTrack) observe(t *Tool, start, now int64, stuckSig, stuckTool string) toolNote {
	if f.sigs == nil {
		f.sigs = map[uint64]*failSeen{}
	}
	f.calls++
	key := toolKey(t)
	n := toolNote{failed: t.Status == "failed", key: key}
	drop := func(sig uint64) {
		delete(f.sigs, sig)
		if sigHex(sig) == stuckSig {
			n.cleared = true
		}
	}
	for sig, e := range f.sigs {
		if f.calls-e.lastCall > stuckWindow {
			drop(sig)
		}
	}
	if t.Status != "failed" {
		// The same tool or program works now: its failures are behind.
		for sig, e := range f.sigs {
			if e.key == key {
				drop(sig)
			}
		}
		if stuckTool == key {
			n.cleared = true
		}
		return n
	}
	if repeatExempt(t) {
		return n
	}
	line := failureLine(t.Output, t.Kind == "exec")
	if line == "" {
		return n // no error to compare (grep found nothing, a test command printed only results)
	}
	sig := failureSignature(key, line)
	e := f.sigs[sig]
	if e == nil {
		e = &failSeen{key: key, first: start}
		f.sigs[sig] = e
	}
	e.lastCall = f.calls
	// Calls made before the last failure of this kind came back ran in the same batch (parallel
	// tool calls): the agent had not seen the error yet, so they are one attempt.
	if start > 0 && start < e.lastDone {
		return n
	}
	e.lastDone = now
	e.count++
	n.sig, n.line, n.count, n.first = sig, line, e.count, e.first
	return n
}

// forgetFailuresLocked starts the count again (a new model or effort gets its own chance).
// s.mu must be held (Configure calls it from an update).
func (s *Session) forgetFailuresLocked(i *Info) {
	s.fails = failTrack{}
	i.Stuck = nil
}

// afterTool counts a finished tool call and marks the chat stuck when a failure came back
// Settings.StuckAfter times.
func (m *Manager) afterTool(s *Session, n toolNote) {
	if m == nil {
		return
	}
	info := s.Info()
	m.countToolCall(info, n.failed)
	if n.cleared {
		s.updateQuiet(func(i *Info) { i.Stuck = nil })
	}
	if n.count < 2 {
		return
	}
	set := m.Settings()
	k := set.StuckAfterN()
	if k <= 0 || n.count < k {
		return
	}
	s.mu.Lock()
	e := s.fails.sigs[n.sig]
	first := e != nil && !e.flagged
	if e != nil {
		e.flagged = true
	}
	s.mu.Unlock()
	now := nowMS()
	st := &Stuck{Signature: sigHex(n.sig), Tool: n.key, Error: clipN(n.line, 240), Count: n.count, Since: n.first,
		At: now, Model: chatModel(info), Effort: info.Effort}
	s.update(func(i *Info) {
		if first {
			i.StuckTimes++
		} else if i.Stuck != nil && i.Stuck.Signature == st.Signature {
			st.At = i.Stuck.At
		}
		i.Stuck = st
	})
	if !first {
		return
	}
	m.recordStuck(info, st)
	if set.StuckNote {
		go m.stuckNote(s, st)
	}
}

// stuckNote tells the working agent that it repeats itself, as a Covey message in the chat.
func (m *Manager) stuckNote(s *Session, st *Stuck) {
	if !s.Info().busy() || s.driver() == nil {
		return
	}
	text := stuckText(st)
	id := "u-" + newID()
	s.upsert(Item{ID: id, Kind: KindUser, Text: text})
	m.sendLive(s, queuedMsg{text: text, item: id}, false)
}

// stuckNow is when a failure came in (Manager.stuckClock lets tests replaying journals set it).
func (m *Manager) stuckNow() int64 {
	if m != nil && m.stuckClock != nil {
		return m.stuckClock()
	}
	return nowMS()
}

func chatModel(i Info) string { return firstNonEmpty(i.ResolvedModel, i.Model, "default") }

func sigHex(sig uint64) string { return fmt.Sprintf("%016x", sig) }

// --- signatures ---

var (
	// pollRE: waiting and polling commands fail by design until what they wait for is there.
	pollRE   = regexp.MustCompile(`(^|[\s;&|(])(sleep|watch|until|while|wait|timeout)\b`)
	exitRE   = regexp.MustCompile(`(?i)^exit code (\d+)`)
	errorRE  = regexp.MustCompile(`(?i)(error|fail|panic|exception|not found|no such|undefined|cannot|can't|could not|couldn't|denied|refused|timed out|timeout|invalid|unknown|unexpected|missing|fatal|not defined|does not exist|doesn't exist|unable|mismatch|conflict)`)
	noiseRE  = regexp.MustCompile(`(?i)^(warning|warn\b|note:|info\b|hint:|deprecat|future versions|\[skipping|full output|╞|══|─|traceback \(most recent|exit code \d+$)`)
	assignRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	shellRE  = regexp.MustCompile(`(?s)^(?:/usr/bin/|/bin/)?(?:ba|z|fi)?sh -l?c (['"])(.*)['"]\s*$`)
	splitRE  = regexp.MustCompile(`&&|\|\||;|\||\n`)
	heredoc  = regexp.MustCompile(`<<-?\s*['"]?([A-Za-z_][A-Za-z0-9_]*)['"]?`)
	// The lines that name a failure best, in order: a Go test, a Dart/Flutter test, an
	// exception (its last line), a compiler error with its position.
	bestLines = []struct {
		re   *regexp.Regexp
		last bool
	}{
		{regexp.MustCompile(`^--- FAIL: \S+`), false},
		{regexp.MustCompile(`\[E\]$`), false},
		{regexp.MustCompile(`^[\w.]*(Error|Exception)\b:?`), true},
		{regexp.MustCompile(`(?i):\d+(:\d+)?: .*(error|undefined|cannot|expected|not )`), false},
	}
	jsonErrRE = regexp.MustCompile(`"(error|message|text)"\s*:\s*"((?:[^"\\]|\\.)*)"`)
)

// subcommands are programs whose first argument says what ran (go test, flutter analyze).
var subcommands = map[string]bool{"go": true, "flutter": true, "dart": true, "npm": true, "pnpm": true, "yarn": true,
	"cargo": true, "git": true, "python": true, "python3": true, "bash": true, "sh": true, "adb": true, "covey": true,
	"make": true, "uv": true, "pytest": true, "gradle": true, "./gradlew": true, "docker": true, "kubectl": true}

// passive are commands that only set up, print or trim another command's output.
var passive = map[string]bool{"cd": true, "export": true, "set": true, "echo": true, "printf": true, "true": true,
	"date": true, "then": true, "do": true, "done": true, "fi": true, "else": true, "{": true, "}": true, "(": true,
	")": true, "head": true, "tail": true, "tee": true, "sort": true, "wc": true, "cat": true, "local": true}

// toolKey names what failed: the tool, and for a command the program that decides its result
// (the last one that is not cd, echo, tail and the like), so `cd app && flutter test | tail`
// is "Bash: flutter test" whatever the agent pipes it through.
func toolKey(t *Tool) string {
	name := t.Name
	switch {
	case strings.HasPrefix(name, "MCP Tool "): // Antigravity, as an exec call
		return strings.TrimPrefix(name, "MCP Tool ")
	case strings.HasPrefix(name, "File "): // Antigravity names file tools by their path
		return "File"
	case t.Kind != "exec":
		return name
	}
	cmd := t.Input
	if cmd == "" {
		cmd, name = t.Name, "Run" // Antigravity titles a command with the command itself
	}
	if p := commandProgram(cmd); p != "" {
		return name + ": " + p
	}
	return name
}

// commandProgram is the last program a shell command line runs, without heredoc bodies.
func commandProgram(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if m := shellRE.FindStringSubmatch(cmd); m != nil {
		cmd = m[2]
	}
	var lines []string
	end := ""
	for _, l := range strings.Split(cmd, "\n") {
		if end != "" {
			if strings.TrimSpace(l) == end {
				end = ""
			}
			continue
		}
		if m := heredoc.FindStringSubmatch(l); m != nil {
			end = m[1]
		}
		lines = append(lines, l)
	}
	last := ""
	for _, part := range splitRE.Split(strings.Join(lines, "\n"), -1) {
		w := strings.Fields(part)
		for len(w) > 0 && assignRE.MatchString(w[0]) {
			w = w[1:]
		}
		if len(w) == 0 || passive[w[0]] {
			continue
		}
		prog := filepath.Base(w[0])
		if subcommands[w[0]] || subcommands[prog] {
			for _, a := range w[1:] {
				if strings.HasPrefix(a, "-") {
					if a == "-C" || a == "-c" {
						break // a directory or script follows: the program is enough
					}
					continue
				}
				prog += " " + filepath.Base(strings.Trim(a, `'"`))
				break
			}
		}
		last = prog
	}
	return last
}

// repeatExempt: calls whose failure says nothing about being stuck (waiting and polling
// commands, and commands killed by a signal, such as the owner's stop or a timeout).
func repeatExempt(t *Tool) bool {
	if t.Kind == "exec" && pollRE.MatchString(firstNonEmpty(t.Input, t.Name)) {
		return true
	}
	if m := exitRE.FindStringSubmatch(strings.TrimSpace(t.Output)); m != nil {
		if n, _ := strconv.Atoi(m[1]); n > 128 {
			return true
		}
	}
	return false
}

// failureLine is the line of a failed call's output that says what went wrong, or "" when there
// is none. A command must print a recognisable error (a grep that found nothing exits 1 without
// one); any other tool's output is its error.
func failureLine(out string, command bool) string {
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimLeft(strings.TrimSpace(strings.Trim(strings.TrimSpace(l), "`")), "…")
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, unwrapJSONError(l))
		}
	}
	for _, b := range bestLines {
		var hit string
		for _, l := range lines {
			if b.re.MatchString(l) {
				hit = l
				if !b.last {
					break
				}
			}
		}
		if hit != "" {
			return hit
		}
	}
	for _, l := range lines {
		if !noiseRE.MatchString(l) && errorRE.MatchString(l) {
			return l
		}
	}
	if !command {
		for _, l := range lines {
			if !noiseRE.MatchString(l) {
				return l
			}
		}
	}
	return ""
}

// unwrapJSONError takes the message out of a JSON error (MCP results arrive wrapped once by
// Claude Code and twice by Codex), so every agent shows and hashes the same text.
func unwrapJSONError(l string) string {
	for range 3 {
		if !strings.HasPrefix(l, "{") {
			return l
		}
		var found string
		for _, m := range jsonErrRE.FindAllStringSubmatch(l, -1) {
			if v, err := strconv.Unquote(`"` + m[2] + `"`); err == nil && strings.TrimSpace(v) != "" {
				found = strings.TrimSpace(v)
				if m[1] == "error" {
					break
				}
			}
		}
		if found == "" {
			return l
		}
		l = found
	}
	return l
}

var normRules = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`\x1b\[[0-9;]*m`), ""},
	{regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`), "<id>"},
	{regexp.MustCompile(`\d{4}-\d\d-\d\d[t ]\d\d:\d\d(:\d\d(\.\d+)?)?z?`), "<time>"},
	{regexp.MustCompile(`(file://)?(~|\.{1,2})?(/[\w.@+~-]+)+/?`), "<path>"},
	{regexp.MustCompile(`\b[\w.-]+\.(go|dart|py|kt|java|ts|tsx|js|rs|c|h|cc|sh|json|yaml|yml|toml|md|txt|log|xml)\b`), "<file>"},
	{regexp.MustCompile(`\b0x[0-9a-f]+\b|\b[0-9a-f]{7,}\b`), "<hex>"},
	{regexp.MustCompile(`\d+(\.\d+)?(ms|µs|ns|s|m|h)?\b`), "<n>"},
	{regexp.MustCompile(`\s+`), " "},
}

// normalizeFailure keeps what an error says and drops what changes between attempts: paths,
// file names, line numbers, times, durations, IDs and temporary names.
func normalizeFailure(line string) string {
	s := strings.ToLower(line)
	for _, r := range normRules {
		s = r.re.ReplaceAllString(s, r.with)
	}
	s = strings.TrimSpace(s)
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

// failureSignature hashes a tool and its normalised error with XXH64.
func failureSignature(key, line string) uint64 {
	return xxhash.Sum64String(key + "\x00" + normalizeFailure(line))
}

// --- benchmark ---

// StuckStat is how often one agent and model got stuck.
type StuckStat struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort,omitempty"`
	Calls    int64  `json:"calls"`  // tool calls that finished
	Failed   int64  `json:"failed"` // of them, failed
	Stuck    int64  `json:"stuck"`  // times a chat got stuck
}

// StuckEvent is one chat getting stuck.
type StuckEvent struct {
	Chat     string `json:"chat"`
	Title    string `json:"title,omitempty"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort,omitempty"`
	Tool     string `json:"tool"`
	Error    string `json:"error"`
	Count    int    `json:"count"`
	At       int64  `json:"at"`
}

// StuckReport is GET /v1/chat/stuck: the threshold, the counts by agent and model (most stuck
// per tool call first) and the latest events.
type StuckReport struct {
	After  int          `json:"after"`
	Note   bool         `json:"note,omitempty"`
	Models []StuckStat  `json:"models"`
	Recent []StuckEvent `json:"recent"`
	// Session is what a terminal session (?agent=&session=) keeps repeating now.
	Session *Stuck `json:"session,omitempty"`
}

type stuckStore struct {
	Models map[string]*StuckStat `json:"models"`
	Recent []StuckEvent          `json:"recent,omitempty"`
	dirty  bool
}

func (m *Manager) stuckPath() string { return filepath.Join(m.State, "agentchat", "stuck.json") }

// stuckLocked loads the store once. m.stuckMu must be held.
func (m *Manager) stuckLocked() *stuckStore {
	if m.stuck == nil {
		st := &stuckStore{}
		if m.State != "" {
			if b, err := os.ReadFile(m.stuckPath()); err == nil {
				_ = json.Unmarshal(b, st)
			}
		}
		if st.Models == nil {
			st.Models = map[string]*StuckStat{}
		}
		m.stuck = st
	}
	return m.stuck
}

func (st *stuckStore) stat(i Info) *StuckStat {
	model := chatModel(i)
	key := i.Provider + "/" + model + "/" + i.Effort
	s := st.Models[key]
	if s == nil {
		s = &StuckStat{Provider: i.Provider, Model: model, Effort: i.Effort}
		st.Models[key] = s
	}
	return s
}

func (m *Manager) countToolCall(i Info, failed bool) {
	m.stuckMu.Lock()
	defer m.stuckMu.Unlock()
	st := m.stuckLocked()
	s := st.stat(i)
	s.Calls++
	if failed {
		s.Failed++
	}
	st.dirty = true
}

func (m *Manager) recordStuck(i Info, ev *Stuck) {
	m.stuckMu.Lock()
	defer m.stuckMu.Unlock()
	st := m.stuckLocked()
	st.stat(i).Stuck++
	st.Recent = append(st.Recent, StuckEvent{Chat: i.ID, Title: i.Title, Provider: i.Provider, Model: ev.Model,
		Effort: ev.Effort, Tool: ev.Tool, Error: ev.Error, Count: ev.Count, At: ev.At})
	if len(st.Recent) > stuckRecent {
		st.Recent = slices.Clone(st.Recent[len(st.Recent)-stuckRecent:])
	}
	st.dirty = true
}

// saveStuck writes the benchmark when it changed (with the journals, see flush).
func (m *Manager) saveStuck() {
	if m.State == "" {
		return
	}
	m.stuckMu.Lock()
	defer m.stuckMu.Unlock()
	if m.stuck == nil || !m.stuck.dirty {
		return
	}
	b, err := json.MarshalIndent(m.stuck, "", " ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(m.stuckPath()), 0o700)
	if writeAtomic(m.stuckPath(), b) == nil {
		m.stuck.dirty = false
	}
}

// StuckReport is the benchmark: which agents and models get stuck, per tool call.
func (m *Manager) StuckReport() StuckReport {
	set := m.Settings()
	m.stuckMu.Lock()
	defer m.stuckMu.Unlock()
	st := m.stuckLocked()
	r := StuckReport{After: set.StuckAfterN(), Note: set.StuckNote, Models: []StuckStat{}, Recent: []StuckEvent{}}
	for _, s := range st.Models {
		r.Models = append(r.Models, *s)
	}
	rate := func(s StuckStat) float64 { return float64(s.Stuck) / float64(max(s.Calls, 1)) }
	slices.SortFunc(r.Models, func(a, b StuckStat) int {
		switch ra, rb := rate(a), rate(b); {
		case ra != rb:
			if ra > rb {
				return -1
			}
			return 1
		case a.Calls != b.Calls:
			return int(b.Calls - a.Calls)
		}
		return strings.Compare(a.Provider+a.Model, b.Provider+b.Model)
	})
	for i := len(st.Recent) - 1; i >= 0; i-- {
		r.Recent = append(r.Recent, st.Recent[i])
	}
	return r
}
