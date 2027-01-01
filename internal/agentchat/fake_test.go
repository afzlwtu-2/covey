// Fake agents for the tests: the test binary re-runs itself as an ACP agent, a Codex app-server or Claude Code's stream-json mode.
package agentchat

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	switch os.Getenv("AGENTCHAT_FAKE") {
	case "acp":
		fakeACP()
		os.Exit(0)
	case "codex":
		fakeCodex()
		os.Exit(0)
	case "claude":
		fakeClaude()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type fakeIO struct {
	mu  sync.Mutex
	out *bufio.Writer
	in  *bufio.Scanner
}

func newFakeIO() *fakeIO {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	return &fakeIO{out: bufio.NewWriter(os.Stdout), in: sc}
}

func (f *fakeIO) send(v any) {
	b, _ := json.Marshal(v)
	f.mu.Lock()
	f.out.Write(append(b, '\n'))
	f.out.Flush()
	f.mu.Unlock()
}

type rpcIn struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
}

// next reads the next message; responses to our own requests go to replies.
func (f *fakeIO) next() (rpcIn, bool) {
	if !f.in.Scan() {
		return rpcIn{}, false
	}
	var m rpcIn
	_ = json.Unmarshal(f.in.Bytes(), &m)
	return m, true
}

func fakeACP() {
	f := newFakeIO()
	sid := "acp-session-1"
	update := func(u map[string]any) {
		f.send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": u}})
	}
	config := func(mode string) []map[string]any {
		return []map[string]any{
			{"id": "mode", "name": "Mode", "category": "mode", "type": "select", "currentValue": mode,
				"options": []map[string]string{{"value": "default", "name": "Default"}, {"value": "auto", "name": "Auto"}}},
			{"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": "m1",
				"options": []map[string]string{{"value": "m1", "name": "Model One"}, {"value": "m2", "name": "Model Two"}}},
		}
	}
	mode := "default"
	waiting := map[string]json.RawMessage{} // our permission request ID → prompt request ID
	for {
		m, ok := f.next()
		if !ok {
			return
		}
		reply := func(result any) {
			f.send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result})
		}
		switch {
		case m.Method == "initialize":
			reply(map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true,
				"sessionCapabilities": map[string]any{"list": map[string]any{}}}})
		case m.Method == "session/new":
			reply(map[string]any{"sessionId": sid, "configOptions": config(mode)})
		case m.Method == "session/load":
			if strings.Contains(string(m.Params), "cannot-reopen") {
				f.send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32603, "message": "session not found in this folder"}})
				continue
			}
			update(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]string{"type": "text", "text": "old question"}})
			update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "old answer"}})
			reply(map[string]any{"configOptions": config(mode)})
		case m.Method == "session/list":
			reply(map[string]any{"sessions": []map[string]string{{"sessionId": "acp-old", "cwd": "/tmp", "title": "Old chat", "updatedAt": "2026-12-01T10:00:00Z"}}})
		case m.Method == "session/set_config_option":
			var p struct{ ConfigID, Value string }
			_ = json.Unmarshal(m.Params, &p)
			if p.ConfigID == "mode" {
				mode = p.Value
			}
			reply(map[string]any{"configOptions": config(mode)})
		case m.Method == "session/prompt":
			var p struct {
				Prompt []struct{ Text string } `json:"prompt"`
			}
			_ = json.Unmarshal(m.Params, &p)
			text := p.Prompt[0].Text
			if strings.Contains(text, "limit") {
				f.send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32000, "message": "You've hit your usage limit. Resets at 5pm."}})
				continue
			}
			if os.Getenv("AGENTCHAT_FAKE_OUT") != "" {
				f.send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32000, "message": "Quota exhausted: your 1-month quota has been exhausted (429)."}})
				continue
			}
			if _, word, ok := strings.Cut(text, "Reply with exactly: "); ok {
				update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": strings.TrimSpace(word)}})
				reply(map[string]string{"stopReason": "end_turn"})
				continue
			}
			if strings.Contains(text, "unverified") {
				// Antigravity's answer for an account it cannot run.
				update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "\n⚠ Verification Required\n"}})
				reply(map[string]string{"stopReason": "end_turn"})
				continue
			}
			if _, note, ok := strings.Cut(text, "(Covey: the owner is operating this chat from "); ok {
				// Operator tests: say which device the note named.
				where, _, _ := strings.Cut(note, ".")
				update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "OPERATOR " + where}})
				reply(map[string]string{"stopReason": "end_turn"})
				continue
			}
			if strings.Contains(text, "where are we") {
				// Folder move tests: what the agent was told.
				update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "TOLD " + text}})
				reply(map[string]string{"stopReason": "end_turn"})
				continue
			}
			if strings.Contains(text, "overload") {
				f.send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32603, "message": "API Error: Repeated 529 Overloaded errors. The API is at capacity — this is usually temporary. Try again in a moment."}})
				continue
			}
			if strings.Contains(text, "wrap up") {
				update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "Did the last step.\n\n**LOOP-DONE:** the release is out"}})
				reply(map[string]string{"stopReason": "end_turn"})
				continue
			}
			if strings.Contains(text, "finish") {
				update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "All tasks are complete. Nothing left to do."}})
				reply(map[string]string{"stopReason": "end_turn"})
				continue
			}
			update(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]string{"type": "text", "text": "pondering"}})
			update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "Hello "}})
			update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "world"}})
			if strings.Contains(text, "edit") {
				update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc1", "title": "Edit a.txt", "kind": "edit", "status": "pending",
					"content": []map[string]any{{"type": "diff", "path": "/tmp/a.txt", "oldText": "a\n", "newText": "b\n"}}})
				f.send(map[string]any{"jsonrpc": "2.0", "id": 900, "method": "session/request_permission", "params": map[string]any{
					"sessionId": sid, "toolCall": map[string]any{"toolCallId": "tc1"},
					"options": []map[string]string{{"optionId": "yes", "name": "Allow", "kind": "allow_once"}, {"optionId": "no", "name": "Reject", "kind": "reject_once"}}}})
				waiting["900"] = m.ID
				continue
			}
			reply(map[string]string{"stopReason": "end_turn"})
		case m.Method == "" && string(m.ID) == "900":
			var r struct {
				Outcome struct{ Outcome, OptionID string } `json:"outcome"`
			}
			_ = json.Unmarshal(m.Result, &r)
			status := "failed"
			if r.Outcome.OptionID == "yes" {
				status = "completed"
			}
			update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tc1", "status": status,
				"content": []map[string]any{{"type": "content", "content": map[string]string{"type": "text", "text": "edited"}}}})
			f.send(map[string]any{"jsonrpc": "2.0", "id": waiting["900"], "result": map[string]string{"stopReason": "end_turn"}})
		case m.Method == "session/cancel":
		default:
			if len(m.ID) > 0 && m.Method != "" {
				f.send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "nope"}})
			}
		}
	}
}

