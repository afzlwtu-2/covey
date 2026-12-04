// Package agenttest is a scripted ACP agent for tests. Test binaries re-exec themselves with
// COVEY_FAKE_ACP=1 and call Main from TestMain.
package agenttest

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"time"
)

// EnvVar turns a test binary into the fake agent.
const EnvVar = "COVEY_FAKE_ACP"

// Env lists the environment a test passes to make the fake agent require sign-in.
const AuthEnvVar = "COVEY_FAKE_ACP_AUTH"

type msg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

type agent struct {
	wmu           sync.Mutex
	out           *bufio.Writer
	mu            sync.Mutex
	next          int
	waiting       map[string]chan json.RawMessage
	cancel        chan struct{}
	mode          string
	model, effort string
}

func (a *agent) send(v any) {
	b, _ := json.Marshal(v)
	a.wmu.Lock()
	defer a.wmu.Unlock()
	a.out.Write(append(b, '\n'))
	a.out.Flush()
}

func (a *agent) update(sid string, u map[string]any) {
	a.send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": u}})
}

func (a *agent) chunk(sid, kind, text string) {
	a.update(sid, map[string]any{"sessionUpdate": kind, "content": map[string]string{"type": "text", "text": text}})
}

// request sends a client request and waits for its result.
func (a *agent) request(method string, params any) json.RawMessage {
	a.mu.Lock()
	a.next++
	id := "a" + strings.Repeat("x", a.next) // string ids exercise the client's id handling
	ch := make(chan json.RawMessage, 1)
	a.waiting[`"`+id+`"`] = ch
	a.mu.Unlock()
	a.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	return <-ch
}

