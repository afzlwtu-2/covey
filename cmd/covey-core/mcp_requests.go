//go:build !slim || agents

// The Covey MCP's requests tool: agents record what the owner asked for in a project and keep each item's status current, which the owner follows in the chat's Requests panel (internal/agentchat/requests.go).
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"time"

	"covey/internal/agentchat"
)

func requestsTool() mcpTool {
	text := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	return mcpTool{Name: "requests", Description: "The owner's requests in this project, shown to them live in a side panel. " +
		"Add every separate thing the owner asks for as its own item (one message often holds several; also those sent while you work on something else), " +
		"with a short plain title they recognize. Set in_progress when you start an item, done only when it is finished and checked (put the result in note), " +
		"blocked when it needs the owner (Covey alerts them immediately with your question and options, and they can answer from the notification or panel; if you must pause mid-turn, use ask_user with tracked_request_id set to this item's number so the answer clears the blocker; in unattended mode Covey answers at once with the recommended (first) option and tells this chat, so go on with the work; real devices, installs, releases, deploys and pushes stay with the owner, so use Waydroid, an emulator or the web meanwhile): make note one plain question that says what you need and why, without commit IDs or jargon, and offer the likely answers in options. A panel or notification answer comes as a message about that request. Use dropped when they no longer want it. " +
		"Each answer is marked: the message says [owner, TIME, from …] or [automatic, TIME, no owner answer], and the item has answer, answered_by (owner or automatic) and answered_at. An automatic answer is not the owner's permission, and their own answer replaces it. " +
		"When they report a finished item is still wrong, set that item back to in_progress: it returns to the top of its section, marked Reopened. " +
		"A plain question of the owner is no item: save its complete answer with action=answer (question; answer in Markdown), which the panel shows in Answers under the requests, and in the chat give only the conclusion and its number (\"answer #3\"). The owner can mention it again that way. " +
		"The panel shows each item's number. The reply is the current list; owner_panel says whether the owner's panel has loaded it.",
		Schema: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{
			"action": map[string]any{"type": "string", "enum": []string{"list", "save", "answer"}, "description": "list: the open items (all=true: finished ones too) and the saved answers' questions. save: add and change items. answer: save the answer to a plain question; with only id, read a saved one in full."},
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
			"question": text("answer: the owner's question, short and in plain words. The same question again replaces its answer."),
			"answer":   text("answer: the complete answer in Markdown, for a narrow panel: the conclusion first, short paragraphs or lists, no wide tables."),
			"id":       map[string]any{"type": "integer", "description": "answer: the saved answer to change or read."},
			"all":      map[string]any{"type": "boolean", "description": "list: include done and dropped items."},
			"folder":   text("Outside a Covey chat: the project's absolute folder (default: this server's working folder)."),
		}}, run: toolRequests}
}

// requestsPath is the API path of the list this agent works with: its chat's, or its project
// folder's for an agent CLI in a terminal.
func (e *mcpEnv) requestsPath(folder string) string { return e.requestsAPI(folder, "/requests") }

func (e *mcpEnv) requestsAPI(folder, path string) string {
	if e.chat != "" {
		return agentchat.Prefix + "/sessions/" + e.chat + path
	}
	if folder == "" {
		folder, _ = os.Getwd()
	}
	root, _ := projectRoot(folder)
	return agentchat.Prefix + path + "?dir=" + url.QueryEscape(root)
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
		if r.AnsweredBy != "" {
			row["answer"], row["answered_by"] = r.Answer, r.AnsweredBy
			row["answered_at"] = utcSecond(r.AnsweredAt)
			if r.AnsweredFrom != "" {
				row["answered_from"] = r.AnsweredFrom
			}
		}
		if r.Reopened != 0 {
			row["reopened_at"] = utcSecond(r.Reopened)
		}
		if l.PanelAt != 0 && r.Updated > l.PanelAt {
			row["not_in_panel_yet"] = true
		}
		if r.ChatTitle != "" {
			row["chat"] = r.ChatTitle
		}
		rows = append(rows, row)
	}
	return rows
}

func utcSecond(ms int64) string { return time.UnixMilli(ms).UTC().Format(time.RFC3339) }

// panelState tells the agent whether the owner's panel has loaded this version of the list; that
// it loaded does not mean they read it.
func panelState(l agentchat.RequestList) string {
	if l.PanelAt == 0 {
		return "not known: the owner's panel has not reported loading this list"
	}
	at := utcSecond(l.PanelAt)
	for _, r := range l.Items {
		if r.Updated > l.PanelAt {
			return "last loaded " + at + ", before the newest changes (items marked not_in_panel_yet); it loads them when the owner opens the chat"
		}
	}
	return "loaded " + at + " with every item as listed"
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
	case "answer":
		return toolSaveAnswer(ctx, e, a)
	default:
		return nil, fmt.Errorf("unknown action %q: list, save or answer", action)
	}
	rows := requestRows(l, argBool(a, "all"))
	res := map[string]any{"items": rows, "finished": len(l.Items) - len(requestRows(l, false)), "owner_panel": panelState(l)}
	if argString(a, "action") == "list" && len(l.Answers) > 0 {
		answers := []map[string]any{}
		for _, s := range l.Answers {
			answers = append(answers, map[string]any{"id": s.ID, "question": s.Question})
		}
		res["answers"] = answers
	}
	if argString(a, "action") == "save" {
		if folder, ferr := resolveProjectFolder(ctx, e, argString(a, "folder")); ferr == nil {
			if claimed := e.ensureNewProjectLock(ctx, folder); claimed != nil {
				res["project_lock_claimed"] = claimed
			}
		}
	}
	return res, nil
}

// toolSaveAnswer saves the answer to a plain question of the owner, or reads a saved one.
func toolSaveAnswer(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	folder, id := argString(a, "folder"), argInt(a, "id", 0)
	question, answer := argString(a, "question"), argString(a, "answer")
	if answer == "" && question == "" && id > 0 {
		var saved agentchat.SavedAnswer
		if err := e.chatAPI(ctx, http.MethodGet, e.requestsAPI(folder, fmt.Sprintf("/answers/%d", id)), nil, &saved); err != nil {
			return nil, err
		}
		return map[string]any{"id": saved.ID, "question": saved.Question, "answer": saved.Answer, "saved_at": utcSecond(saved.Updated)}, nil
	}
	var res agentchat.SavedAnswerReply
	if err := e.chatAPI(ctx, http.MethodPost, e.requestsAPI(folder, "/answers"),
		map[string]any{"id": id, "question": question, "answer": answer, "agent": true}, &res); err != nil {
		return nil, err
	}
	if res.Saved == nil {
		return nil, errors.New("Covey did not save the answer")
	}
	return map[string]any{"saved": fmt.Sprintf("answer #%d", res.Saved.ID), "question": res.Saved.Question,
		"next": "In the chat give only the conclusion in a sentence or two and name this number."}, nil
}
