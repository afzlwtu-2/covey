//go:build !slim || agents || mcp

// Reads the last user requests and agent replies of a chat from Covey journals and Claude, Codex, Qwen and Antigravity transcripts (chat_summary), and finds non-project resume folders (sessions_find), so agents never parse JSONL themselves.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"covey/internal/agentchat"
)

// transcriptTail is how much of a transcript's end chat summaries read.
const transcriptTail = 6 << 20

// chatTurn is one user request or the agent's final reply to it.
type chatTurn struct {
	Role string `json:"role"` // "user" or "agent"
	Time string `json:"time_utc,omitempty"`
	Text string `json:"text"`
}

type transcriptEntry struct {
	id   string
	role string
	text string
	ms   int64
}

func chatSummaryTools() []mcpTool {
	return []mcpTool{
		{Name: "chat_summary", Description: "The last n turns (user requests and the agent's final reply to each) of a chat, read from its Covey journal or its Claude, Codex, Qwen or Antigravity transcript. Use it to learn what an earlier chat asked for and how it ended instead of reading transcripts.",
			Schema: schema(map[string]string{"chat_id": "A Covey chat or terminal ID, an agent's native session ID, or a transcript path from project_recent_chats.", "n": "integer: Turns to return (default 6, max 40).", "chars": "integer: Characters kept per turn (default 1500)."}, "chat_id"),
			run:    toolChatSummary},
		{Name: "sessions_find", Description: "Find resumable non-project work folders (~/.afzl-covey/sessions/<slug>/): each one's SESSION.md fields and resume command. Call it only when the owner asks to resume such a task.",
			Schema: schema(map[string]string{"query": "Words to match in the slug, session name or notes (empty lists all)."}),
			run:    toolSessionsFind},
	}
}

// clipText trims s to about max characters on a rune boundary, collapsing blank runs.
func clipText(s string, max int) string {
	s = strings.TrimSpace(s)
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	if max <= 0 || len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut]) + "…"
}

// readTailLines returns the complete lines in the last max bytes of path.
func readTailLines(path string, max int64) ([][]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	start := int64(0)
	if st.Size() > max {
		start = st.Size() - max
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 32<<20)
	var lines [][]byte
	first := start > 0
	for sc.Scan() {
		if first {
			first = false // a partial line
			continue
		}
		b := bytes.TrimSpace(sc.Bytes())
		if len(b) > 0 {
			lines = append(lines, append([]byte(nil), b...))
		}
	}
	return lines, sc.Err()
}

// userRequest strips the wrappers agents and Covey put around what the owner typed.
func userRequest(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "<USER_REQUEST>"); i >= 0 {
		s = s[i+len("<USER_REQUEST>"):]
		if j := strings.Index(s, "</USER_REQUEST>"); j >= 0 {
			s = s[:j]
		}
	}
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "[Covey: ") {
		if i := strings.Index(s, "]\n\n"); i >= 0 {
			s = strings.TrimSpace(s[i+3:])
		}
	}
	for _, marker := range []string{"\n\n(Covey: ", "\n\n(Covey handoff: ", "\n\n(Covey failover: ", "\n\n(Covey plan: ", "\n\n(Covey loop mode: "} {
		if i := strings.Index(s, marker); i >= 0 {
			s = s[:i]
		}
	}
	s = strings.TrimSpace(s)
	// Notes the CLIs add as user messages: <system-reminder>, <environment_context>, AGENTS.md…
	if s == "" || strings.HasPrefix(s, "<") || strings.HasPrefix(s, "Caveat:") || strings.HasPrefix(s, "# AGENTS.md instructions") {
		return ""
	}
	return s
}

