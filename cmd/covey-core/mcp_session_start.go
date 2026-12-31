//go:build !slim || agents || mcp

// session_start: one MCP call that begins an agent's session — session status, the project lock (claimed when free), recent chats, detached jobs, PROGRESS.md, rules files, shared memories, UTC time, metered network and credential state.
package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/cespare/xxhash/v2"

	"covey/internal/agentchat"
	"covey/internal/devmode"
	"covey/internal/toolupdate"
)

// Size budgets the shared rules set for files every session reads.
const (
	progressBudget      = 3 << 10
	indexBudget         = 10 << 10
	memoriesBudget      = 4 << 10
	sharedRulesBudget   = 4 << 10
	projectRulesBudget  = 8 << 10
	combinedRulesBudget = 16 << 10
	progressHeadMax     = 60
	progressHeadByte    = 6 << 10
)

func sessionStartTool() mcpTool {
	return mcpTool{Name: "session_start", Description: "Call this first, once per session: mode, project lock (claimed when free), recent chats, running and unfinished jobs, open requests, PROGRESS.md, memories, network and credential state.",
		Schema: schema(map[string]string{
			"folder":        "Absolute project folder (default: this chat's folder or cwd).",
			"task":          "Short summary of the task, stored on the lock claim.",
			"memories_hash": "The memories.xxh64 from an earlier session_start: memories are omitted when unchanged.",
			"claim":         "boolean: Claim the lock when it is free (default true).",
		}), run: toolSessionStart}
}

// projectRoot finds the coding project around folder: the nearest directory up to (not
// including) home with a project marker. ok is false outside a project.
func projectRoot(folder string) (string, bool) {
	home, _ := os.UserHomeDir()
	return agentchat.ProjectRoot(folder, home)
}

// fileHead returns the first lines of path within the line and byte caps.
func fileHead(path string, lines, maxBytes int) (head string, size int64, total int, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", 0, 0, false
	}
	all := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	n := min(len(all), lines)
	head = strings.Join(all[:n], "\n")
	if len(head) > maxBytes {
		head = clipText(head, maxBytes)
	}
	return head, int64(len(b)), len(all), true
}

// ruleFiles lists the rules files agents read for folder, outermost first (sizes only).
func ruleFiles(folder string) []map[string]any {
	home, _ := os.UserHomeDir()
	var dirs []string
	for d := filepath.Clean(folder); ; d = filepath.Dir(d) {
		dirs = append(dirs, d)
		if d == home || d == filepath.Dir(d) {
			break
		}
	}
	var out []map[string]any
	for i := len(dirs) - 1; i >= 0; i-- {
		for _, n := range projectRuleNames {
			if dirs[i] == home && (n == "AGENTS.md" || n == "CLAUDE.md") {
				continue
			}
			p := filepath.Join(dirs[i], n)
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				out = append(out, map[string]any{"path": p, "bytes": st.Size()})
			}
		}
	}
	return out
}

// sessionNetProbe reads the current network for session_start (overridable in tests).
var sessionNetProbe = toolupdate.CurrentNetwork

// netState reports whether this device's internet is metered using Covey's own network policy
// (the owner's synced unmetered Wi-Fi list in STATE/toolupdate/settings.json, else the system's
// metered flag; unknown or offline counts as metered).
func netState(state string) map[string]any {
	rep := buildMeteredReport(state, sessionNetProbe)
	res := map[string]any{
		"metered": rep.Metered,
		"online":  rep.Online,
		"source":  rep.Source,
		"detail":  rep.Detail,
	}
	if rep.SSID != "" {
		res["wifi"] = rep.SSID
	}
	if rep.Device != "" {
		res["device"] = rep.Device
	}
	if len(rep.FreeWiFi) > 0 {
		res["free_wifi"] = rep.FreeWiFi
	}
	if rep.Metered {
		res["rule"] = "Defer non-blocking transfers over about 10 MB to an unmetered network."
	}
	return res
}

