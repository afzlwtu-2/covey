//go:build !slim || agents || mcp

// MCP tools for borrowing: list the projects under ~/@Projects on any device, borrow one here and return its changes, and borrow or return agent sign-ins between paired devices.
package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"covey/internal/agentchat"
)

func projectTools() []mcpTool {
	dev := "Device name or ID; empty: this device."
	return append([]mcpTool{
		{Name: "projects_list", Description: "Projects under ~/@Projects (and its subfolders) on this device or a paired device: their path relative to ~/@Projects. On this device it also lists projects borrowed here (with id and status) for project_return.",
			Schema: schema(map[string]string{"device": "string: " + dev}), run: toolProjectsList},
		{Name: "project_borrow", Description: "Copy a project from a paired device's ~/@Projects to this device to work on it here (no .git, dependencies or build output; .env files kept), optionally with named Agent Hub credentials from the lending device. Returns where it landed and its id. Return it with project_return when done.",
			Schema: schema(map[string]string{"device": "string: The lending device (name or ID).", "path": "string: Path relative to ~/@Projects there (from projects_list).", "credentials": "array: Agent Hub credential names to bring along (optional)."}, "device", "path"), run: toolProjectBorrow},
		{Name: "project_return", Description: "Send a borrowed project's changes back to the device it came from (only what changed; conflicts are refused) and remove the copy here.",
			Schema: schema(map[string]string{"id": "string: The borrowed project's id (projects_list)."}, "id"), run: toolProjectReturn},
		{Name: "signins_list", Description: "Agent sign-ins (Claude Code, Codex, Qwen Code, Antigravity) on this device or a paired device: which can be lent, which are lent or borrowed, and their limits.",
			Schema: schema(map[string]string{"device": "string: " + dev}), run: toolSigninsList},
		{Name: "signin_borrow", Description: "Borrow an agent sign-in from a paired device so agents run with it here; the owner there cannot use it until it is returned (signin_return).",
			Schema: schema(map[string]string{"device": "string: The lending device (name or ID).", "provider": "string: claude, codex, qwen or agy.", "name": "string: The sign-in's name there (signins_list)."}, "device", "provider", "name"), run: toolSigninBorrow},
		{Name: "signin_return", Description: "Return a borrowed sign-in (with its refreshed token) to the device it came from.",
			Schema: schema(map[string]string{"provider": "string: claude, codex, qwen or agy.", "name": "string: The borrowed sign-in's name here."}, "provider", "name"), run: toolSigninReturn},
	}, projectSessionTools()...)
}

// chatPath is a chat API path on this device ("") or a paired one.
func chatPath(peer, path string) string {
	if peer == "" {
		return agentchat.Prefix + path
	}
	return "/peer/" + url.PathEscape(peer) + agentchat.Prefix + path
}

func (e *mcpEnv) namedDevice(ctx context.Context, a map[string]any) (string, error) {
	arg := argString(a, "device")
	if strings.TrimSpace(arg) == "" {
		return "", nil
	}
	return e.device(ctx, arg)
}

func toolProjectsList(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	peer, err := e.namedDevice(ctx, a)
	if err != nil {
		return nil, err
	}
	var out struct {
		Projects []map[string]any `json:"projects"`
	}
	if err := e.chatAPI(ctx, http.MethodGet, chatPath(peer, "/projects"), nil, &out); err != nil {
		return nil, err
	}
	return map[string]any{"device": e.peerName(peer), "root": "~/@Projects", "projects": out.Projects}, nil
}

func toolProjectBorrow(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	peer, err := e.namedDevice(ctx, a)
	if err != nil {
		return nil, err
	}
	rel := strings.Trim(strings.TrimSpace(argString(a, "path")), "/")
	if peer == "" || rel == "" {
		return nil, errors.New("name the lending device and the project's path relative to ~/@Projects")
	}
	cctx, cancel := withTimeout(ctx, 15*time.Minute)
	defer cancel()
	var item map[string]any
	err = e.chatAPI(cctx, http.MethodPost, chatPath("", "/projects/checkout"),
		map[string]any{"peer": peer, "relative": rel, "secret_files": argStrings(a, "credentials")}, &item)
	return item, err
}

func toolProjectReturn(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	id := strings.TrimSpace(argString(a, "id"))
	if id == "" {
		return nil, errors.New("id is required (projects_list)")
	}
	cctx, cancel := withTimeout(ctx, 15*time.Minute)
	defer cancel()
	var item map[string]any
	err := e.chatAPI(cctx, http.MethodPost, chatPath("", "/projects/return/"+url.PathEscape(id)), nil, &item)
	return item, err
}

func toolSigninsList(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	peer, err := e.namedDevice(ctx, a)
	if err != nil {
		return nil, err
	}
	var out struct {
		Accounts []map[string]any `json:"accounts"`
	}
	if err := e.chatAPI(ctx, http.MethodGet, chatPath(peer, "/accounts"), nil, &out); err != nil {
		return nil, err
	}
	keep := []string{"provider", "account", "name", "lendable", "lent_to", "borrowed_from", "hold_state", "quota", "warmup_until", "last_warmup"}
	var list []map[string]any
	for _, acc := range out.Accounts {
		row := map[string]any{}
		for _, k := range keep {
			if v, ok := acc[k]; ok {
				row[k] = v
			}
		}
		list = append(list, row)
	}
	return map[string]any{"device": e.peerName(peer), "signins": list}, nil
}

func toolSigninBorrow(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	peer, err := e.namedDevice(ctx, a)
	if err != nil {
		return nil, err
	}
	provider, name := argString(a, "provider"), argString(a, "name")
	if peer == "" || provider == "" {
		return nil, errors.New("name the lending device and the agent (claude, codex, qwen or agy)")
	}
	err = e.chatAPI(ctx, http.MethodPost, chatPath("", "/borrow/signin"), map[string]any{"provider": provider, "name": name, "peer": peer}, nil)
	if err != nil {
		return nil, err
	}
	return map[string]any{"status": "borrowing", "from": e.peerName(peer), "provider": provider, "name": name,
		"next": "signins_list on this device shows it as borrowed once the token arrived"}, nil
}

func toolSigninReturn(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	provider, name := argString(a, "provider"), argString(a, "name")
	if provider == "" {
		return nil, errors.New("provider is required")
	}
	err := e.chatAPI(ctx, http.MethodDelete, chatPath("", "/borrow/signin/"+url.PathEscape(provider)+"/"+url.PathEscape(name)), nil, nil)
	if err != nil {
		return nil, err
	}
	return map[string]any{"status": "returned", "provider": provider, "name": name}, nil
}