func fakeCodex() {
	f := newFakeIO()
	note := func(method string, params any) { f.send(map[string]any{"method": method, "params": params}) }
	var turnReq json.RawMessage
	for {
		m, ok := f.next()
		if !ok {
			return
		}
		reply := func(result any) { f.send(map[string]any{"id": m.ID, "result": result}) }
		switch m.Method {
		case "initialize":
			reply(map[string]any{"userAgent": "fake"})
		case "initialized":
		case "model/list":
			if log := os.Getenv("FAKE_MODELS_LOG"); log != "" {
				lf, _ := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
				_, _ = lf.WriteString("asked\n")
				_ = lf.Close()
				time.Sleep(200 * time.Millisecond)
				if _, err := os.Stat(log + ".broken"); err == nil {
					return
				}
				reply(map[string]any{"data": []map[string]any{{"id": "gpt-plus", "displayName": "GPT Plus", "isDefault": true, "defaultReasoningEffort": "high",
					"supportedReasoningEfforts": []map[string]string{{"reasoningEffort": "high"}}}, {"id": "gpt-x", "displayName": "GPT X"}, {"id": "secret", "hidden": true}}})
				continue
			}
			reply(map[string]any{"data": []map[string]any{{"id": "gpt-x", "displayName": "GPT X", "isDefault": true, "defaultReasoningEffort": "medium",
				"supportedReasoningEfforts": []map[string]string{{"reasoningEffort": "low"}, {"reasoningEffort": "medium"}}}}})
		case "thread/start", "thread/resume":
			model := "gpt-x"
			if strings.Contains(string(m.Params), "unoffered") {
				model = "gpt-not-for-this-plan" // a login whose config.toml names a model its plan lacks
			}
			reply(map[string]any{"model": model, "reasoningEffort": "medium", "thread": map[string]any{"id": "thread-1",
				"turns": []map[string]any{{"items": []map[string]any{{"type": "userMessage", "id": "u0", "content": []map[string]string{{"type": "text", "text": "earlier"}}}}}}}})
		case "account/rateLimits/read":
			reply(map[string]any{"rateLimits": map[string]any{"planType": "plus",
				"primary":   map[string]any{"usedPercent": 40, "windowDurationMins": 300, "resetsAt": 1800000000},
				"secondary": map[string]any{"usedPercent": 12, "windowDurationMins": 10080, "resetsAt": 1800500000}}})
		case "thread/list":
			reply(map[string]any{"data": []map[string]any{{"id": "thread-old", "preview": "fix the bug", "cwd": "/tmp", "updatedAt": 1796000000}}})
		case "turn/interrupt":
			reply(map[string]any{})
			note("turn/completed", map[string]any{"turn": map[string]any{"id": "turn-1", "status": "interrupted"}})
		case "turn/start":
			if strings.Contains(string(m.Params), "Check Flutter DTD") {
				reply(map[string]any{"turn": map[string]any{"id": "turn-dtd", "status": "inProgress"}})
				note("turn/started", map[string]any{"turn": map[string]any{"id": "turn-dtd"}})
				f.send(map[string]any{"id": 78, "method": "mcpServer/elicitation/request", "params": map[string]any{
					"serverName": "flutter", "threadId": "thread-1", "mode": "form", "message": "List Dart Tooling Daemon sessions?",
					"requestedSchema": map[string]any{"type": "object", "required": []string{"confirm"},
						"properties": map[string]any{"confirm": map[string]string{"type": "boolean"}}},
				}})
				continue
			}
			if strings.Contains(string(m.Params), `"dangerFullAccess"`) {
				// A turn without the sandbox just answers.
				reply(map[string]any{"turn": map[string]any{"id": "turn-2", "status": "inProgress"}})
				note("turn/started", map[string]any{"turn": map[string]any{"id": "turn-2"}})
				note("item/completed", map[string]any{"item": map[string]any{"type": "agentMessage", "id": "m2", "text": "full access now"}})
				note("turn/completed", map[string]any{"turn": map[string]any{"id": "turn-2", "status": "completed"}})
				continue
			}
			reply(map[string]any{"turn": map[string]any{"id": "turn-1", "status": "inProgress"}})
			note("turn/started", map[string]any{"turn": map[string]any{"id": "turn-1"}})
			note("item/started", map[string]any{"item": map[string]any{"type": "agentMessage", "id": "m1", "text": ""}})
			note("item/agentMessage/delta", map[string]any{"itemId": "m1", "delta": "Sure, "})
			note("item/agentMessage/delta", map[string]any{"itemId": "m1", "delta": "running it."})
			note("item/completed", map[string]any{"item": map[string]any{"type": "agentMessage", "id": "m1", "text": "Sure, running it."}})
			note("item/started", map[string]any{"item": map[string]any{"type": "commandExecution", "id": "c1", "command": "ls", "status": "inProgress"}})
			f.send(map[string]any{"id": 77, "method": "item/commandExecution/requestApproval", "params": map[string]any{"itemId": "c1", "command": "ls", "threadId": "thread-1", "turnId": "turn-1"}})
			turnReq = m.ID
		case "":
			if string(m.ID) == "78" {
				var response struct {
					Action  string          `json:"action"`
					Content map[string]bool `json:"content"`
				}
				_ = json.Unmarshal(m.Result, &response)
				text := "DTD declined"
				if response.Action == "accept" && response.Content["confirm"] {
					text = "DTD confirmed"
				}
				note("item/completed", map[string]any{"item": map[string]any{"type": "agentMessage", "id": "m-dtd", "text": text}})
				note("turn/completed", map[string]any{"turn": map[string]any{"id": "turn-dtd", "status": "completed"}})
				continue
			}
			if string(m.ID) == "77" {
				var r struct{ Decision string }
				_ = json.Unmarshal(m.Result, &r)
				status := "declined"
				if r.Decision == "accept" {
					status = "completed"
				}
				note("item/commandExecution/outputDelta", map[string]any{"itemId": "c1", "delta": "file.txt\n"})
				note("item/completed", map[string]any{"item": map[string]any{"type": "commandExecution", "id": "c1", "command": "ls", "status": status, "aggregatedOutput": "file.txt\n", "exitCode": 0}})
				note("account/rateLimits/updated", map[string]any{"rateLimits": map[string]any{"primary": map[string]any{"usedPercent": 41, "windowDurationMins": 300, "resetsAt": 1800000000}}})
				note("turn/completed", map[string]any{"turn": map[string]any{"id": "turn-1", "status": "completed"}})
				_ = turnReq
			}
		default:
			if len(m.ID) > 0 {
				f.send(map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "nope"}})
			}
		}
	}
}