// credentialState says whether credential_run will work without the owner unlocking first,
// and when an active unlock ends ("until_agent_restart" or a UTC timestamp).
func (e *mcpEnv) credentialState(ctx context.Context) map[string]any {
	chat := e.secretChat(ctx)
	var st struct {
		Status struct {
			Exists   bool  `json:"exists"`
			Unlocked bool  `json:"unlocked"`
			Until    int64 `json:"until"`
			Count    int   `json:"count"`
		} `json:"status"`
		ChatUnlocked    bool   `json:"chat_unlocked"`
		UnlockScope     string `json:"unlock_scope"`
		ChatUnlockUntil int64  `json:"chat_unlock_until"`
	}
	path := agentchat.Prefix + "/hub/store"
	if chat != "" {
		path += "?chat=" + url.QueryEscape(chat)
	}
	if err := e.chatAPI(ctx, http.MethodGet, path, nil, &st); err != nil {
		return map[string]any{"error": err.Error()}
	}
	unlocked := st.Status.Unlocked || st.ChatUnlocked
	out := map[string]any{"store": st.Status.Exists, "count": st.Status.Count, "unlocked": unlocked}
	if unlocked {
		scope := st.UnlockScope
		untilMS := st.ChatUnlockUntil
		if scope == "" && st.Status.Unlocked {
			scope = "device"
			untilMS = st.Status.Until
		}
		if scope != "" {
			out["unlock_scope"] = scope
		}
		if untilMS > 0 {
			out["unlock_until_utc"] = time.UnixMilli(untilMS).UTC().Format(time.RFC3339)
		} else {
			out["unlock_until"] = "until_agent_restart"
		}
	} else if st.Status.Exists {
		if e.chat != "" {
			out["hint"] = "credential_run asks the owner to unlock on their device and waits; ask before starting a long job that needs one (credential_check)."
		} else {
			out["hint"] = "Locked for this terminal: the owner unlocks it in `covey agents` (or the Agent Hub in Covey) before credential_run works."
		}
	}
	return out
}

// ensureNewProjectLock re-checks folder once a manifest or .git appears during a session and
// claims the free project lock automatically (never taking over another owner's lock or
// reclaiming a lock this session already released).
func (e *mcpEnv) ensureNewProjectLock(ctx context.Context, folder string) map[string]any {
	if folder == "" {
		return nil
	}
	root, isProj := projectRoot(folder)
	if !isProj || e.wasLockReleased(root) || e.background(ctx) != "" {
		return nil
	}
	res, err := toolProjectLock(ctx, e, map[string]any{"action": "status", "folder": root})
	if err != nil {
		return nil
	}
	st, _ := res.(map[string]any)
	if locked, _ := st["locked"].(bool); locked {
		return nil
	}
	claimed, err := toolProjectLock(ctx, e, map[string]any{"action": "claim", "folder": root})
	if err != nil {
		return nil
	}
	cm, _ := claimed.(map[string]any)
	if ok, _ := cm["claimed"].(bool); !ok {
		return nil
	}
	return map[string]any{
		"claimed": true,
		"project": root,
		"note":    "Detected a new coding project in " + root + " and claimed the free project lock.",
	}
}

// asClaim reads the lock project_lock returned (a pointer for status, a value for claim).
func asClaim(v any) *projectLockClaim {
	switch c := v.(type) {
	case *projectLockClaim:
		return c
	case projectLockClaim:
		return &c
	}
	return nil
}

const (
	jobsMax    = 8
	jobsRecent = 48 * time.Hour
)

