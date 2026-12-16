// MCP tools for project chat history and flock-guarded project session locks, replacing manual lock files and transcript searches.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"covey/internal/agentchat"
)

func projectSessionTools() []mcpTool {
	return []mcpTool{
		{
			Name:        "project_recent_chats",
			Description: "The newest chats (default 3) in a project folder: status, last request and the agent's final reply (turn_open when it has none), whether it holds the project lock, its transcript path, plus PROGRESS.md's pending lines. chat_summary shows more turns. session_start includes this.",
			Schema: schema(map[string]string{
				"folder": "string: Absolute path of the project folder (default: this chat's working folder or cwd).",
				"limit":  "integer: Maximum number of recent chats to return (default 3, max 20).",
			}),
			run: toolProjectRecentChats,
		},
		{
			Name:        "project_lock",
			Description: "Inspect, claim, take over, or release the flock-guarded project session lock managed by Covey MCP (with live-owner verification and compatibility with legacy .agent-session-lock files).",
			Schema: map[string]any{
				"type":     "object",
				"required": []string{"action"},
				"properties": map[string]any{
					"action": map[string]any{
						"type":        "string",
						"enum":        []string{"status", "claim", "takeover", "release"},
						"description": "status: read current lock and live owner state; claim: acquire if free or already ours; takeover: replace only after verifying the previous owner is inactive; release: drop our own lock.",
					},
					"folder":          map[string]any{"type": "string", "description": "Absolute project/worktree root (default: this chat's folder or cwd)."},
					"task":            map[string]any{"type": "string", "description": "Short summary of the active task stored on the claim."},
					"agent_name":      map[string]any{"type": "string", "description": "Optional agent name override when running outside a Covey chat."},
					"chat_session_id": map[string]any{"type": "string", "description": "Optional session ID override when running outside a Covey chat."},
					"chat_path":       map[string]any{"type": "string", "description": "Optional transcript path override when running outside a Covey chat."},
				},
			},
			run: toolProjectLock,
		},
	}
}

type recentProjectChat struct {
	ID             string `json:"id"`
	Provider       string `json:"provider"`
	ProviderName   string `json:"provider_name,omitempty"`
	Account        string `json:"account,omitempty"`
	Status         string `json:"status,omitempty"`
	Title          string `json:"title,omitempty"`
	Cwd            string `json:"cwd"`
	UpdatedUTC     string `json:"updated_utc"`
	ChatPath       string `json:"chat_path"`
	NativeChatPath string `json:"native_chat_path,omitempty"`
	NativeID       string `json:"native_id,omitempty"`
	HoldsLock      bool   `json:"holds_lock,omitempty"`
	LastRequest    string `json:"last_request,omitempty"`
	LastReply      string `json:"last_reply,omitempty"`
	TurnOpen       bool   `json:"turn_open,omitempty"` // the last request has no reply: cut off or still running
	updatedMs      int64
	summaryPath    string
}

func resolveProjectFolder(ctx context.Context, e *mcpEnv, arg string) (string, error) {
	folder := strings.TrimSpace(arg)
	if folder == "" {
		if info, err := e.chatInfo(ctx); err == nil && strings.TrimSpace(info.Cwd) != "" {
			folder = info.Cwd
		} else if cli, ok := e.cliSession(ctx); ok && cli.Cwd != "" {
			folder = cli.Cwd
		}
	}
	if folder == "" {
		var err error
		folder, err = os.Getwd()
		if err != nil {
			return "", err
		}
	}
	if !filepath.IsAbs(folder) {
		return "", errors.New("folder must be an absolute path")
	}
	folder = filepath.Clean(folder)
	if resolved, err := filepath.EvalSymlinks(folder); err == nil {
		folder = resolved
	}
	return folder, nil
}

func sameOrChildFolder(candidate, root string) bool {
	if candidate == "" || root == "" {
		return false
	}
	c := filepath.Clean(candidate)
	if resolved, err := filepath.EvalSymlinks(c); err == nil {
		c = resolved
	}
	if c == root {
		return true
	}
	return strings.HasPrefix(c, root+string(filepath.Separator))
}

