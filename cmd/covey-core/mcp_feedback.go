//go:build !slim || agents || mcp

// The Covey MCP's device-wide developer feedback inbox for agents working in any project.
package main

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"

	"covey/internal/agentchat"
)

const feedbackHint = "Use covey_feedback to report Covey bugs, workflow hurdles, and concrete improvements you encounter in any project, or mark fixed items done. Include what happened and how to reproduce it. Leave out credentials and private project data."

func feedbackTool() mcpTool {
	return mcpTool{
		Name:        "covey_feedback",
		Description: "List this device's Covey feedback, report an issue when Covey Developer Mode is on, mark a fixed item done/reopened, or delete an item. " + feedbackHint,
		Schema: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{
			"action":     map[string]any{"type": "string", "enum": []string{"list", "report", "done", "reopen", "delete"}},
			"id":         map[string]any{"type": "integer", "description": "done/reopen/delete: the feedback item's number"},
			"kind":       map[string]any{"type": "string", "enum": []string{"bug", "workflow", "improvement"}},
			"title":      map[string]any{"type": "string", "description": "report: short description of the Covey issue or suggestion"},
			"detail":     map[string]any{"type": "string", "description": "report: what happened, with steps to reproduce or a proposed improvement"},
			"resolution": map[string]any{"type": "string", "description": "done: short note of how the bug or request was fixed"},
		}},
		run: toolFeedback,
	}
}

func toolFeedback(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	const path = agentchat.Prefix + "/feedback"
	var list agentchat.FeedbackList
	switch argString(a, "action") {
	case "list":
		err := e.chatAPI(ctx, http.MethodGet, path, nil, &list)
		return list, err
	case "report":
		report := agentchat.FeedbackReport{Kind: argString(a, "kind"), Title: argString(a, "title"), Detail: argString(a, "detail")}
		if folder, err := resolveProjectFolder(ctx, e, ""); err == nil {
			if root, ok := projectRoot(folder); ok {
				report.Project = filepath.Base(root)
			}
		}
		var result map[string]any
		err := e.chatAPI(ctx, http.MethodPost, path, report, &result)
		return result, err
	case "done", "reopen":
		id := argInt(a, "id", 0)
		if id <= 0 {
			return nil, fmt.Errorf("id is required")
		}
		done := argString(a, "action") == "done"
		upd := agentchat.FeedbackUpdate{Done: &done}
		if res := argString(a, "resolution"); res != "" {
			upd.Resolution = &res
		}
		err := e.chatAPI(ctx, http.MethodPost, path+"/"+strconv.Itoa(id), upd, &list)
		return list, err
	case "delete":
		id := argInt(a, "id", 0)
		if id <= 0 {
			return nil, fmt.Errorf("id is required")
		}
		err := e.chatAPI(ctx, http.MethodDelete, path+"/"+strconv.Itoa(id), nil, &list)
		return list, err
	default:
		return nil, fmt.Errorf("action must be list, report, done, reopen or delete")
	}
}
