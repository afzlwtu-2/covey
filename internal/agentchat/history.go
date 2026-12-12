// Sessions the agents saved themselves, wherever they were started (a terminal or Covey): Claude Code transcripts, Codex threads and ACP session lists, so any of them can be resumed in a chat.
package agentchat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type histCache struct {
	at      time.Time
	entries []HistoryEntry
	err     string
}

// HistoryTTL is how long a provider's session list is reused.
var HistoryTTL = 45 * time.Second

// HistoryResult is the saved sessions of every installed agent, newest first.
type HistoryResult struct {
	Entries []HistoryEntry    `json:"entries"`
	Errors  map[string]string `json:"errors,omitempty"`
}

// History lists saved sessions; provider limits it to one agent.
func (m *Manager) History(provider string, refresh bool) HistoryResult {
	var wg sync.WaitGroup
	var mu sync.Mutex
	res := HistoryResult{Errors: map[string]string{}}
	for _, ps := range m.Providers() {
		if !ps.Available || (provider != "" && ps.ID != provider) {
			continue
		}
		p := ps.Provider
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.histMu.Lock()
			c, ok := m.hist[p.ID]
			m.histMu.Unlock()
			if !ok || refresh || time.Since(c.at) > HistoryTTL {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				entries, err := m.readHistory(ctx, p)
				cancel()
				c = histCache{at: time.Now(), entries: entries}
				if err != nil {
					c.err = err.Error()
				}
				m.histMu.Lock()
				m.hist[p.ID] = c
				m.histMu.Unlock()
			}
			mu.Lock()
			res.Entries = append(res.Entries, c.entries...)
			if c.err != "" {
				res.Errors[p.ID] = c.err
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	// Mark sessions open in Covey.
	open := map[string]string{}
	m.mu.Lock()
	for _, s := range m.sessions {
		if s.info.NativeID != "" {
			open[s.info.Provider+"/"+s.info.NativeID] = s.info.ID
		}
	}
	m.mu.Unlock()
	for i := range res.Entries {
		res.Entries[i].Chat = open[res.Entries[i].Provider+"/"+res.Entries[i].NativeID]
	}
	sort.Slice(res.Entries, func(i, j int) bool { return res.Entries[i].Updated > res.Entries[j].Updated })
	if len(res.Errors) == 0 {
		res.Errors = nil
	}
	return res
}

func (m *Manager) readHistory(ctx context.Context, p Provider) ([]HistoryEntry, error) {
	home := envValue(m.Launcher.environ(), "HOME")
	switch p.Protocol {
	case ProtoClaude:
		return claudeHistory(p.ID, home, 150), nil
	case ProtoCodex:
		return m.codexHistory(ctx, p, home)
	default:
		return m.acpHistory(ctx, p, home)
	}
}

// claudeHistory reads Claude Code's transcripts (~/.claude/projects/<folder>/<id>.jsonl).
func claudeHistory(provider, home string, limit int) []HistoryEntry {
	files, _ := filepath.Glob(filepath.Join(claudeConfigDir(home), "projects", "*", "*.jsonl"))
	type f struct {
		path string
		mod  time.Time
	}
	var list []f
	for _, p := range files {
		if st, err := os.Stat(p); err == nil && st.Size() > 0 {
			list = append(list, f{p, st.ModTime()})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]HistoryEntry, 0, len(list))
	for _, x := range list {
		id := strings.TrimSuffix(filepath.Base(x.path), ".jsonl")
		title, cwd := claudeTranscriptHead(x.path)
		if title == "" {
			continue // only system lines: nothing to resume
		}
		out = append(out, HistoryEntry{Provider: provider, NativeID: id, Title: title, Cwd: cwd, Updated: x.mod.UnixMilli()})
	}
	return out
}

func claudeConfigDir(home string) string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	return filepath.Join(home, ".claude")
}

// claudeTranscriptHead finds a transcript's title (its summary or first prompt) and folder.
func claudeTranscriptHead(path string) (title, cwd string) {
	fh, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer fh.Close()
	sc := bufio.NewScanner(io.LimitReader(fh, 512<<10))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	summary, filler, custom, aiTitle := "", "", "", ""
	for n := 0; sc.Scan() && n < 400; n++ {
		var l struct {
			Type    string `json:"type"`
			Summary string `json:"summary"`
			Title   string `json:"title"`
			AITitle string `json:"aiTitle"`
			Custom  string `json:"customTitle"`
			Cwd     string `json:"cwd"`
			Meta    bool   `json:"isMeta"`
			Side    bool   `json:"isSidechain"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		if l.Type == "summary" && l.Summary != "" && summary == "" {
			summary = l.Summary
		}
		// A rename (/rename) wins over Claude's own title, which wins over a summary.
		switch {
		case l.Type == "custom-title" && firstNonEmpty(l.Custom, l.Title) != "":
			custom = firstNonEmpty(l.Custom, l.Title)
		case l.Type == "ai-title" && firstNonEmpty(l.AITitle, l.Title) != "":
			aiTitle = firstNonEmpty(l.AITitle, l.Title)
		}
		summary = firstNonEmpty(custom, aiTitle, summary)
		if cwd == "" && l.Cwd != "" {
			cwd = l.Cwd
		}
		if title == "" && l.Type == "user" && !l.Meta && !l.Side {
			if t := userPromptText(l.Message.Content); t != "" {
				if fillerPrompt(t) {
					// "continue" names nothing; a later prompt says what the session is about.
					filler = firstNonEmpty(filler, titleFrom(t))
				} else {
					title = titleFrom(t)
				}
			}
		}
		if cwd != "" && summary != "" && firstNonEmpty(title, filler) != "" {
			break
		}
	}
	title = firstNonEmpty(title, filler)
	// Claude keeps appending its title as the session goes on, and a rename lands at the end:
	// the file's tail has the latest of both.
	if tc, ta := claudeTailTitles(fh); tc != "" || ta != "" {
		summary = firstNonEmpty(tc, custom, ta, summary)
	}
	if summary != "" && title != "" {
		title = summary
	}
	return title, cwd
}

// claudeTailTitles reads the last 128 KB of a transcript for its latest rename and AI title.
func claudeTailTitles(fh *os.File) (custom, ai string) {
	const tail = 128 << 10
	st, err := fh.Stat()
	if err != nil || st.Size() <= 512<<10 { // the head scan read it all
		return "", ""
	}
	if _, err := fh.Seek(st.Size()-tail, io.SeekStart); err != nil {
		return "", ""
	}
	sc := bufio.NewScanner(io.LimitReader(fh, tail))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		b := sc.Bytes()
		if !bytes.Contains(b, []byte(`-title"`)) {
			continue
		}
		var l struct {
			Type    string `json:"type"`
			AITitle string `json:"aiTitle"`
			Custom  string `json:"customTitle"`
		}
		if json.Unmarshal(b, &l) != nil {
			continue
		}
		switch {
		case l.Type == "custom-title" && l.Custom != "":
			custom = l.Custom
		case l.Type == "ai-title" && l.AITitle != "":
			ai = l.AITitle
		}
	}
	return custom, ai
}

// fillerPrompt reports a prompt that only moves a session on ("continue", "go on", "yes").
func fillerPrompt(t string) bool {
	t = strings.ToLower(strings.Trim(strings.TrimSpace(t), ".!? "))
	switch t {
	case "continue", "go on", "go ahead", "proceed", "resume", "yes", "y", "ok", "okay", "next", "keep going", "carry on", "continue please", "please continue":
		return true
	}
	return false
}

// userPromptText returns a typed prompt, skipping tool results and Claude Code's own notes.
func userPromptText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &parts) != nil {
			return ""
		}
		for _, p := range parts {
			if p.Type == "text" {
				s += p.Text
			} else if p.Type == "tool_result" {
				return ""
			}
		}
	}
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "<") || strings.HasPrefix(s, "Caveat:") {
		return "" // <command-name>, <local-command-stdout>, <system-reminder>…
	}
	return s
}