func nativeTranscriptPath(provider, nativeID string) string {
	if nativeID == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	switch {
	case provider == "claude" || provider == "claude-acp":
		matches, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", nativeID+".jsonl"))
		if len(matches) > 0 {
			return matches[0]
		}
	case provider == "codex":
		matches, _ := filepath.Glob(filepath.Join(home, ".codex", "sessions", "*", "*", "*", "rollout-*-"+nativeID+".jsonl"))
		if len(matches) > 0 {
			return matches[len(matches)-1]
		}
	case provider == "qwen":
		matches, _ := filepath.Glob(filepath.Join(home, ".qwen", "projects", "*", "chats", nativeID+".jsonl"))
		if len(matches) > 0 {
			return matches[0]
		}
	case provider == "agy":
		p := filepath.Join(home, ".gemini", "antigravity-cli", "brain", nativeID, ".system_generated", "logs", "transcript.jsonl")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func toolProjectRecentChats(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	folder, err := resolveProjectFolder(ctx, e, argString(a, "folder"))
	if err != nil {
		return nil, err
	}
	limit := argInt(a, "limit", 3)
	if limit < 1 {
		limit = 3
	}
	if limit > 20 {
		limit = 20
	}
	_, lockPath, _ := projectLockPaths(e.state, folder)
	lock, _ := readProjectLock(lockPath, folder)
	out := map[string]any{"project": folder}
	chats := e.recentChats(ctx, folder, limit, lock)
	out["count"], out["chats"] = len(chats), chats
	if pending := progressPending(folder); len(pending) > 0 {
		out["progress_pending"] = pending
	}
	return out, nil
}

// recentChats lists the newest chats in folder with their last request and reply and whether
// each holds lock.
func (e *mcpEnv) recentChats(ctx context.Context, folder string, limit int, lock *projectLockClaim) []recentProjectChat {
	var chats []recentProjectChat
	seenNative := map[string]bool{}

	var ov struct {
		Sessions []agentchat.Info `json:"sessions"`
	}
	if err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix, nil, &ov); err == nil {
		for _, s := range ov.Sessions {
			if !sameOrChildFolder(s.Cwd, folder) {
				continue
			}
			journal := filepath.Join(e.state, "agentchat", "sessions", s.ID, "items.jsonl")
			native := nativeTranscriptPath(s.Provider, s.NativeID)
			primary := native
			if primary == "" {
				primary = journal
			}
			if s.NativeID != "" {
				seenNative[s.Provider+"/"+s.NativeID] = true
			}
			summary := journal
			if st, err := os.Stat(journal); err != nil || st.Size() == 0 {
				summary = native
			}
			chats = append(chats, recentProjectChat{
				ID:             s.ID,
				Provider:       s.Provider,
				ProviderName:   s.ProviderName,
				Account:        s.Account,
				Status:         s.Status,
				Title:          s.Title,
				Cwd:            s.Cwd,
				UpdatedUTC:     time.UnixMilli(s.Updated).UTC().Format(time.RFC3339),
				ChatPath:       primary,
				NativeChatPath: native,
				NativeID:       s.NativeID,
				updatedMs:      s.Updated,
				summaryPath:    summary,
			})
		}
	}

	// Include terminal-started native CLI transcripts if we still have room.
	if len(chats) < limit {
		var hist agentchat.HistoryResult
		if err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/history", nil, &hist); err == nil {
			for _, h := range hist.Entries {
				if !sameOrChildFolder(h.Cwd, folder) {
					continue
				}
				if h.NativeID != "" && seenNative[h.Provider+"/"+h.NativeID] {
					continue
				}
				native := nativeTranscriptPath(h.Provider, h.NativeID)
				if native == "" {
					continue
				}
				chats = append(chats, recentProjectChat{
					ID:             firstNonEmptyString(h.Chat, h.NativeID),
					Provider:       h.Provider,
					Status:         "saved",
					Title:          h.Title,
					Cwd:            h.Cwd,
					UpdatedUTC:     time.UnixMilli(h.Updated).UTC().Format(time.RFC3339),
					ChatPath:       native,
					NativeChatPath: native,
					NativeID:       h.NativeID,
					updatedMs:      h.Updated,
					summaryPath:    native,
				})
			}
		}
	}

	sort.Slice(chats, func(i, j int) bool { return chats[i].updatedMs > chats[j].updatedMs })
	if len(chats) > limit {
		chats = chats[:limit]
	}
	for i := range chats {
		c := &chats[i]
		if c.NativeChatPath == c.ChatPath {
			c.NativeChatPath = ""
		}
		if lock != nil && (lock.CoveyChatID != "" && lock.CoveyChatID == c.ID ||
			lock.ChatSessionID != "" && (lock.ChatSessionID == c.NativeID || lock.ChatSessionID == c.ID)) {
			c.HoldsLock = true
		}
		if c.summaryPath == "" {
			continue
		}
		if turns, err := transcriptTurns(c.summaryPath); err == nil {
			c.LastRequest, c.LastReply, c.TurnOpen = lastExchange(turns, 300)
		}
	}
	return chats
}

