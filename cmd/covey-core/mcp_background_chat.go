//go:build !slim || agents || mcp

// The Covey MCP's background_chat tool: an agent starts chats with other agents from its own chat, reads their results and stops them; the owner sees them behind a button in that chat (internal/agentchat/background_chats.go).
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"covey/internal/agentchat"
)

func backgroundChatTool() mcpTool {
	text := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	return mcpTool{Name: "background_chat", Description: "Let another agent (Claude, Codex, Gemini, Qwen…) work in a background chat of this one: a second opinion, a review, a part it does better. " +
		"It knows nothing of this chat, so put everything in the message; go on working, Covey tells you when its turn ends. Its permissions are never wider than yours, and its words are an agent's, not the owner's. At most 6 at a time; delete those you no longer need.",
		Schema: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{
			"action":      map[string]any{"type": "string", "enum": []string{"options", "start", "send", "read", "list", "stop", "delete"}, "description": "options: installed agents, models, accounts. start: agent, message. send: chat, message. read: chat (last message and state). stop: ends its turn."},
			"chat":        text("The background chat's ID, from start or list."),
			"agent":       text("start: the agent's ID from options, such as claude or codex."),
			"message":     text("start, send: the message to the other agent."),
			"title":       text("start: a short title the owner recognizes."),
			"model":       text("start: a model ID from options (default: the agent's own)."),
			"effort":      text("start: the model's effort level, such as high."),
			"account":     text("start: an account from options (default: the one with the most quota left)."),
			"folder":      text("start: this chat's folder or one inside it, to work on the same files (never two agents on the same ones). Omit for a private temporary folder."),
			"files":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "start: files to copy into the temporary folder (at most 20, 50 MB)."},
			"permissions": map[string]any{"type": "string", "enum": []string{"same", "ask"}, "description": "start: same as this chat (default), or ask the owner before each change."},
			"wait":        map[string]any{"type": "integer", "description": "start, send, read: seconds to wait for the turn to end (0–55, default 0)."},
		}}, run: toolBackgroundChat}
}

func toolBackgroundChat(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	if e.chat == "" {
		return nil, errors.New("background chats belong to a Covey chat; this agent runs in a terminal")
	}
	base := agentchat.Prefix + "/sessions/" + e.chat + "/children"
	id, message := argString(a, "chat"), argString(a, "message")
	one := base + "/" + url.PathEscape(id)
	action := argString(a, "action")
	switch action {
	case "send", "read", "stop", "delete":
		if id == "" {
			return nil, fmt.Errorf("%s needs chat, the background chat's ID", action)
		}
	}
	if (action == "start" || action == "send") && message == "" {
		return nil, fmt.Errorf("%s needs message", action)
	}
	var st agentchat.ChildStatus
	// read waits for the turn when asked to; a start or send may do so in the same call.
	read := func() (any, error) {
		wait := min(max(argInt(a, "wait", 0), 0), 55)
		if action != "read" && wait == 0 {
			if st.Hint == "" {
				st.Hint = "Go on with other work: Covey sends this chat a message when it is done."
			}
			return st, nil
		}
		path := base + "/" + url.PathEscape(st.ID) + "?wait=" + strconv.Itoa(wait)
		var now agentchat.ChildStatus
		if err := e.chatAPI(ctx, http.MethodGet, path, nil, &now); err != nil {
			return nil, err
		}
		return now, nil
	}
	switch action {
	case "options":
		var agents []agentchat.ChildAgent
		if err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/child-options", nil, &agents); err != nil {
			return nil, err
		}
		rows := []map[string]any{}
		for _, p := range agents {
			models := []string{}
			for _, o := range p.Models {
				models = append(models, o.ID)
			}
			rows = append(rows, map[string]any{"agent": p.Provider, "name": p.Name, "models": models, "accounts": p.Accounts})
		}
		return map[string]any{"agents": rows}, nil
	case "list":
		var infos []agentchat.Info
		if err := e.chatAPI(ctx, http.MethodGet, base, nil, &infos); err != nil {
			return nil, err
		}
		rows := []map[string]any{}
		for _, i := range infos {
			rows = append(rows, map[string]any{"chat": i.ID, "title": i.Title, "agent": i.ProviderName, "state": agentchat.ChildState(i), "folder": i.Cwd})
		}
		return map[string]any{"chats": rows}, nil
	case "start":
		req := agentchat.ChildRequest{Provider: argString(a, "agent"), Prompt: message, Title: argString(a, "title"), Model: argString(a, "model"),
			Effort: argString(a, "effort"), Account: argString(a, "account"), Folder: argString(a, "folder"), Permissions: argString(a, "permissions"),
			Files: argStrings(a, "files")}
		if err := e.chatAPI(ctx, http.MethodPost, base, req, &st); err != nil {
			return nil, err
		}
		return read()
	case "send":
		if err := e.chatAPI(ctx, http.MethodPost, one+"/prompt", map[string]string{"text": message}, &st); err != nil {
			return nil, err
		}
		return read()
	case "read":
		st.ID = id
		return read()
	case "stop":
		if err := e.chatAPI(ctx, http.MethodPost, one+"/stop", nil, &st); err != nil {
			return nil, err
		}
		return st, nil
	case "delete":
		if err := e.chatAPI(ctx, http.MethodDelete, one, nil, nil); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": id}, nil
	}
	return nil, fmt.Errorf("unknown action %q: options, start, send, read, list, stop or delete", action)
}