func fakeClaude() {
	f := newFakeIO()
	hasResume := false
	for _, a := range os.Args {
		if a == "--resume" {
			hasResume = true
		}
	}
	_ = hasResume
	pending := ""
	tool := ""
	for f.in.Scan() {
		var l struct {
			Type      string          `json:"type"`
			RequestID string          `json:"request_id"`
			Request   json.RawMessage `json:"request"`
			Response  json.RawMessage `json:"response"`
			Message   struct {
				Content []struct{ Text string } `json:"content"`
			} `json:"message"`
		}
		_ = json.Unmarshal(f.in.Bytes(), &l)
		switch l.Type {
		case "control_request":
			var r struct{ Subtype string }
			_ = json.Unmarshal(l.Request, &r)
			var body any = map[string]any{}
			switch r.Subtype {
			case "initialize":
				body = map[string]any{"current_permission_mode": "default", "models": []map[string]any{
					{"value": "sonnet", "displayName": "Sonnet", "supportedEffortLevels": []string{"low", "high"}}}}
			case "mcp_status":
				body = map[string]any{"mcpServers": []map[string]any{
					{"name": "docs", "status": "connected", "scope": "user", "config": map[string]any{"type": "http", "url": "https://x", "headers": map[string]string{"Authorization": "secret"}},
						"tools": []map[string]string{{"name": "search"}}},
					{"name": "off", "status": "disabled", "scope": "project", "config": map[string]any{"type": "stdio", "command": "x"}}}}
			case "mcp_toggle":
				body = map[string]any{}
			case "get_context_usage":
				body = map[string]any{"totalTokens": 14392, "maxTokens": 1000000, "autoWindowAhead": 400000,
					"autoCompactThreshold": 967000, "isAutoCompactEnabled": true}
			case "get_usage":
				body = map[string]any{"subscription_type": "max", "rate_limits_available": true, "rate_limits": map[string]any{
					"five_hour": map[string]any{"utilization": 23.0, "resets_at": "2026-12-10T20:00:00Z"},
					"seven_day": map[string]any{"utilization": 51.5, "resets_at": 1797000000}}}
			}
			f.send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": l.RequestID, "response": body}})
		case "user":
			text := l.Message.Content[0].Text
			f.send(map[string]any{"type": "system", "subtype": "init", "session_id": "claude-sess-1", "model": "claude-sonnet", "permissionMode": fakeArg("--permission-mode", "default")})
			f.send(map[string]any{"type": "stream_event", "parent_tool_use_id": nil, "event": map[string]any{"type": "message_start", "message": map[string]string{"id": "msg1"}}})
			f.send(map[string]any{"type": "stream_event", "parent_tool_use_id": nil, "event": map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]string{"type": "text"}}})
			f.send(map[string]any{"type": "stream_event", "parent_tool_use_id": nil, "event": map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]string{"type": "text_delta", "text": "On it"}}})
			f.send(map[string]any{"type": "stream_event", "parent_tool_use_id": nil, "event": map[string]any{"type": "content_block_stop", "index": 0}})
			f.send(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "msg1", "model": "claude-sonnet",
				"usage":   map[string]int{"input_tokens": 3, "cache_read_input_tokens": 12000, "cache_creation_input_tokens": 400, "output_tokens": 2},
				"content": []map[string]any{{"type": "text", "text": "On it"}}}})
			f.send(map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{"status": "allowed", "rateLimitType": "five_hour", "utilization": 0.3, "resetsAt": 1797000000}})
			if strings.HasPrefix(text, "[Covey: your previous process ended") {
				f.send(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "msg9", "content": []map[string]any{{"type": "text", "text": "Resuming lost work"}}}})
				f.send(map[string]any{"type": "result", "subtype": "success", "result": "Resuming lost work", "usage": map[string]int{}})
				continue
			}
			if strings.Contains(text, "bghang") {
				// A background shell that never ends; the turn ends.
				f.send(map[string]any{"type": "system", "subtype": "task_started", "task_id": "bg2", "tool_use_id": "tu8", "description": "sound agent", "is_backgrounded": true, "task_type": "local_agent"})
				f.send(map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []map[string]string{{"task_id": "bg2"}}})
				f.send(map[string]any{"type": "system", "subtype": "api_retry", "attempt": 2, "max_retries": 6, "retry_delay_ms": 10, "error_status": 424})
				f.send(map[string]any{"type": "result", "subtype": "success", "result": "waiting", "usage": map[string]int{}})
				continue
			}
			if strings.Contains(text, "bg") {
				// A background subagent: the turn ends, the task finishes later and Claude
				// starts a turn by itself.
				f.send(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "msg2", "content": []map[string]any{{"type": "tool_use", "id": "tu9", "name": "Task",
					"input": map[string]any{"description": "dig", "prompt": "dig deep", "subagent_type": "Explore", "run_in_background": true}}}}})
				f.send(map[string]any{"type": "system", "subtype": "task_started", "task_id": "bg1", "tool_use_id": "tu9", "description": "dig", "subagent_type": "Explore", "is_backgrounded": true, "task_type": "local_agent"})
				f.send(map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []map[string]string{{"task_id": "bg1"}}})
				f.send(map[string]any{"type": "assistant", "parent_tool_use_id": "tu9", "message": map[string]any{"id": "s1", "content": []map[string]any{{"type": "text", "text": "sub says hi"}}}})
				f.send(map[string]any{"type": "user", "parent_tool_use_id": nil, "message": map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": "tu9", "content": "started in background"}}}})
				f.send(map[string]any{"type": "result", "subtype": "success", "result": "waiting", "usage": map[string]int{}})
				go func() {
					time.Sleep(400 * time.Millisecond)
					f.send(map[string]any{"type": "system", "subtype": "task_notification", "task_id": "bg1", "tool_use_id": "tu9", "status": "completed", "summary": "found it"})
					f.send(map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []map[string]string{}})
					f.send(map[string]any{"type": "system", "subtype": "init", "session_id": "claude-sess-1", "model": "claude-sonnet", "permissionMode": fakeArg("--permission-mode", "default")})
					f.send(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "msg8", "content": []map[string]any{{"type": "text", "text": "Background done"}}}})
					f.send(map[string]any{"type": "result", "subtype": "success", "result": "Background done", "usage": map[string]int{}})
				}()
				continue
			}
			if strings.Contains(text, "ask") {
				tool = "AskUserQuestion"
				f.send(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "msg2", "content": []map[string]any{{"type": "tool_use", "id": "tu1", "name": "AskUserQuestion", "input": map[string]any{}}}}})
				pending = "q1"
				f.send(map[string]any{"type": "control_request", "request_id": "q1", "request": map[string]any{"subtype": "can_use_tool", "tool_name": "AskUserQuestion", "tool_use_id": "tu1",
					"input": map[string]any{"questions": []map[string]any{{"question": "Which color?", "header": "Color", "multiSelect": false,
						"options": []map[string]string{{"label": "Red"}, {"label": "Blue"}}}}}}})
			} else {
				tool = "Bash"
				f.send(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "msg2", "content": []map[string]any{{"type": "tool_use", "id": "tu1", "name": "Bash", "input": map[string]string{"command": "ls", "description": "List files"}}}}})
				pending = "p1"
				f.send(map[string]any{"type": "control_request", "request_id": "p1", "request": map[string]any{"subtype": "can_use_tool", "tool_name": "Bash", "tool_use_id": "tu1",
					"input": map[string]string{"command": "ls", "description": "List files"}}})
			}
		case "control_response":
			var r struct {
				RequestID string `json:"request_id"`
				Response  struct {
					Behavior     string          `json:"behavior"`
					UpdatedInput json.RawMessage `json:"updatedInput"`
				} `json:"response"`
			}
			_ = json.Unmarshal(l.Response, &r)
			if r.RequestID != pending {
				continue
			}
			result := "denied"
			if r.Response.Behavior == "allow" {
				result = "ok " + string(r.Response.UpdatedInput)
			}
			f.send(map[string]any{"type": "user", "parent_tool_use_id": nil, "message": map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": "tu1", "content": result}}}})
			f.send(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "msg3", "content": []map[string]any{{"type": "text", "text": "Done with " + tool}}}})
			f.send(map[string]any{"type": "result", "subtype": "success", "result": "Done", "total_cost_usd": 0.01, "usage": map[string]int{"input_tokens": 10, "output_tokens": 5}})
		}
	}
	fmt.Fprint(os.Stderr, "bye")
}

// fakeArg is a flag's value from the fake agent's command line.
func fakeArg(name, def string) string {
	for i, a := range os.Args {
		if a == name && i+1 < len(os.Args) {
			return os.Args[i+1]
		}
	}
	return def
}