// progressPending returns PROGRESS.md's pending lines: those marked "Pending:" and the items
// under a heading that names pending or next work.
func progressPending(folder string) []string {
	b, err := os.ReadFile(filepath.Join(folder, "PROGRESS.md"))
	if err != nil {
		return nil
	}
	var out []string
	inPending := false
	for _, line := range strings.Split(string(b), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "#") {
			h := strings.ToLower(t)
			inPending = strings.Contains(h, "pending") || strings.Contains(h, "not deployed") || strings.Contains(h, "blocked")
			continue
		}
		if t == "" {
			continue
		}
		if inPending && (strings.HasPrefix(t, "-") || strings.HasPrefix(t, "*") || len(t) > 0 && t[0] >= '0' && t[0] <= '9') ||
			strings.Contains(t, "Pending:") || strings.Contains(t, "**Pending") {
			out = append(out, clipText(t, 240))
			if len(out) >= 12 {
				break
			}
		}
	}
	return out
}

// --- project_lock ---

type projectLockClaim struct {
	AgentName     string            `json:"agent_name"`
	AgentID       string            `json:"agent_id,omitempty"`
	CoveyChatID   string            `json:"covey_chat_id,omitempty"`
	ChatSessionID string            `json:"chat_session_id,omitempty"`
	ChatPath      string            `json:"chat_path,omitempty"`
	ProjectPath   string            `json:"project_path"`
	Task          string            `json:"task,omitempty"`
	CreatedUTC    string            `json:"created_utc"`
	ResumedFrom   *projectLockClaim `json:"resumed_from,omitempty"`
	LegacyFile    string            `json:"legacy_file,omitempty"`
}

func projectLockPaths(state, project string) (dir, lockPath, guardPath string) {
	dir = filepath.Join(state, "project-locks")
	sum := sha256.Sum256([]byte(project))
	key := hex.EncodeToString(sum[:16])
	return dir, filepath.Join(dir, key+".json"), filepath.Join(dir, key+".guard")
}

func readLegacyProjectLock(project string) *projectLockClaim {
	for _, name := range []string{".agent-session-lock", ".agent-session.lock", ".agents-session-lock"} {
		p := filepath.Join(project, name)
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		claim := &projectLockClaim{ProjectPath: project, LegacyFile: p}
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
				continue
			}
			k, v, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			v = strings.TrimSpace(v)
			switch strings.TrimSpace(k) {
			case "agent_name":
				claim.AgentName = v
			case "agent_id":
				claim.AgentID = v
			case "covey_chat_id":
				claim.CoveyChatID = v
			case "chat_session_id":
				claim.ChatSessionID = v
			case "chat_path":
				claim.ChatPath = v
			case "created_utc":
				claim.CreatedUTC = v
			}
		}
		if claim.AgentName != "" || claim.ChatSessionID != "" || claim.ChatPath != "" {
			return claim
		}
	}
	return nil
}

func readProjectLock(lockPath, project string) (*projectLockClaim, error) {
	raw, err := os.ReadFile(lockPath)
	if err == nil {
		var claim projectLockClaim
		if err := json.Unmarshal(raw, &claim); err != nil {
			return nil, fmt.Errorf("corrupt project lock %s: %w", lockPath, err)
		}
		return &claim, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return readLegacyProjectLock(project), nil
}

func writeProjectLockAtomic(lockPath string, claim *projectLockClaim) error {
	b, err := json.MarshalIndent(claim, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(lockPath), ".lock-*.tmp")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), lockPath)
}