func (a *agent) reply(id json.RawMessage, result any) {
	a.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (a *agent) fail(id json.RawMessage, code int, message string) {
	a.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}

var modes = []map[string]string{
	{"id": "default", "name": "Always Ask"},
	{"id": "acceptEdits", "name": "Accept Edits"},
	{"id": "plan", "name": "Plan Mode"},
	{"id": "bypassPermissions", "name": "Bypass Permissions"},
}

func (a *agent) sessionResult(sid string) map[string]any {
	result := map[string]any{
		"sessionId": sid,
		"modes":     map[string]any{"currentModeId": a.mode, "availableModes": modes},
		"models": map[string]any{"currentModelId": "fake-large", "availableModels": []map[string]string{
			{"modelId": "fake-large", "name": "Fake Large"}, {"modelId": "fake-small", "name": "Fake Small"}}},
	}
	if a.model != "" {
		result["configOptions"] = a.configOptions()
	}
	return result
}

func (a *agent) configOptions() []map[string]any {
	options := []map[string]any{
		{"id": "model", "category": "model", "type": "select", "currentValue": a.model,
			"options": []map[string]string{
				{"value": "fake-large", "name": "Fake Large"},
				{"value": "fake-small", "name": "Fake Small"},
			}},
	}
	if a.model == "fake-large" {
		options = append(options, map[string]any{
			"id": "reasoning_effort", "category": "thought_level", "type": "select", "currentValue": a.effort,
			"options": []map[string]string{{"value": "low", "name": "Low"}, {"value": "high", "name": "High"}},
		})
	}
	return options
}

func Main() {
	a := &agent{out: bufio.NewWriter(os.Stdout), waiting: map[string]chan json.RawMessage{}, mode: "default"}
	if os.Getenv("COVEY_FAKE_CONFIG") == "1" {
		a.model, a.effort = "fake-large", "low"
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var m msg
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		if m.Method == "" { // a response to one of our requests
			a.mu.Lock()
			ch := a.waiting[string(m.ID)]
			delete(a.waiting, string(m.ID))
			a.mu.Unlock()
			if ch != nil {
				ch <- m.Result
			}
			continue
		}
		switch m.Method {
		case "initialize":
			a.reply(m.ID, map[string]any{"protocolVersion": 1,
				"agentCapabilities": map[string]any{"loadSession": true, "sessionCapabilities": map[string]any{"list": map[string]any{}}},
				"authMethods":       []map[string]string{{"id": "fake-login", "name": "Fake login"}}})
		case "session/new":
			if os.Getenv(AuthEnvVar) == "1" {
				a.fail(m.ID, -32000, "Authentication required")
				continue
			}
			a.reply(m.ID, a.sessionResult("acp-"+time.Now().Format("150405.000000")))
		case "session/list":
			// Sessions the agent keeps outside the client: one old, one still in use.
			a.reply(m.ID, map[string]any{"sessions": []map[string]any{
				{"sessionId": "ext-now", "cwd": os.Getenv("HOME"), "title": "Still open in a terminal", "updatedAt": time.Now().UTC().Format(time.RFC3339)},
				{"sessionId": "ext-old", "cwd": os.Getenv("HOME"), "title": "Old work", "updatedAt": "2020-01-02T03:04:05Z"},
				{"sessionId": "no-cwd", "title": "skipped"},
			}})
		case "session/load":
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(m.Params, &p)
			// History replay the client must not duplicate.
			a.chunk(p.SessionID, "user_message_chunk", "old prompt")
			a.chunk(p.SessionID, "agent_message_chunk", "old answer")
			a.reply(m.ID, a.sessionResult(p.SessionID))
		case "session/set_mode":
			var p struct {
				SessionID string `json:"sessionId"`
				ModeID    string `json:"modeId"`
			}
			_ = json.Unmarshal(m.Params, &p)
			a.mode = p.ModeID
			a.reply(m.ID, map[string]any{})
			a.update(p.SessionID, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": p.ModeID})
		case "session/set_config_option":
			var p struct {
				ConfigID string `json:"configId"`
				Value    string `json:"value"`
			}
			_ = json.Unmarshal(m.Params, &p)
			if p.ConfigID == "model" {
				a.model, a.effort = p.Value, "low"
			} else {
				a.effort = p.Value
			}
			a.reply(m.ID, map[string]any{"configOptions": a.configOptions()})
		case "session/set_model":
			a.reply(m.ID, map[string]any{})
		case "session/cancel":
			a.mu.Lock()
			if a.cancel != nil {
				close(a.cancel)
				a.cancel = nil
			}
			a.mu.Unlock()
		case "session/prompt":
			cancel := make(chan struct{})
			a.mu.Lock()
			a.cancel = cancel
			a.mu.Unlock()
			go a.prompt(m.ID, m.Params, cancel)
		default:
			if len(m.ID) > 0 {
				a.fail(m.ID, -32601, "method not found")
			}
		}
	}
}

func (a *agent) prompt(id json.RawMessage, params json.RawMessage, cancel chan struct{}) {
	var p struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Text string `json:"text"`
		} `json:"prompt"`
	}
	_ = json.Unmarshal(params, &p)
	text := ""
	if len(p.Prompt) > 0 {
		text = p.Prompt[0].Text
	}
	sid := p.SessionID
	done := func(reason string) { a.reply(id, map[string]string{"stopReason": reason}) }
	switch {
	case strings.HasPrefix(text, "hello"):
		a.chunk(sid, "agent_thought_chunk", "thinking ")
		a.chunk(sid, "agent_thought_chunk", "hard")
		a.update(sid, map[string]any{"sessionUpdate": "plan", "entries": []map[string]string{
			{"content": "Say hello", "status": "completed", "priority": "high"},
			{"content": "Wave", "status": "pending", "priority": "low"}}})
		for _, part := range []string{"Hel", "lo ", "wor", "ld"} {
			a.chunk(sid, "agent_message_chunk", part)
			time.Sleep(20 * time.Millisecond)
		}
		a.update(sid, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{}})
		a.update(sid, map[string]any{"sessionUpdate": "future_kind_nobody_knows", "x": 1})
		done("end_turn")
	case strings.HasPrefix(text, "edit"):
		a.chunk(sid, "agent_message_chunk", "I will edit.")
		old := "a\nb\nc\n"
		a.update(sid, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t1", "title": "Edit notes.txt",
			"kind": "edit", "status": "pending", "rawInput": map[string]string{"path": "notes.txt"},
			"content": []map[string]any{{"type": "diff", "path": "/w/notes.txt", "oldText": old, "newText": "a\nB\nc\n"}}})
		res := a.request("session/request_permission", map[string]any{"sessionId": sid,
			"toolCall": map[string]any{"toolCallId": "t1", "title": "Edit notes.txt"},
			"options": []map[string]string{
				{"optionId": "allow", "name": "Allow once", "kind": "allow_once"},
				{"optionId": "reject", "name": "Reject", "kind": "reject_once"}}})
		var out struct {
			Outcome struct {
				Outcome  string `json:"outcome"`
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		}
		_ = json.Unmarshal(res, &out)
		switch {
		case out.Outcome.Outcome == "cancelled":
			a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "failed"})
			done("cancelled")
			return
		case out.Outcome.OptionID == "allow":
			a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "completed",
				"content": []map[string]any{
					{"type": "diff", "path": "/w/notes.txt", "oldText": old, "newText": "a\nB\nc\n"},
					{"type": "content", "content": map[string]string{"type": "text", "text": "wrote 1 file"}}}})
			a.chunk(sid, "agent_message_chunk", "Done.")
		default:
			a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "failed"})
			a.chunk(sid, "agent_message_chunk", "Skipped.")
		}
		done("end_turn")
	case strings.HasPrefix(text, "shell"):
		a.update(sid, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t2", "title": "Run ls",
			"kind": "execute", "status": "in_progress", "rawInput": map[string]string{"command": "ls -la"}})
		a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t2", "status": "completed",
			"rawOutput": map[string]string{"output": "file1\nfile2"}})
		done("end_turn")
	case strings.HasPrefix(text, "slow"):
		for i := 0; ; i++ {
			select {
			case <-cancel:
				done("cancelled")
				return
			case <-time.After(30 * time.Millisecond):
				a.chunk(sid, "agent_message_chunk", ".")
			}
			if i > 2000 {
				done("end_turn")
				return
			}
		}
	case strings.HasPrefix(text, "fail"):
		a.fail(id, -32603, "model backend unavailable")
	case strings.HasPrefix(text, "crash"):
		os.Stderr.WriteString("fatal: fake crash\n")
		os.Exit(3)
	default:
		a.chunk(sid, "agent_message_chunk", "ok")
		done("end_turn")
	}
}