func parseTime(raw json.RawMessage, alt string) int64 {
	var n int64
	if json.Unmarshal(raw, &n) == nil && n > 0 {
		return n
	}
	var s string
	_ = json.Unmarshal(raw, &s)
	for _, v := range []string{s, alt} {
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

// textBlocks joins the text of Claude content (a string or blocks); toolResult reports a
// user line that only carries tool results.
func textBlocks(raw json.RawMessage) (text string, toolResult bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, false
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return "", false
	}
	var b strings.Builder
	for _, p := range parts {
		switch p.Type {
		case "text", "input_text", "output_text":
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString(p.Text)
		case "tool_result":
			toolResult = true
		}
	}
	return b.String(), toolResult
}

// parseTranscriptLine reads one line of any supported transcript format.
func parseTranscriptLine(line []byte) (transcriptEntry, bool) {
	var l struct {
		// Covey journal (items.jsonl)
		ID   string          `json:"id"`
		Kind string          `json:"kind"`
		Text string          `json:"text"`
		Time json.RawMessage `json:"time"`
		// Claude Code, Qwen Code, Codex
		UUID       string          `json:"uuid"`
		Type       string          `json:"type"`
		Timestamp  string          `json:"timestamp"`
		Meta       bool            `json:"isMeta"`
		Sidechain  bool            `json:"isSidechain"`
		Provenance string          `json:"provenance"`
		Message    json.RawMessage `json:"message"`
		Payload    json.RawMessage `json:"payload"`
		// Antigravity
		Content   string `json:"content"`
		CreatedAt string `json:"created_at"`
		Step      *int   `json:"step_index"`
	}
	if json.Unmarshal(line, &l) != nil {
		return transcriptEntry{}, false
	}
	switch {
	case l.Kind != "": // Covey journal
		switch l.Kind {
		case agentchat.KindUser:
			return transcriptEntry{id: l.ID, role: "user", text: userRequest(l.Text), ms: parseTime(l.Time, "")}, true
		case agentchat.KindText:
			return transcriptEntry{id: l.ID, role: "agent", text: l.Text, ms: parseTime(l.Time, "")}, true
		}
	case l.Type == "response_item": // Codex
		var p struct {
			Type    string          `json:"type"`
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(l.Payload, &p) != nil || p.Type != "message" {
			break
		}
		text, _ := textBlocks(p.Content)
		ms := parseTime(nil, l.Timestamp)
		switch p.Role {
		case "user":
			return transcriptEntry{role: "user", text: userRequest(text), ms: ms}, true
		case "assistant":
			return transcriptEntry{role: "agent", text: text, ms: ms}, true
		}
	case (l.Type == "user" || l.Type == "assistant") && len(l.Message) > 0: // Claude, Qwen
		if l.Meta || l.Sidechain {
			break
		}
		var m struct {
			Content json.RawMessage `json:"content"`
			Parts   []struct {
				Text    string `json:"text"`
				Thought bool   `json:"thought"`
			} `json:"parts"`
		}
		if json.Unmarshal(l.Message, &m) != nil {
			break
		}
		var text string
		if len(m.Content) > 0 {
			t, toolResult := textBlocks(m.Content)
			if toolResult {
				break
			}
			text = t
		} else {
			var parts []string
			for _, p := range m.Parts {
				if !p.Thought && strings.TrimSpace(p.Text) != "" {
					parts = append(parts, p.Text)
				}
			}
			text = strings.Join(parts, "\n")
		}
		ms := parseTime(nil, l.Timestamp)
		if l.Type == "user" {
			if l.Provenance != "" && l.Provenance != "real_user" {
				break
			}
			return transcriptEntry{id: l.UUID, role: "user", text: userRequest(text), ms: ms}, true
		}
		return transcriptEntry{id: l.UUID, role: "agent", text: text, ms: ms}, true
	case l.Step != nil && l.Type == "USER_INPUT": // Antigravity
		return transcriptEntry{role: "user", text: userRequest(l.Content), ms: parseTime(nil, l.CreatedAt)}, true
	case l.Step != nil && l.Type == "PLANNER_RESPONSE":
		return transcriptEntry{role: "agent", text: l.Content, ms: parseTime(nil, l.CreatedAt)}, true
	}
	return transcriptEntry{}, false
}

// transcriptTurns returns the user requests and each one's final agent reply, oldest first.
// A request without a reply (the turn was cut off or still runs) ends the list.
func transcriptTurns(path string) ([]chatTurn, error) {
	lines, err := readTailLines(path, transcriptTail)
	if err != nil {
		return nil, err
	}
	var entries []transcriptEntry
	byID := map[string]int{}
	for _, line := range lines {
		en, ok := parseTranscriptLine(line)
		if !ok || strings.TrimSpace(en.text) == "" {
			continue
		}
		// Covey journals rewrite an item as it streams; keep its last version in place.
		if en.id != "" {
			if i, seen := byID[en.id]; seen && entries[i].role == en.role {
				entries[i] = en
				continue
			}
			byID[en.id] = len(entries)
		}
		entries = append(entries, en)
	}
	var turns []chatTurn
	stamp := func(ms int64) string {
		if ms <= 0 {
			return ""
		}
		return time.UnixMilli(ms).UTC().Format(time.RFC3339)
	}
	for _, en := range entries {
		t := chatTurn{Role: en.role, Time: stamp(en.ms), Text: strings.TrimSpace(en.text)}
		if en.role == "agent" && len(turns) > 0 && turns[len(turns)-1].Role == "agent" {
			turns[len(turns)-1] = t // only the reply's last message
			continue
		}
		turns = append(turns, t)
	}
	return turns, nil
}

// lastExchange is a chat's last request and the agent's final reply after it ("" when the
// turn has no reply yet).
func lastExchange(turns []chatTurn, max int) (request, reply string, open bool) {
	for i := len(turns) - 1; i >= 0; i-- {
		if turns[i].Role == "user" {
			request = clipText(turns[i].Text, max)
			if i+1 < len(turns) {
				reply = clipText(turns[i+1].Text, max)
			}
			return request, reply, reply == ""
		}
	}
	if len(turns) > 0 {
		reply = clipText(turns[len(turns)-1].Text, max)
	}
	return "", reply, false
}

// transcriptAllowed keeps chat_summary to agent transcripts and Covey journals.
func transcriptAllowed(state, path string) bool {
	home, _ := os.UserHomeDir()
	p := filepath.Clean(path)
	if !strings.HasSuffix(p, ".jsonl") {
		return false
	}
	for _, root := range []string{
		filepath.Join(state, "agentchat"),
		filepath.Join(home, ".claude", "projects"), filepath.Join(home, ".codex", "sessions"),
		filepath.Join(home, ".qwen", "projects"), filepath.Join(home, ".gemini"),
	} {
		if strings.HasPrefix(p, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// chatTranscript resolves a chat ID, native session ID or transcript path to a file.
func (e *mcpEnv) chatTranscript(ctx context.Context, id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errors.New("chat_id is required")
	}
	if filepath.IsAbs(id) {
		if !transcriptAllowed(e.state, id) {
			return "", errors.New("not an agent transcript or Covey chat journal")
		}
		if _, err := os.Stat(id); err != nil {
			return "", err
		}
		return id, nil
	}
	if strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return "", errors.New("invalid chat id")
	}
	journal := func(chat string) string {
		p := filepath.Join(e.state, "agentchat", "sessions", chat, "items.jsonl")
		if st, err := os.Stat(p); err == nil && st.Size() > 0 {
			return p
		}
		return ""
	}
	var ov struct {
		Sessions []agentchat.Info `json:"sessions"`
	}
	if e.chatAPI(ctx, http.MethodGet, allChats, nil, &ov) == nil {
		for _, s := range ov.Sessions {
			if s.ID == id || s.NativeID == id {
				if p := firstNonEmptyString(journal(s.ID), nativeTranscriptPath(s.Provider, s.NativeID)); p != "" {
					return p, nil
				}
			}
		}
	}
	var cli struct {
		Sessions []agentchat.CLISession `json:"sessions"`
	}
	if e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/cli", nil, &cli) == nil {
		for _, c := range cli.Sessions {
			if c.ID == id || c.NativeID == id {
				if p := firstNonEmptyString(c.Transcript, nativeTranscriptPath(c.Provider, c.NativeID)); p != "" {
					return p, nil
				}
			}
		}
	}
	if p := journal(id); p != "" {
		return p, nil
	}
	for _, provider := range []string{"claude", "codex", "qwen", "agy"} {
		if p := nativeTranscriptPath(provider, id); p != "" {
			return p, nil
		}
	}
	return "", errors.New("no transcript found for " + id + " (project_recent_chats lists chat IDs and paths)")
}

func toolChatSummary(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	path, err := e.chatTranscript(ctx, argString(a, "chat_id"))
	if err != nil {
		return nil, err
	}
	n := min(max(argInt(a, "n", 6), 1), 40)
	chars := min(max(argInt(a, "chars", 1500), 80), 20000)
	turns, err := transcriptTurns(path)
	if err != nil {
		return nil, err
	}
	total := len(turns)
	if len(turns) > n {
		turns = turns[len(turns)-n:]
	}
	for i := range turns {
		turns[i].Text = clipText(turns[i].Text, chars)
	}
	out := map[string]any{"transcript": path, "turns": turns, "shown": len(turns), "total_turns_read": total}
	if len(turns) > 0 && turns[len(turns)-1].Role == "user" {
		out["note"] = "The last request has no reply in the transcript: that turn was cut off or is still running."
	}
	return out, nil
}

// --- sessions_find ---

type resumeSession struct {
	Slug    string            `json:"slug"`
	Folder  string            `json:"folder"`
	Fields  map[string]string `json:"fields,omitempty"`
	Resume  string            `json:"resume,omitempty"`
	Files   []string          `json:"files,omitempty"`
	Updated string            `json:"updated_utc,omitempty"`
}

// sessionFields reads SESSION.md's "| key | value |" rows or "- key: value" lines.
func sessionFields(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		var k, v string
		if strings.HasPrefix(line, "|") {
			cells := strings.Split(strings.Trim(line, "|"), "|")
			if len(cells) < 2 {
				continue
			}
			k, v = cells[0], strings.Join(cells[1:], "|")
		} else if rest, ok := strings.CutPrefix(line, "- "); ok {
			var found bool
			if k, v, found = strings.Cut(rest, ":"); !found {
				continue
			}
		} else {
			continue
		}
		k = strings.ToLower(strings.Trim(strings.TrimSpace(k), "*`"))
		v = strings.Trim(strings.TrimSpace(v), "`")
		if k == "" || v == "" || strings.Trim(k, "-: ") == "" || k == "field" {
			continue
		}
		out[k] = v
	}
	return out
}

func sessionsRoot() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".afzl-covey", "sessions")
}

