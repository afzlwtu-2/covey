// The Covey MCP's requests tool: agents record what the owner asked for in a project and keep each item's status current, which the owner follows in the chat's Requests panel (internal/agentchat/requests.go).
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"

	"covey/internal/agentchat"
)

func requestsTool() mcpTool {
	text := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	return mcpTool{Name: "requests", Description: "The owner's requests in this project, shown to them live in a side panel. " +
		"Add every separate thing the owner asks for as its own item (one message often holds several; also those sent while you work on something else), " +
		"with a short plain title they recognize. Set in_progress when you start an item, done only when it is finished and checked (put the result in note), " +
		"blocked when it needs the owner (Covey alerts them immediately with your question and options, and they can answer from the notification or panel; if you must pause mid-turn, use ask_user with tracked_request_id set to this item's number so the answer clears the blocker; in unattended mode Covey answers at once with the recommended (first) option and tells this chat, so go on with the work; real devices, installs, releases, deploys and pushes stay with the owner, so use Waydroid, an emulator or the web meanwhile): make note one plain question that says what you need and why, without commit IDs or jargon, and offer the likely answers in options. A panel or notification answer comes as a message about that request. Use dropped when they no longer want it. " +
		"When they report a finished item is still wrong, set that item back to in_progress. The reply is the current list.",
		Schema: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{
			"action": map[string]any{"type": "string", "enum": []string{"list", "save"}, "description": "list: the open items (all=true: finished ones too). save: add and change items."},
			"items": map[string]any{"type": "array", "description": "save: items with an id are changed (only the fields given), items without one are added.",
				"items": map[string]any{"type": "object", "properties": map[string]any{
					"id":     map[string]any{"type": "integer", "description": "The item's number. Omit to add one."},
					"title":  text("What is wanted, in at most about 10 plain words."),
					"detail": text("What else matters to do it right: the owner's own words, limits, examples."),
					"status": map[string]any{"type": "string", "enum": []string{"pending", "in_progress", "blocked", "done", "dropped"}},
					"note":   text("The result, or for blocked the question to the owner, in one sentence."),
					"options": map[string]any{"type": "array", "maxItems": 4, "items": map[string]any{"type": "string"},
						"description": "blocked: 2 to 4 short answers the owner can tap, recommended first, such as \"Yes, push it\" and \"Not now\". They can always type their own."},
				}}},
			"all":    map[string]any{"type": "boolean", "description": "list: include done and dropped items."},
			"folder": text("Outside a Covey chat: the project's absolute folder (default: this server's working folder)."),
		}}, run: toolRequests}
}

// requestsPath is the API path of the list this agent works with: its chat's, or its project
// folder's for an agent CLI in a terminal.
func (e *mcpEnv) requestsPath(folder string) string {
	if e.chat != "" {
		return agentchat.Prefix + "/sessions/" + e.chat + "/requests"
	}
	if folder == "" {
		folder, _ = os.Getwd()
	}
	root, _ := projectRoot(folder)
	return agentchat.Prefix + "/requests?dir=" + url.QueryEscape(root)
}

func requestRows(l agentchat.RequestList, all bool) []map[string]any {
	rows := []map[string]any{}
	for _, r := range l.Items {
		closed := r.Status == agentchat.TrackDone || r.Status == agentchat.TrackDropped
		if closed && !all {
			continue
		}
		row := map[string]any{"id": r.ID, "title": r.Title, "status": r.Status}
		if r.Detail != "" {
			row["detail"] = r.Detail
		}
		if r.Note != "" {
			row["note"] = r.Note
		}
		if len(r.Options) > 0 {
			row["options"] = r.Options
		}
		if r.ChatTitle != "" {
			row["chat"] = r.ChatTitle
		}
		rows = append(rows, row)
	}
	return rows
}

// openRequests is session_start's list (empty when there is none or no agent answers).
func (e *mcpEnv) openRequests(ctx context.Context, folder string) []map[string]any {
	var l agentchat.RequestList
	if e.chatAPI(ctx, http.MethodGet, e.requestsPath(folder), nil, &l) != nil {
		return nil
	}
	return requestRows(l, false)
}

func toolRequests(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	path := e.requestsPath(argString(a, "folder"))
	var l agentchat.RequestList
	switch action := argString(a, "action"); action {
	case "list":
		if err := e.chatAPI(ctx, http.MethodGet, path, nil, &l); err != nil {
			return nil, err
		}
	case "save":
		items, _ := a["items"].([]any)
		if len(items) == 0 {
			return nil, errors.New("save needs items")
		}
		changes := make([]agentchat.RequestChange, 0, len(items))
		for _, raw := range items {
			it, ok := raw.(map[string]any)
			if !ok {
				return nil, errors.New("each item is an object with title, or id and what changes")
			}
			c := agentchat.RequestChange{ID: argInt(it, "id", 0)}
			for key, dst := range map[string]**string{"title": &c.Title, "detail": &c.Detail, "status": &c.Status, "note": &c.Note} {
				if v, ok := it[key].(string); ok {
					*dst = &v
				}
			}
			if list, ok := it["options"].([]any); ok {
				options := []string{}
				for _, o := range list {
					if v, ok := o.(string); ok {
						options = append(options, v)
					}
				}
				c.Options = &options
			}
			changes = append(changes, c)
		}
		if err := e.chatAPI(ctx, http.MethodPost, path, map[string]any{"items": changes, "agent": true}, &l); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unknown action %q: list or save", action)
	}
	rows := requestRows(l, argBool(a, "all"))
	res := map[string]any{"items": rows, "finished": len(l.Items) - len(requestRows(l, false))}
	if argString(a, "action") == "save" {
		if folder, ferr := resolveProjectFolder(ctx, e, argString(a, "folder")); ferr == nil {
			if claimed := e.ensureNewProjectLock(ctx, folder); claimed != nil {
				res["project_lock_claimed"] = claimed
			}
		}
	}
	return res, nil
}