// importClaudeHistory loads a saved Claude Code transcript into a chat that resumes it.
func importClaudeHistory(s *Session, home string) {
	files, _ := filepath.Glob(filepath.Join(claudeConfigDir(home), "projects", "*", s.info.NativeID+".jsonl"))
	if len(files) == 0 {
		return
	}
	fh, err := os.Open(files[0])
	if err != nil {
		return
	}
	defer fh.Close()
	var items []Item
	tools := map[string]int{}
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 64<<10), 32<<20)
	for sc.Scan() {
		var l struct {
			Type    string `json:"type"`
			UUID    string `json:"uuid"`
			Meta    bool   `json:"isMeta"`
			Side    bool   `json:"isSidechain"`
			Time    string `json:"timestamp"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &l) != nil || l.Meta || l.Side || l.UUID == "" {
			continue
		}
		ts := int64(0)
		if t, err := time.Parse(time.RFC3339Nano, l.Time); err == nil {
			ts = t.UnixMilli()
		}
		switch l.Type {
		case "user":
			if t := userPromptText(l.Message.Content); t != "" {
				items = append(items, Item{ID: "h-" + l.UUID, Kind: KindUser, Text: t, Time: ts})
				continue
			}
			var blocks []claudeContent
			if json.Unmarshal(l.Message.Content, &blocks) != nil {
				continue
			}
			for _, b := range blocks {
				if i, ok := tools[b.ToolUseID]; ok && b.Type == "tool_result" {
					items[i].Tool.Output = clip(toolResultText(b.Content))
					items[i].Tool.Status = "done"
					if b.IsError {
						items[i].Tool.Status = "failed"
					}
				}
			}
		case "assistant":
			var blocks []claudeContent
			if json.Unmarshal(l.Message.Content, &blocks) != nil {
				continue
			}
			for k, b := range blocks {
				id := "h-" + l.UUID + "-" + string(rune('a'+k%26))
				switch b.Type {
				case "text":
					if strings.TrimSpace(b.Text) != "" {
						items = append(items, Item{ID: id, Kind: KindText, Text: b.Text, Time: ts})
					}
				case "thinking":
					if strings.TrimSpace(b.Thinking) != "" {
						items = append(items, Item{ID: id, Kind: KindThought, Text: b.Thinking, Time: ts})
					}
				case "tool_use":
					t := claudeTool(b.Name, b.Input)
					t.Status = "done"
					tools[b.ID] = len(items)
					items = append(items, Item{ID: "t-" + b.ID, Kind: KindTool, Tool: &t, Time: ts})
				}
			}
		}
	}
	if len(items) > 600 {
		items = items[len(items)-600:]
	}
	for _, it := range items {
		s.upsert(it)
	}
}

func (m *Manager) codexHistory(ctx context.Context, p Provider, dir string) ([]HistoryEntry, error) {
	cmd, stdin, conn, closed, err := startCodex(ctx, m, p, dir, io.Discard, nil, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = stdin.Close()
		_ = killGroup(cmd, true)
		<-closed
	}()
	var res struct {
		Data []struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			Preview   string `json:"preview"`
			Cwd       string `json:"cwd"`
			UpdatedAt int64  `json:"updatedAt"`
			Ephemeral bool   `json:"ephemeral"`
		} `json:"data"`
	}
	if err := conn.Call(ctx, "thread/list", map[string]any{"limit": 100}, &res); err != nil {
		return nil, err
	}
	out := make([]HistoryEntry, 0, len(res.Data))
	for _, t := range res.Data {
		if t.Ephemeral {
			continue
		}
		out = append(out, HistoryEntry{Provider: p.ID, NativeID: t.ID, Title: firstNonEmpty(t.Name, titleFrom(t.Preview)),
			Cwd: t.Cwd, Updated: t.UpdatedAt * 1000})
	}
	return out, nil
}

func (m *Manager) acpHistory(ctx context.Context, p Provider, dir string) ([]HistoryEntry, error) {
	cmd, stdin, conn, closed, err := launchRPC(m, p, dir, io.Discard, nil, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = stdin.Close()
		_ = killGroup(cmd, true)
		<-closed
	}()
	var init struct {
		Caps acpCaps `json:"agentCapabilities"`
	}
	if err := conn.Call(ctx, "initialize", acpInitParams(), &init); err != nil {
		return nil, err
	}
	if init.Caps.Session.List == nil {
		return nil, nil
	}
	var out []HistoryEntry
	cursor := ""
	for page := 0; page < 4; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var res struct {
			Sessions []struct {
				ID      string `json:"sessionId"`
				Cwd     string `json:"cwd"`
				Title   string `json:"title"`
				Updated string `json:"updatedAt"`
			} `json:"sessions"`
			Next string `json:"nextCursor"`
		}
		if err := conn.Call(ctx, "session/list", params, &res); err != nil {
			if len(out) > 0 {
				break
			}
			return nil, err
		}
		for _, s := range res.Sessions {
			ts := int64(0)
			if t, err := time.Parse(time.RFC3339Nano, s.Updated); err == nil {
				ts = t.UnixMilli()
			}
			out = append(out, HistoryEntry{Provider: p.ID, NativeID: s.ID, Title: firstNonEmpty(s.Title, "Untitled"), Cwd: s.Cwd, Updated: ts})
		}
		if res.Next == "" {
			break
		}
		cursor = res.Next
	}
	return out, nil
}