// currentJobs are the running jobs and the newest others of the last two days; older counts the rest.
func currentJobs(jobs []agentchat.DetachedJob, now time.Time) (list []map[string]any, older int) {
	list = []map[string]any{}
	for _, j := range jobs {
		at, _ := time.Parse(time.RFC3339, j.UpdatedUTC)
		if j.State != agentchat.JobRunning && (now.Sub(at) > jobsRecent || len(list) >= jobsMax) {
			older++
			continue
		}
		row := map[string]any{"name": j.Name, "state": j.State, "updated_utc": j.UpdatedUTC}
		if j.Unit != "" {
			row["unit"] = j.Unit
		}
		if j.PID != 0 {
			row["pid"] = j.PID
		}
		if j.ExitCode != nil && *j.ExitCode != 0 {
			row["exit_code"] = *j.ExitCode
		}
		var files []string
		for name, has := range map[string]bool{"brief.md": j.HasBrief, "notes.md": j.HasNotes, "result.md": j.HasResult} {
			if has {
				files = append(files, name)
			}
		}
		if len(files) > 0 {
			sort.Strings(files)
			row["files"] = strings.Join(files, " ")
		}
		list = append(list, row)
	}
	return list, older
}

// briefChats says of each earlier chat what decides whether to read more (chat_summary with its id).
func briefChats(chats []recentProjectChat, root string) []map[string]any {
	out := []map[string]any{}
	for _, c := range chats {
		row := map[string]any{"id": c.ID, "agent": firstNonEmptyString(c.ProviderName, c.Provider), "title": clipText(c.Title, 80), "updated_utc": c.UpdatedUTC}
		if filepath.Clean(c.Cwd) != root {
			row["folder"] = c.Cwd
		}
		if c.LastRequest != "" {
			row["last_request"] = clipText(c.LastRequest, 240)
		}
		if c.LastReply != "" {
			row["last_reply"] = clipText(c.LastReply, 240)
		}
		if c.TurnOpen {
			row["turn_open"] = true
		}
		if c.HoldsLock {
			row["holds_lock"] = true
		}
		out = append(out, row)
	}
	return out
}