func findResumeSessions(root, query string) []resumeSession {
	dirs, _ := os.ReadDir(root)
	q := strings.ToLower(strings.TrimSpace(query))
	var out []resumeSession
	for _, d := range dirs {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		folder := filepath.Join(root, d.Name())
		text, _ := os.ReadFile(filepath.Join(folder, "SESSION.md"))
		if q != "" {
			hay := strings.ToLower(d.Name() + "\n" + string(text))
			for _, name := range []string{"PROGRESS.md", "HANDOFF.md"} {
				if b, err := os.ReadFile(filepath.Join(folder, name)); err == nil && len(b) < 256<<10 {
					hay += "\n" + strings.ToLower(string(b))
				}
			}
			match := true
			for _, w := range strings.Fields(q) {
				if !strings.Contains(hay, w) {
					match = false
					break
				}
			}
			if !match {
				continue
			}
		}
		s := resumeSession{Slug: d.Name(), Folder: folder, Fields: sessionFields(string(text))}
		s.Resume = s.Fields["resume"]
		var newest time.Time
		entries, _ := os.ReadDir(folder)
		for _, f := range entries {
			if info, err := f.Info(); err == nil && info.Mode().IsRegular() {
				s.Files = append(s.Files, f.Name())
				if info.ModTime().After(newest) {
					newest = info.ModTime()
				}
			}
		}
		if !newest.IsZero() {
			s.Updated = newest.UTC().Format(time.RFC3339)
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated > out[j].Updated })
	return out
}

func toolSessionsFind(_ context.Context, _ *mcpEnv, a map[string]any) (any, error) {
	root := sessionsRoot()
	list := findResumeSessions(root, argString(a, "query"))
	return map[string]any{"root": root, "count": len(list), "sessions": list,
		"hint": "Resume one only when the owner asks: read its PROGRESS.md and HANDOFF.md, then continue there (no lock, index or .git in these folders)."}, nil
}