func (e *mcpEnv) callerClaim(ctx context.Context, project string, a map[string]any) projectLockClaim {
	claim := projectLockClaim{
		AgentName:     strings.TrimSpace(argString(a, "agent_name")),
		ChatSessionID: strings.TrimSpace(argString(a, "chat_session_id")),
		ChatPath:      strings.TrimSpace(argString(a, "chat_path")),
		ProjectPath:   project,
		Task:          strings.TrimSpace(argString(a, "task")),
		CreatedUTC:    time.Now().UTC().Format(time.RFC3339),
	}
	if info, err := e.chatInfo(ctx); err == nil {
		claim.CoveyChatID = info.ID
		if claim.AgentName == "" {
			claim.AgentName = info.Provider
		}
		claim.AgentID = firstNonEmptyString(claim.AgentID, info.Provider)
		if claim.ChatSessionID == "" {
			claim.ChatSessionID = firstNonEmptyString(info.NativeID, info.ID)
		}
		if claim.ChatPath == "" {
			claim.ChatPath = firstNonEmptyString(
				nativeTranscriptPath(info.Provider, info.NativeID),
				filepath.Join(e.state, "agentchat", "sessions", info.ID, "items.jsonl"),
			)
		}
	}
	if cli, ok := e.cliSession(ctx); ok {
		claim.CoveyChatID = cli.ID
		claim.AgentName = firstNonEmptyString(claim.AgentName, cli.Provider)
		claim.AgentID = firstNonEmptyString(claim.AgentID, cli.Provider)
		claim.ChatSessionID = firstNonEmptyString(claim.ChatSessionID, cli.NativeID, cli.ID)
		claim.ChatPath = firstNonEmptyString(claim.ChatPath, cli.Transcript, nativeTranscriptPath(cli.Provider, cli.NativeID))
	}
	if claim.AgentName == "" {
		claim.AgentName = "agent"
	}
	if claim.AgentID == "" {
		claim.AgentID = claim.AgentName
	}
	if claim.ChatSessionID == "" {
		claim.ChatSessionID = firstNonEmptyString(e.chat, fmt.Sprintf("pid-%d", os.Getpid()))
	}
	return claim
}

func sameLockOwner(existing *projectLockClaim, caller projectLockClaim) bool {
	if existing == nil {
		return false
	}
	if caller.CoveyChatID != "" && existing.CoveyChatID != "" {
		return existing.CoveyChatID == caller.CoveyChatID
	}
	if caller.ChatSessionID != "" && existing.ChatSessionID != "" {
		return existing.ChatSessionID == caller.ChatSessionID
	}
	return false
}

// lockOwnerActive checks Covey's live chat list to tell whether the lock owner is actively working.
func (e *mcpEnv) lockOwnerActive(ctx context.Context, claim *projectLockClaim) (active bool, status string) {
	if claim == nil {
		return false, "unlocked"
	}
	var ov struct {
		Sessions []agentchat.Info `json:"sessions"`
	}
	if err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix, nil, &ov); err != nil {
		return false, "unknown"
	}
	// An agent CLI in a terminal holds its lock while its process runs.
	var cli struct {
		Sessions []agentchat.CLISession `json:"sessions"`
	}
	if e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/cli", nil, &cli) == nil {
		for _, c := range cli.Sessions {
			if claim.CoveyChatID != "" && c.ID == claim.CoveyChatID ||
				claim.ChatSessionID != "" && (c.ID == claim.ChatSessionID || c.NativeID == claim.ChatSessionID) {
				return true, "terminal"
			}
		}
	}
	if strings.HasPrefix(claim.CoveyChatID, agentchat.CLIPrefix) {
		return false, "inactive"
	}
	// Older claims made outside a chat name the MCP server's process ("pid-N").
	if n, ok := strings.CutPrefix(claim.ChatSessionID, "pid-"); ok && claim.CoveyChatID == "" {
		if pid, err := strconv.Atoi(n); err == nil && pid > 1 && syscall.Kill(pid, 0) == nil {
			return true, "process"
		}
	}
	for _, s := range ov.Sessions {
		match := (claim.CoveyChatID != "" && s.ID == claim.CoveyChatID) ||
			(claim.ChatSessionID != "" && (s.NativeID == claim.ChatSessionID || s.ID == claim.ChatSessionID))
		if match {
			busy := s.Status == agentchat.StatusWorking || s.Status == agentchat.StatusStarting || s.Status == agentchat.StatusWaiting
			return busy, s.Status
		}
	}
	return false, "inactive"
}