func toolSessionStart(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	out := map[string]any{"now_utc": time.Now().UTC().Format(time.RFC3339)}
	if st, err := toolSessionStatus(ctx, e, nil); err == nil {
		if m, ok := st.(map[string]any); ok {
			delete(m, "project_lock_claimed") // said once, under lock
		}
		out["session"] = st
	}
	folder, err := resolveProjectFolder(ctx, e, argString(a, "folder"))
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	root, isProject := projectRoot(folder)
	emptyDir := !isProject && agentchat.IsEmptyProjectDir(folder, home)
	parent := e.background(ctx)
	claim := (a["claim"] == nil || argBool(a, "claim")) && parent == ""
	newProjectRequested := emptyDir && strings.TrimSpace(argString(a, "task")) != "" && claim
	if newProjectRequested {
		isProject = true
		root = filepath.Clean(folder)
	}
	proj := map[string]any{"folder": root, "coding_project": isProject}
	if emptyDir {
		proj["empty_dir"] = true
	}
	out["project"] = proj
	var warnings []string

	// The lock: claim it when free; report a live or stale owner instead of taking over.
	var lock *projectLockClaim
	if isProject {
		args := map[string]any{"action": "status", "folder": root}
		for _, k := range []string{"task", "agent_name", "chat_session_id", "chat_path"} {
			if v := argString(a, k); v != "" {
				args[k] = v
			}
		}
		res, err := toolProjectLock(ctx, e, args)
		if err != nil {
			out["lock"] = map[string]any{"error": err.Error()}
		} else {
			st := res.(map[string]any)
			lock = asClaim(st["lock"])
			locked, _ := st["locked"].(bool)
			mine, _ := st["owned_by_me"].(bool)
			active, _ := st["owner_active"].(bool)
			switch {
			case parent != "" && (!locked || lock != nil && lock.CoveyChatID == parent):
				st["state"] = "parent"
				st["message"] = "This is a background chat: the lock belongs to the chat that started it. Do not claim it; do what that chat's message asks."
				out["lock"] = st
			case (!locked || mine) && claim:
				args["action"] = "claim"
				if res, err := toolProjectLock(ctx, e, args); err != nil {
					out["lock"] = map[string]any{"error": err.Error()}
				} else {
					c := res.(map[string]any)
					c["state"] = "claimed"
					out["lock"] = c
					lock = asClaim(c["lock"])
				}
			case !locked || mine:
				st["state"] = "free"
				out["lock"] = st
			case active || st["owner_status"] == "unknown":
				st["state"] = "busy"
				st["message"] = "Another session works here (or Covey cannot verify that it stopped). Do not take over or edit; ask the owner or work elsewhere."
				out["lock"] = st
			default:
				st["state"] = "stale"
				st["message"] = "The previous owner is inactive. Recover its unfinished, already-authorized task (owner_last_turns below, chat_summary for more), then project_lock action=takeover."
				if lock != nil {
					tpath := ""
					if lock.ChatPath != "" && transcriptAllowed(e.state, lock.ChatPath) {
						if _, err := os.Stat(lock.ChatPath); err == nil {
							tpath = lock.ChatPath
						}
					}
					if tpath == "" {
						if id := firstNonEmptyString(lock.CoveyChatID, lock.ChatSessionID); id != "" {
							tpath, _ = e.chatTranscript(ctx, id)
						}
					}
					if tpath != "" {
						if turns, err := transcriptTurns(tpath); err == nil {
							if len(turns) > 4 {
								turns = turns[len(turns)-4:]
							}
							for i := range turns {
								turns[i].Text = clipText(turns[i].Text, 600)
							}
							st["owner_last_turns"] = turns
						}
					}
				}
				out["lock"] = st
			}
		}
	} else if emptyDir {
		out["lock"] = map[string]any{"state": "empty", "message": "Empty folder: if the task is to create a coding project here, call project_lock action=claim (AGENTS.md › Scope)."}
	} else {
		out["lock"] = map[string]any{"state": "none", "message": "Not a coding project: create no lock, PROGRESS.md, index or .git here (AGENTS.md › Scope)."}
	}

	// Recent chats, without this one.
	self := e.chat
	if cli, ok := e.cliSession(ctx); ok {
		self = cli.ID
	}
	var others []recentProjectChat
	for _, c := range e.recentChats(ctx, root, 4, lock) {
		if c.ID != self && len(others) < 3 {
			others = append(others, c)
		}
	}
	out["recent_chats"] = briefChats(others, root)

	// PROGRESS.md and the index.
	if head, size, total, ok := fileHead(filepath.Join(root, "PROGRESS.md"), progressHeadMax, progressHeadByte); ok {
		p := map[string]any{"path": filepath.Join(root, "PROGRESS.md"), "bytes": size, "lines": total, "head": head}
		if total > progressHeadMax {
			p["note"] = fmt.Sprintf("first %d of %d lines", progressHeadMax, total)
		}
		if pending := progressPending(root); len(pending) > 0 && (total > progressHeadMax || int(size) > progressHeadByte) {
			p["pending"] = pending
		}
		proj["progress"] = p
		if size > progressBudget {
			warnings = append(warnings, fmt.Sprintf("PROGRESS.md is %d bytes (budget about %d): keep only current state, pending work, what is in code but not deployed and the next step; history belongs in Git.", size, progressBudget))
		}
	}
	for _, idx := range []string{"agents/INDEX.md", "docs/PROJECT_MAP.md"} {
		if st, err := os.Stat(filepath.Join(root, idx)); err == nil {
			proj["index"] = map[string]any{"path": filepath.Join(root, idx), "bytes": st.Size()}
			if idx == "agents/INDEX.md" && st.Size() > indexBudget {
				warnings = append(warnings, fmt.Sprintf("agents/INDEX.md is %d bytes (budget about %d): one or two lines per location, no change logs.", st.Size(), indexBudget))
			}
			break
		}
	}

	// Rules and memories.
	hub, _ := e.hubOverview(ctx)
	projRules := ruleFiles(folder)
	rules := map[string]any{"project": projRules}
	var totalRuleBytes int64
	for _, rf := range projRules {
		sz, _ := rf["bytes"].(int64)
		totalRuleBytes += sz
		if sz > projectRulesBudget {
			p, _ := rf["path"].(string)
			warnings = append(warnings, fmt.Sprintf("%s is %d bytes (budget %d): keep project rules concise and move step-by-step guides to docs/.", filepath.Base(p), sz, projectRulesBudget))
		}
	}
	if len(hub.Rules) > 0 {
		agent := clientAgent(e.client)
		if agent == "" {
			agent = ancestorAgent(os.Getpid())
		}
		sharedPath := hub.Rules[0].Path
		rules["shared"] = sharedPath
		rules["shared_in_your_instructions"] = rulesLinked(hub, agent)
		if st, err := os.Stat(sharedPath); err == nil {
			rules["shared_bytes"] = st.Size()
			totalRuleBytes += st.Size()
			if st.Size() > sharedRulesBudget {
				warnings = append(warnings, fmt.Sprintf("shared AGENTS.md is %d bytes (budget %d): keep it to concise policy and move procedures or agent-specific rules into guides/<topic>.md.", st.Size(), sharedRulesBudget))
			}
		}
	}
	if totalRuleBytes > 0 {
		rules["total_bytes"] = totalRuleBytes
		if totalRuleBytes > combinedRulesBudget {
			warnings = append(warnings, fmt.Sprintf("combined rules use %d bytes (budget %d, safely below Codex's 32 KiB default): move detailed guides out of AGENTS.md into guides/ or docs/.", totalRuleBytes, combinedRulesBudget))
		}
	}
	out["rules"] = rules
	if len(hub.Memories) > 0 {
		var paths []string
		var text strings.Builder
		var totalMemBytes int64
		for _, m := range hub.Memories {
			paths = append(paths, m.Path)
			if st, err := os.Stat(m.Path); err == nil {
				totalMemBytes += st.Size()
			}
			if t, err := e.hubText(ctx, m.Path); err == nil {
				fmt.Fprintf(&text, "<!-- %s -->\n%s\n", m.Path, strings.TrimSpace(t))
			}
		}
		if totalMemBytes > memoriesBudget {
			warnings = append(warnings, fmt.Sprintf("MEMORIES.md is %d bytes (budget %d): keep concise cross-project owner facts only and prune or condense superseded lines.", totalMemBytes, memoriesBudget))
		}
		sum := fmt.Sprintf("%016x", xxhash.Sum64String(text.String()))
		mem := map[string]any{"paths": paths, "bytes": totalMemBytes, "xxh64": sum}
		if argString(a, "memories_hash") == sum {
			mem["unchanged"] = true
		} else {
			mem["text"] = text.String()
		}
		out["memories"] = mem
	}

	if open := e.openRequests(ctx, root); len(open) > 0 {
		out["open_requests"] = map[string]any{"items": open, "hint": "What the owner asked for in this project and is not finished. Keep it current with the requests tool; do not start another chat's in_progress item unless you take over its work."}
	}
	if jobsDir, jobs := agentchat.ListDetachedJobs(ctx, home, folder); len(jobs) > 0 {
		now, older := currentJobs(jobs, time.Now())
		dj := map[string]any{"folder": jobsDir, "jobs": now}
		if older > 0 {
			dj["older"] = older // in the folder; nobody waits for them
		}
		if len(now) > 0 {
			dj["hint"] = "Adopt running jobs (never restart them) and reuse finished results."
		}
		out["detached_jobs"] = dj
	}
	out["network"] = netState(e.state)
	if devmode.Enabled(e.state) {
		out["covey_feedback"] = map[string]any{"reporting_enabled": true, "hint": feedbackHint}
	}
	if len(warnings) > 0 {
		out["warnings"] = warnings
	}
	return out, nil
}