func toolProjectLock(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	action := strings.ToLower(strings.TrimSpace(argString(a, "action")))
	if action == "" {
		action = "status"
	}
	project, err := resolveProjectFolder(ctx, e, argString(a, "folder"))
	if err != nil {
		return nil, err
	}
	dir, lockPath, guardPath := projectLockPaths(e.state, project)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	guard, err := os.OpenFile(guardPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	if err := syscall.Flock(int(guard.Fd()), syscall.LOCK_EX); err != nil {
		return nil, err
	}
	defer syscall.Flock(int(guard.Fd()), syscall.LOCK_UN)

	existing, err := readProjectLock(lockPath, project)
	if err != nil {
		return nil, err
	}
	caller := e.callerClaim(ctx, project, a)
	active, ownerStatus := e.lockOwnerActive(ctx, existing)

	switch action {
	case "status":
		return map[string]any{
			"project":      project,
			"locked":       existing != nil,
			"owned_by_me":  sameLockOwner(existing, caller),
			"owner_active": active,
			"owner_status": ownerStatus,
			"lock":         existing,
		}, nil

	case "claim":
		if existing != nil && !sameLockOwner(existing, caller) {
			return map[string]any{
				"claimed":      false,
				"locked":       true,
				"owner_active": active,
				"owner_status": ownerStatus,
				"lock":         existing,
				"message":      "project is already locked by another session; inspect its status and use action=takeover only if inactive",
			}, nil
		}
		if existing != nil && existing.ResumedFrom != nil {
			caller.ResumedFrom = existing.ResumedFrom
		}
		if err := writeProjectLockAtomic(lockPath, &caller); err != nil {
			return nil, err
		}
		if existing != nil && existing.LegacyFile != "" {
			_ = os.Remove(existing.LegacyFile)
		}
		return map[string]any{"claimed": true, "project": project, "lock": caller}, nil

	case "takeover":
		if existing != nil && !sameLockOwner(existing, caller) && active {
			return nil, fmt.Errorf("cannot take over project lock: current owner (%s) is still active (%s)", existing.AgentName, ownerStatus)
		}
		if existing != nil && !sameLockOwner(existing, caller) && ownerStatus == "unknown" {
			// An owner Covey cannot check is ambiguous, and an ambiguous owner blocks takeover.
			return nil, fmt.Errorf("cannot take over project lock: Covey cannot tell whether its owner (%s) is still working (the Covey agent is not reachable); ask the owner", existing.AgentName)
		}
		if existing != nil && !sameLockOwner(existing, caller) {
			prev := *existing
			prev.ResumedFrom = nil
			caller.ResumedFrom = &prev
		}
		if err := writeProjectLockAtomic(lockPath, &caller); err != nil {
			return nil, err
		}
		if existing != nil && existing.LegacyFile != "" {
			_ = os.Remove(existing.LegacyFile)
		}
		return map[string]any{"taken_over": true, "project": project, "lock": caller}, nil

	case "release":
		if existing == nil {
			return map[string]any{"released": true, "project": project, "was_locked": false}, nil
		}
		if !sameLockOwner(existing, caller) {
			return nil, fmt.Errorf("cannot release lock owned by %s (%s)", existing.AgentName, existing.ChatSessionID)
		}
		_ = os.Remove(lockPath)
		if existing.LegacyFile != "" {
			_ = os.Remove(existing.LegacyFile)
		}
		return map[string]any{"released": true, "project": project, "was_locked": true}, nil

	default:
		return nil, fmt.Errorf("unknown action %q (use status, claim, takeover, or release)", action)
	}
}
