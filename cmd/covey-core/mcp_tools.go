//go:build !slim || agents

// The Covey MCP server's tools: session and mode, questions and notifications for the owner, paired devices, the browser, ports, files, commands, Developer Mode, the Covey CLI and the Agent Hub.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"covey/internal/agentchat"
	"covey/internal/browserhost"
	"covey/internal/cdp"
	"covey/internal/devmode"
	"covey/internal/opgrant"
	"covey/internal/peerlink"
	"covey/internal/toolupdate"
	"covey/protocol"
)

const tabArg = "string: Tab id from action=tabs (default: the active tab)."

const deviceArg = "Omit for the device operating this chat, \"this\" for this device, or a paired device's name or ID."

// autoWakeTools reach another device; withWake retries them once after a silent wake.
var autoWakeTools = map[string]bool{"run_command": true, "files_roots": true, "files_list": true, "files_send": true, "files_pull": true,
	"port_forward": true, "port_expose": true, "dev": true, "device_info": true, "browser": true}

func mcpTools() []mcpTool {
	tools := []mcpTool{
		// --- session ---
		sessionStartTool(),
		{Name: "session_status", Description: "The interaction mode (attended: ask and wait; unattended: decide and record it), this device, the device operating this chat and what it lets this chat use (browser, ports, Developer Mode). session_start includes it; call this to recheck.",
			Schema: schema(nil), run: toolSessionStatus},
		{Name: "stuck_report", Description: "Repeated failures: how often each agent and model got stuck retrying the same failing tool call (the same tool and error " +
			"three times), the latest cases, and this chat's own if it is stuck now. Covey records these by itself; session_status also shows " +
			"`stuck` when this chat repeats a failure. When you are stuck, stop retrying the same way: find the root cause, change the approach, or tell the owner what blocks you.",
			Schema: schema(nil), run: toolStuckReport},
		{Name: "ask_user", Description: "Ask the owner a question on the device they operate this chat from (a notification with the options as buttons, and the chat's question card). If this is a blocked Requests panel item, set tracked_request_id so the owner's chat answer clears its Needs you status. In unattended mode Covey answers at once with the recommended (first) option, but never approves real devices, installs, releases, deploys or pushes. Waits up to `wait` seconds (default 45, max 55); if still pending, call ask_result with the returned request id. State answered always carries the answer; dismissed means the owner closed the question without one, which is not consent (message holds what they wrote instead, if anything).",
			Schema: map[string]any{"type": "object", "required": []string{"question"}, "properties": map[string]any{
				"question": map[string]any{"type": "string", "description": "The question, standing on its own."},
				"header":   map[string]any{"type": "string", "description": "A short label (max 12 chars)."},
				"options": map[string]any{"type": "array", "description": "2–12 choices, recommended first. Strings or {label, description}. The owner can always type another answer.",
					"items": map[string]any{"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "object", "properties": map[string]any{"label": map[string]any{"type": "string"}, "description": map[string]any{"type": "string"}}, "required": []string{"label"}}}}},
				"multi":              map[string]any{"type": "boolean", "description": "Allow several options."},
				"wait":               map[string]any{"type": "integer", "description": "Seconds to wait for the answer (0–55)."},
				"tracked_request_id": map[string]any{"type": "integer", "description": "Number of the already blocked Requests panel item that this question answers. Use only for that same decision."},
			}}, run: toolAsk},
		{Name: "ask_result", Description: "The answer to an ask_user question that was still pending; waits up to `wait` seconds (default 45). Same states as ask_user: dismissed is no answer and no consent.",
			Schema: schema(map[string]string{"request": "The request id ask_user returned.", "wait": "integer: Seconds to wait (0–55)."}, "request"), run: toolAskResult},
		requestsTool(),
		backgroundChatTool(),
		feedbackTool(),
		{Name: "notify_user", Description: "Alert the owner with a notification (or make the device ring or vibrate) on the operating device or another paired device. Use it for finished work, a blocker, or something they must look at; use ask_user for questions.",
			Schema: schema(map[string]string{"message": "What to tell the owner (one or two sentences).", "device": "string: " + deviceArg, "mode": "notify (default), ring, vibrate, speak or stop."}, "message"), run: toolNotify},
		{Name: "speak", Description: "Say a two- or three-sentence summary aloud on the operating device when the owner turned Read aloud on there (else a quiet notification): what changed, what works, what is left at the end of a task, or sparingly a blocker. Never output, code, logs, paths or lists. Use the owner's language (English or Roman Urdu).",
			Schema: schema(map[string]string{"text": "The words to say, plain sentences (at most about 900 characters).", "device": "string: " + deviceArg}, "text"), run: toolSpeak},

		// --- devices ---
		{Name: "devices_list", Description: "This device and every paired Covey device: name, ID, status, SSH name, last addresses and the live link per service (files, ssh, desktop, chat: transport LAN/Tailscale/WireGuard/relay/ADB, direct or relayed). Marks the device operating this chat.",
			Schema: schema(map[string]string{"all": "boolean: Also list devices that are not paired (pending, revoked)."}), run: toolDevicesList},
		{Name: "device_info", Description: "One device in detail: its Covey version, OS, features and capabilities (terminal, files, desktop, browser, sync, vaults…), its links, and what this chat may use there through an operator grant.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg}), run: toolDeviceInfo},

		// --- browser (one tool; the browser_* names stay callable for a release) ---
		browserTool(),

		// --- ports ---
		{Name: "port_expose", Description: "Serve a port of this device (a dev server, API) on another device's localhost, through the operator grant that device gave this chat, so its browser, Chrome or an installed APK can use http://127.0.0.1:PORT. Lasts until the grant ends or port_close.",
			Schema: schema(map[string]string{"port": "integer: The port on this device.", "device": "string: " + deviceArg, "remote_port": "integer: The port on that device (default: the same, or a free one)."}, "port"), run: toolPortExpose},
		{Name: "port_forward", Description: "The reverse: serve another device's localhost port on this device's 127.0.0.1 (through its operator grant, or agent SSH when that device lets this one use Terminal and commands). Lasts while this MCP server runs or until port_close.",
			Schema: schema(map[string]string{"port": "integer: The port on that device.", "device": "string: " + deviceArg, "local_port": "integer: The port here (default: the same, or a free one)."}, "port"), run: toolPortForward},
		{Name: "ports_list", Description: "Ports forwarded to this device by this server, and this device's ports exposed on the operating device.",
			Schema: schema(nil), run: toolPortsList},
		{Name: "port_close", Description: "Stop a forward (local_port) or an exposed port (exposed_port on the operating device), or all of them.",
			Schema: schema(map[string]string{"local_port": "integer: A port_forward's port here.", "exposed_port": "integer: A port_expose's port on that device.", "device": "string: " + deviceArg, "all": "boolean: Close every forward and exposed port."}), run: toolPortClose},

		// --- files ---
		{Name: "files_roots", Description: "The folders a paired device shares with this one (Covey file access).",
			Schema: schema(map[string]string{"device": "string: " + deviceArg}), run: toolFilesRoots},
		{Name: "files_list", Description: "List a folder (or stat a file) in one of a device's shared roots.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "root": "The root's id from files_roots.", "path": "Relative path (default \".\").", "stat": "boolean: Stat the path instead of listing it.", "page": "Page cursor from a previous listing."}, "root"), run: toolFilesList},
		{Name: "files_send", Description: "Send files or folders from this device to a paired device's Covey inbox (Quick Share; the owner sees them there).",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "paths": "array: Absolute paths of files or folders here."}, "paths"), run: toolFilesSend},
		{Name: "files_pull", Description: "Copy a file or folder from a device's shared root to this device (checked with XXH64; never overwrites: dest must not exist).",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "root": "The root's id.", "path": "Relative path in the root.", "dest": "Absolute destination path here (must not exist)."}, "root", "path", "dest"), run: toolFilesPull},

		// --- commands ---
		{Name: "run_command", Description: "Run a shell command on a paired device over Covey's agent SSH (needs that device's \"Terminal and commands\" permission for this one) and return its output and exit status.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "command": "The shell command.", "timeout": "integer: Seconds (default 120, max 600)."}, "command"), run: toolRunCommand},
		{Name: "dev", Description: "Covey Developer Mode on a device: inspect and drive the Covey app itself (status, logs, errors, console, trace, tree, find TEXT, tap TARGET, text TARGET VALUE, submit, scroll [TARGET] DIR, drag X1,Y1 X2,Y2, back, screenshot). TARGET is visible text, #ID from tree, or X,Y. Developer Mode must be on there (Settings → Diagnostics).",
			Schema: map[string]any{"type": "object", "required": []string{"args"}, "properties": map[string]any{
				"device": map[string]any{"type": "string", "description": deviceArg},
				"args":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The dev command and its arguments, e.g. [\"tap\", \"Settings\"] or [\"logs\", \"-n\", \"80\"]."},
			}}, run: toolDev},
		{Name: "covey_cli", Description: "Run any other covey command on this device and return its JSON (vaults: [\"vault\", …]; Syncthing: [\"syncthing\", …]; SSH hosts and Tailscale devices: [\"ssh-hosts\", …], [\"tailnet\", …]; access, relay, link, connection, operator, secret status …). Pairing, identity, removal and backup commands are not available here.",
			Schema: map[string]any{"type": "object", "required": []string{"args"}, "properties": map[string]any{
				"args":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Arguments after `covey`."},
				"stdin": map[string]any{"type": "string", "description": "Text for the command's standard input."},
			}}, run: toolCoveyCLI},

		// --- hub ---
		{Name: "agent_rules", Description: "The shared rules (~/.afzl-covey/AGENTS.md), the guide list and a project's own rules files (AGENTS.md, CLAUDE.md, GEMINI.md, QWEN.md… from the folder up to home), for an agent whose own rules file lacks them.",
			Schema: schema(map[string]string{"folder": "Absolute path of the project folder (default: this server's working folder).", "memories": "boolean: Include the shared memories too."}), run: toolAgentRules},
		{Name: "credential_names", Description: "Named credentials on this device (never values): each one's kind, what it grants and who uses it (from guides/credentials.md), whether it is unlocked for this chat, and names missing from the index.",
			Schema: schema(map[string]string{"query": "Words to match in names, scopes and users (empty lists all)."}), run: toolCredentialNames},
		{Name: "credential_check", Description: "Before a job, check in one call that every credential it needs exists and is unlocked for this chat or terminal. With wait, a locked chat asks the owner for the PIN on their device and waits.",
			Schema: schema(map[string]string{"names": "array: Credential names (or prefixes ending in /) the job needs.", "wait": "integer: Seconds to wait for the owner to unlock them (0–55; 0: only check)."}, "names"), run: toolCredentialCheck},
		{Name: "credential_run", Description: "Run a program on this device with a named credential in its environment after the normal Agent Hub unlock. The result contains only the exit code. Program output and credentials never enter the MCP response.",
			Schema: schema(map[string]string{"name": "Credential name.", "argv": "array: Program and each argument separately.", "variable": "Environment variable for a single token or password. Omit for an Env file.", "wait": "integer: Seconds to wait for the owner to unlock (0–55).", "timeout": "integer: Program timeout in seconds."}, "name", "argv"), run: toolCredentialRun},
		{Name: "credential_store_file", Description: "Seal a local credential file into the Agent Hub under a name. Pass only the filename and metadata. The result contains no credential value.",
			Schema: schema(map[string]string{"name": "Credential name.", "file": "Absolute path of the existing file on this device.", "kind": "Optional Agent Hub credential kind.", "rotating": "boolean: This credential refreshes."}, "name", "file"), run: toolCredentialStoreFile},
		{Name: "hub_overview", Description: "The Agent Hub on this device: shared rules (AGENTS.md), memories, guides (including the installed-tools log), resumable sessions, MCP servers per agent, credential names (never values) and agent CLI versions.",
			Schema: schema(nil), run: toolHubOverview},
		{Name: "hub_read", Description: "Read a hub Markdown file (a path from hub_overview).",
			Schema: schema(map[string]string{"path": "Absolute path."}, "path"), run: toolHubRead},
		{Name: "hub_write", Description: "Replace or append to a hub Markdown file (rules, memories, guides, session notes). Covey keeps the old text under ~/.afzl-covey/.rollback and the owner sees the change in Covey → Agents → Hub.",
			Schema: schema(map[string]string{"path": "Absolute path of a hub Markdown file.", "content": "The new text (or the text to append).", "append": "boolean: Append instead of replacing.", "create": "boolean: Create a new Markdown file in a hub folder."}, "path", "content"), run: toolHubWrite},
		{Name: "memory_add", Description: "Record something the owner stated that applies beyond this project, as a dated line in the shared memories (MEMORIES.md).",
			Schema: schema(map[string]string{"text": "One line."}, "text"), run: toolMemoryAdd},
		{Name: "tool_installed_add", Description: "Log a CLI tool or MCP server you installed in the shared installed-tools log (newest first).",
			Schema: schema(map[string]string{"tool": "Name.", "version": "Version.", "how": "How it was installed (command or source).", "purpose": "Why agents need it.", "agents": "Agents or configs that use it."}, "tool", "how", "purpose"), run: toolToolInstalled},
		{Name: "mcp_servers", Description: "The MCP servers in Covey's registry and in each agent's config on this device, and whether they match.",
			Schema: schema(nil), run: toolMCPServers},
		{Name: "cli_tools", Description: "The agent CLIs Covey manages on this device (claude, codex, qwen, agy…): installed and latest versions.",
			Schema: schema(nil), run: toolCLITools},
	}
	tools = append(tools, legacyBrowserTools()...)
	tools = append(tools, deviceTools()...)
	tools = append(tools, envCheckTool())
	// Tools that reach another device wake it once (silently) when it does not answer.
	for i := range tools {
		if autoWakeTools[tools[i].Name] {
			tools[i].run = withWake(tools[i].run)
		}
	}
	tools = append(tools, chatSummaryTools()...)
	return append(tools, projectTools()...)
}

// --- session ---

func toolSessionStatus(ctx context.Context, e *mcpEnv, _ map[string]any) (any, error) {
	out := map[string]any{}
	this := map[string]any{"os": runtime.GOOS, "covey": protocol.AppVersion}
	if e.id != nil {
		this["id"], this["name"] = e.id.ID, e.id.Name
	}
	out["this_device"] = this
	var dm struct{ Mode, Source string }
	_ = e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/mode", nil, &dm)
	mode := map[string]any{"device_mode": dm.Mode, "device_source": dm.Source}
	effective := dm.Mode
	info, err := e.chatInfo(ctx)
	if cli, ok := e.cliSession(ctx); ok {
		// An agent CLI in a terminal: a CLI session on this device, operated from that terminal.
		c := map[string]any{"id": cli.ID, "kind": "terminal", "agent": firstNonEmptyString(cli.ProviderName, cli.Provider),
			"title": cli.Title, "folder": cli.Cwd, "account": cli.AccountLabel, "pid": cli.PID}
		if cli.NativeID != "" {
			c["native_id"] = cli.NativeID
		}
		if cli.Chat != "" {
			c["continues_chat"] = cli.Chat
		}
		if cli.NativeID != "" {
			var rep agentchat.StuckReport
			q := url.Values{"agent": {cli.Provider}, "session": {cli.NativeID}}
			if e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/stuck?"+q.Encode(), nil, &rep) == nil && rep.Session != nil {
				c["stuck"], c["stuck_hint"] = rep.Session, stuckHint
			}
		}
		out["chat"] = c
		out["permissions"] = map[string]any{"configured": firstNonEmptyString(cli.Permissions, "ask")}
		o := map[string]any{"here": true, "known": true, "os": runtime.GOOS,
			"hint": "The owner works in this agent's terminal on this device. Ask with your own question tool when attended; notify_user alerts this device."}
		if e.id != nil {
			o["device"], o["name"] = e.id.ID, e.id.Name
		}
		if cli.Remote != "" {
			o["here"], o["ssh_from"] = false, cli.Remote
			o["hint"] = "The owner reaches this terminal over SSH from " + cli.Remote + ". Ask with your own question tool when attended."
		}
		out["operator"] = o
	} else if err != nil {
		out["chat"] = map[string]any{"error": err.Error()}
	} else {
		chat := map[string]any{"id": info.ID, "agent": firstNonEmptyString(info.ProviderName, info.Provider), "title": info.Title,
			"folder": info.Cwd, "model": info.Model, "loop": info.Loop, "account": info.Account}
		if info.From != "" {
			chat["from"] = info.From
			chat["from_hint"] = "This chat took over from chat " + info.From + "; call chat_summary with that ID for its last turns."
		}
		if info.Stuck != nil {
			chat["stuck"], chat["stuck_hint"] = info.Stuck, stuckHint
		}
		if len(info.BackgroundTasks) > 0 {
			var bg []map[string]any
			for _, t := range info.BackgroundTasks {
				bg = append(bg, map[string]any{"name": t.Name, "since": time.UnixMilli(t.Since).UTC().Format(time.RFC3339)})
			}
			chat["background_tasks"] = bg
		}
		if lw := info.LostWork; lw != nil {
			chat["lost_work"] = map[string]any{"at": time.UnixMilli(lw.At).UTC().Format(time.RFC3339), "reason": lw.Reason,
				"tasks": lw.Tasks, "count": lw.Count, "hint": "Your previous process ended while these background tasks ran; they stopped. Check what they left and resume them."}
		}
		if info.TurnRetries > 0 {
			chat["api_retries"] = map[string]any{"this_turn": info.TurnRetries, "last": info.RetryNote,
				"hint": "Claude's API failed and the request was retried; the turn paused meanwhile. Mention it if the owner asks why it was slow."}
		}
		out["chat"] = chat
		if info.Mode != "" {
			permissions := map[string]any{"configured": info.Mode}
			if info.ActiveMode != "" {
				permissions["running_turn"] = info.ActiveMode
				permissions["change_applies_next_turn"] = info.ActiveMode != info.Mode
			}
			out["permissions"] = permissions
		}
		if info.Interaction != "" {
			mode["chat_override"] = info.Interaction
			effective = info.Interaction
		}
	}
	if effective == "" {
		effective = agentchat.ModeUnattended
	}
	mode["mode"] = effective
	if effective == agentchat.ModeAttended {
		mode["meaning"] = "Attended: ask the owner (ask_user) when a decision is theirs and wait for the answer; Covey answers with your recommended option if they do not reply in time. Real devices, installs, releases, deploys and pushes are never approved that way: without the owner's own yes, test on Waydroid, an emulator or the web."
	} else {
		mode["meaning"] = "Unattended: do not wait for the owner; take the best authorized default and record the decision (the project's DECISSIONS.md). ask_user still works but Covey answers at once with the recommended option. Real devices, installs, releases, deploys and pushes are never approved that way: without the owner's own yes, test on Waydroid, an emulator or the web."
	}
	out["mode"] = mode
	if e.chat != "" {
		op, err := e.operator(ctx)
		if err != nil {
			out["operator"] = map[string]any{"error": err.Error()}
		} else {
			o := map[string]any{"device": op.Device, "name": op.Name, "os": op.OS, "here": op.Here, "known": op.Known, "browser": op.Browser}
			if op.Since > 0 {
				o["last_message"] = time.UnixMilli(op.Since).UTC().Format(time.RFC3339)
			}
			if !op.Here && op.Device != "" {
				if links := e.liveLinks(ctx, op.Device); len(links) > 0 {
					o["links"] = links
				}
				if token := e.grant(ctx, op.Device); token != "" {
					var g map[string]any
					if err := e.peerCall(ctx, op.Device, http.MethodGet, "/v1/operate", map[string]string{opgrant.Header: token}, nil, &g); err == nil {
						if exp, ok := g["expires"].(float64); ok {
							g["expires"] = time.UnixMilli(int64(exp)).UTC().Format(time.RFC3339)
						}
						o["grant"] = g
					} else {
						o["grant"] = map[string]any{"error": err.Error()}
					}
				} else {
					o["grant"] = "none: the operating device has not granted this chat its browser or ports (its Covey is older, or the owner turned grants off)"
				}
			}
			o["hint"] = op.Hint
			out["operator"] = o
		}
	}
	if cs := e.credentialState(ctx); cs["error"] == nil {
		out["credentials"] = cs
	}
	if folder, ferr := resolveProjectFolder(ctx, e, ""); ferr == nil {
		if claimed := e.ensureNewProjectLock(ctx, folder); claimed != nil {
			out["project_lock_claimed"] = claimed
		}
	}
	return out, nil
}

func toolAsk(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	if e.chat == "" {
		if _, ok := e.cliSession(ctx); ok {
			return e.cliAsk(ctx, a)
		}
		return nil, errors.New("ask_user works inside a Covey chat or an agent CLI on a device running Covey")
	}
	req := agentchat.AskRequest{Question: argString(a, "question"), Header: argString(a, "header"), Multi: argBool(a, "multi"), Wait: argInt(a, "wait", 45), TrackedRequestID: argInt(a, "tracked_request_id", 0)}
	if opts, ok := a["options"].([]any); ok {
		for _, o := range opts {
			switch v := o.(type) {
			case string:
				req.Options = append(req.Options, agentchat.QOption{Label: v})
			case map[string]any:
				req.Options = append(req.Options, agentchat.QOption{Label: argString(v, "label"), Description: argString(v, "description")})
			}
		}
	}
	var res agentchat.AskResult
	err := e.chatAPI(ctx, http.MethodPost, agentchat.Prefix+"/sessions/"+e.chat+"/ask", req, &res)
	return res, err
}

func toolAskResult(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	if e.chat == "" {
		return nil, errors.New("not in a Covey chat: in a terminal, ask_user answers at once (unattended) or hands the question to your own question tool")
	}
	id := argString(a, "request")
	if id == "" {
		return nil, errors.New("request is required")
	}
	var res agentchat.AskResult
	err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/sessions/"+e.chat+"/ask/"+url.PathEscape(id)+"?wait="+strconv.Itoa(argInt(a, "wait", 45)), nil, &res)
	return res, err
}

func toolNotify(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	msg := argString(a, "message")
	if msg == "" {
		return nil, errors.New("message is required")
	}
	mode := firstNonEmptyString(argString(a, "mode"), "notify")
	dev := argString(a, "device")
	if e.chat != "" && (dev == "" || strings.EqualFold(dev, "operator")) {
		var out map[string]any
		err := e.chatAPI(ctx, http.MethodPost, agentchat.Prefix+"/sessions/"+e.chat+"/operator/ring", map[string]string{"mode": mode, "message": msg}, &out)
		return out, err
	}
	if cli, ok := e.cliSession(ctx); ok && (dev == "" || strings.EqualFold(dev, "operator") || strings.EqualFold(dev, "this")) {
		var out map[string]any
		err := e.chatAPI(ctx, http.MethodPost, agentchat.Prefix+"/cli/"+cli.ID+"/ring", map[string]string{"mode": mode, "message": msg}, &out)
		return out, err
	}
	peer, err := e.device(ctx, dev)
	if err != nil {
		return nil, err
	}
	if peer == "" {
		if e.chat == "" {
			return nil, errors.New("outside a Covey chat, name the device to notify")
		}
		var out map[string]any
		err := e.chatAPI(ctx, http.MethodPost, agentchat.Prefix+"/sessions/"+e.chat+"/operator/ring", map[string]string{"mode": mode, "message": msg}, &out)
		return out, err
	}
	out, err := e.cli(ctx, nil, nil, append(e.routeFlags(), "ring", peer, mode, msg)...)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(out), nil
}

func toolSpeak(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	text := strings.TrimSpace(argString(a, "text"))
	if text == "" {
		return nil, errors.New("text is required")
	}
	return toolNotify(ctx, e, map[string]any{"message": text, "mode": "speak", "device": argString(a, "device")})
}

// routeFlags pass this device's LAN to commands that need one (the app's saved link, else the
// agent's).
func (e *mcpEnv) routeFlags() []string {
	iface, cidr := e.route()
	if iface == "" {
		return nil
	}
	f := []string{"--interface", iface}
	if cidr != "" {
		f = append(f, "--lan-cidr", cidr)
	}
	return f
}

// --- devices ---

func toolDevicesList(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	peers, err := e.store.Peers()
	if err != nil {
		return nil, err
	}
	opDevice := ""
	if e.chat != "" {
		if op, err := e.operator(ctx); err == nil && !op.Here {
			opDevice = op.Device
		}
	}
	this := map[string]any{"os": runtime.GOOS, "covey": protocol.AppVersion, "this": true}
	if e.id != nil {
		this["id"], this["name"] = e.id.ID, e.id.Name
	}
	list := []any{this}
	all := argBool(a, "all")
	tail := tailnetPeers(ctx)
	adbList, haveADB := adbDevices(ctx)
	for _, p := range peers {
		if p.Status != "paired" && !all {
			continue
		}
		d := map[string]any{"id": p.ID, "name": protocol.DeviceDisplayName(p.Name), "status": p.Status}
		if p.Alias != "" {
			d["name"], d["advertised_name"] = p.Alias, protocol.DeviceDisplayName(p.Name)
		}
		if r := e.sshRoutes(p.ID, tail); r != nil {
			d["ssh"] = r
		}
		if p.ID == opDevice {
			d["operating_this_chat"] = true
		}
		var addrs []deviceAddress
		if eps, err := e.store.EndpointRecords(p.ID); err == nil && len(eps) > 0 {
			addrs = peerAddresses(eps, time.Now())
			d["addresses"] = addrs
		}
		if e.store.LastPeerContact(p.ID).OS == "android" {
			if st := adbState(ctx, addrs, adbList, haveADB); st != nil {
				d["adb"] = st
			}
		}
		if links := e.liveLinks(ctx, p.ID); len(links) > 0 {
			short := map[string]string{}
			for svc, l := range links {
				s := l.Label
				if l.Live != "" {
					s += ", " + l.Live
				}
				short[svc] = s + ": " + l.Detail
			}
			d["links"] = short
		}
		list = append(list, d)
	}
	return map[string]any{"devices": list, "hint": "Addresses are newest first (fresh = seen in the last 15 min). ssh.covey always works through Covey (LAN, Tailscale or relay, waking the phone); device_wake and adb_connect reach a sleeping phone; names work as `device` arguments."}, nil
}

func (e *mcpEnv) sshName(peer string) (string, bool) {
	names, err := pairedSSHNames(e.store)
	if err != nil {
		return "", false
	}
	for _, n := range names {
		if n.Peer.ID == peer && n.SSHName != "" {
			return n.SSHName, true
		}
	}
	return "", false
}

func toolDeviceInfo(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	peer, err := e.device(ctx, argString(a, "device"))
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if peer == "" {
		out["device"] = map[string]any{"this": true, "os": runtime.GOOS, "arch": runtime.GOARCH, "covey": protocol.AppVersion}
		if e.id != nil {
			out["id"], out["name"] = e.id.ID, e.id.Name
		}
		if addr, ok := browserhost.Running(ctx, e.state); ok {
			out["browser"] = "Covey's browser is running (CDP " + addr + ")"
		}
		return out, nil
	}
	out["id"], out["name"] = peer, e.peerName(peer)
	cctx, cancel := withTimeout(ctx, 30*time.Second)
	defer cancel()
	var dev protocol.Device
	if err := e.peerCall(cctx, peer, http.MethodGet, "/v1/device", nil, nil, &dev); err != nil {
		out["reachable"] = false
		out["error"] = err.Error()
	} else {
		out["reachable"] = true
		out["features"] = dev.Features
		if dev.Capabilities != nil {
			out["capabilities"] = dev.Capabilities
		}
		if dev.Software != nil {
			out["software"] = dev.Software
		}
		if dev.SSHName != "" {
			out["ssh_name"] = dev.SSHName
		}
		if dev.DesktopUnavailable != "" {
			out["desktop_unavailable"] = dev.DesktopUnavailable
		}
	}
	if links := e.liveLinks(ctx, peer); len(links) > 0 {
		out["links"] = links
	}
	var addrs []deviceAddress
	if eps, err := e.store.EndpointRecords(peer); err == nil && len(eps) > 0 {
		addrs = peerAddresses(eps, time.Now())
		out["addresses"] = addrs
	}
	if r := e.sshRoutes(peer, tailnetPeers(ctx)); r != nil {
		out["ssh"] = r
	}
	if e.store.LastPeerContact(peer).OS == "android" {
		list, have := adbDevices(ctx)
		if st := adbState(ctx, addrs, list, have); st != nil {
			out["adb"] = st
		}
	}
	if token := e.grant(ctx, peer); token != "" {
		var g map[string]any
		if err := e.peerCall(cctx, peer, http.MethodGet, "/v1/operate", map[string]string{opgrant.Header: token}, nil, &g); err == nil {
			out["operator_grant"] = g
		}
	}
	return out, nil
}

// --- browser ---

func (e *mcpEnv) browserFor(ctx context.Context, a map[string]any) (*mcpBrowser, error) {
	dev, err := e.device(ctx, argString(a, "device"))
	if err != nil {
		return nil, err
	}
	cctx, cancel := withTimeout(ctx, 60*time.Second)
	defer cancel()
	return e.browser(cctx, dev, nil)
}

// browserOpts are browser_open's choice of browser, or nil to keep the device's open session.
func browserOpts(a map[string]any) *browserhost.Options {
	_, acc := a["accounts"]
	_, vis := a["visible"]
	if !acc && !vis && argString(a, "browser") == "" && argString(a, "profile") == "" {
		return nil
	}
	o := browserhost.Options{Accounts: argBool(a, "accounts"), Visible: argBool(a, "visible"),
		Browser: argString(a, "browser"), Profile: argString(a, "profile")}
	if o.Browser != "" || o.Profile != "" {
		o.Accounts = true
	}
	return &o
}

// pageFor is the page of the `tab` argument (the active tab when omitted).
func (e *mcpEnv) pageFor(ctx context.Context, a map[string]any) (*cdp.Client, error) {
	b, err := e.browserFor(ctx, a)
	if err != nil {
		return nil, err
	}
	cctx, cancel := withTimeout(ctx, 30*time.Second)
	defer cancel()
	page, _, err := b.cdp.Page(cctx, argString(a, "tab"))
	return page, err
}

func snapshotOf(ctx context.Context, page *cdp.Client, a map[string]any) (any, error) {
	snap, err := page.Snapshot(ctx, argInt(a, "max_text", 0), argInt(a, "max_elements", 0))
	if err != nil {
		return nil, err
	}
	return snap, nil
}

func locatorOf(a map[string]any) cdp.Locator {
	return cdp.Locator{Ref: argInt(a, "ref", 0), Selector: argString(a, "selector"), Text: argString(a, "text")}
}

func toolBrowserOpen(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	raw := argString(a, "url")
	if raw == "" {
		return nil, errors.New("url is required")
	}
	dev, err := e.device(ctx, argString(a, "device"))
	if err != nil {
		return nil, err
	}
	note := ""
	if _, has := a["expose"]; dev != "" && (!has || argBool(a, "expose")) {
		if port, u := localhostPort(raw); port > 0 {
			res, err := e.expose(ctx, dev, port, 0, false)
			if err != nil {
				return nil, fmt.Errorf("%s is a port of this device; exposing it on %s failed: %w", raw, e.peerName(dev), err)
			}
			if p, ok := res["port"].(float64); ok && int(p) != port {
				u.Host = net_JoinHostPort(u.Hostname(), int(p))
				raw = u.String()
			}
			note = fmt.Sprintf("Port %d of this device is exposed on %s as 127.0.0.1:%v.", port, e.peerName(dev), res["port"])
		}
	}
	cctx, cancel := withTimeout(ctx, 60*time.Second)
	defer cancel()
	b, err := e.browser(cctx, dev, browserOpts(a))
	if err != nil {
		return nil, err
	}
	tab := argString(a, "tab")
	if argBool(a, "new_tab") {
		if tab, err = b.cdp.NewTab(cctx, "", argBool(a, "background")); err != nil {
			return nil, err
		}
	}
	page, tab, err := b.cdp.Page(cctx, tab)
	if err != nil {
		return nil, err
	}
	if err := page.Navigate(cctx, raw); err != nil {
		return nil, err
	}
	snap, err := snapshotOf(cctx, page, a)
	if err != nil {
		return nil, err
	}
	return map[string]any{"device": e.peerName(dev), "via": b.via, "tab": tab, "note": note, "page": snap}, nil
}

func net_JoinHostPort(host string, port int) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]:" + strconv.Itoa(port)
	}
	return host + ":" + strconv.Itoa(port)
}

func toolBrowserSnapshot(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	page, err := e.pageFor(ctx, a)
	if err != nil {
		return nil, err
	}
	return snapshotOf(ctx, page, a)
}

func toolBrowserClick(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	page, err := e.pageFor(ctx, a)
	if err != nil {
		return nil, err
	}
	what, err := page.Click(ctx, locatorOf(a))
	if err != nil {
		return nil, err
	}
	// Give a navigation or re-render a moment.
	_ = page.WaitLoaded(ctx, 3*time.Second)
	snap, err := snapshotOf(ctx, page, a)
	if err != nil {
		return nil, err
	}
	return map[string]any{"clicked": what, "page": snap}, nil
}

func toolBrowserType(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	page, err := e.pageFor(ctx, a)
	if err != nil {
		return nil, err
	}
	clear := true
	if _, ok := a["clear"]; ok {
		clear = argBool(a, "clear")
	}
	if err := page.Type(ctx, locatorOf(a), argString(a, "value"), clear, argBool(a, "submit")); err != nil {
		return nil, err
	}
	if argBool(a, "submit") {
		_ = page.WaitLoaded(ctx, 5*time.Second)
		return snapshotOf(ctx, page, a)
	}
	return "typed", nil
}

func toolBrowserKey(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	page, err := e.pageFor(ctx, a)
	if err != nil {
		return nil, err
	}
	if err := page.Key(ctx, argString(a, "key")); err != nil {
		return nil, err
	}
	return "pressed " + argString(a, "key"), nil
}

func toolBrowserEval(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	page, err := e.pageFor(ctx, a)
	if err != nil {
		return nil, err
	}
	v, err := page.Eval(ctx, argString(a, "expression"))
	if err != nil {
		return nil, err
	}
	if len(v) > 200<<10 {
		return string(v[:200<<10]) + "…(truncated)", nil
	}
	return string(v), nil
}

func toolBrowserScreenshot(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	page, err := e.pageFor(ctx, a)
	if err != nil {
		return nil, err
	}
	png, err := page.Screenshot(ctx, argBool(a, "full"))
	if err != nil {
		return nil, err
	}
	return mcpImage{PNG: png}, nil
}

func toolBrowserConsole(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	page, err := e.pageFor(ctx, a)
	if err != nil {
		return nil, err
	}
	return page.Console(argInt(a, "lines", 50), argBool(a, "clear")), nil
}

func toolBrowserBack(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	page, err := e.pageFor(ctx, a)
	if err != nil {
		return nil, err
	}
	if err := page.Back(ctx); err != nil {
		return nil, err
	}
	return snapshotOf(ctx, page, a)
}

func toolBrowserWait(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	page, err := e.pageFor(ctx, a)
	if err != nil {
		return nil, err
	}
	t := argInt(a, "timeout", 15)
	if t < 1 || t > 50 {
		t = 50
	}
	if err := page.WaitFor(ctx, argString(a, "text"), argString(a, "selector"), time.Duration(t)*time.Second); err != nil {
		return nil, err
	}
	return snapshotOf(ctx, page, a)
}

func toolBrowserTabs(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	b, err := e.browserFor(ctx, a)
	if err != nil {
		return nil, err
	}
	return b.cdp.Tabs(ctx)
}

func toolBrowserTabNew(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	b, err := e.browserFor(ctx, a)
	if err != nil {
		return nil, err
	}
	cctx, cancel := withTimeout(ctx, 60*time.Second)
	defer cancel()
	raw := argString(a, "url")
	if b.device != "" && raw != "" {
		if port, u := localhostPort(raw); port > 0 {
			if res, err := e.expose(cctx, b.device, port, 0, false); err == nil {
				if p, ok := res["port"].(float64); ok && int(p) != port {
					u.Host = net_JoinHostPort(u.Hostname(), int(p))
					raw = u.String()
				}
			}
		}
	}
	id, err := b.cdp.NewTab(cctx, raw, argBool(a, "background"))
	if err != nil {
		return nil, err
	}
	out := map[string]any{"tab": id}
	if raw != "" {
		if page, _, err := b.cdp.Page(cctx, id); err == nil {
			_ = page.WaitLoaded(cctx, 10*time.Second)
			if snap, err := snapshotOf(cctx, page, a); err == nil {
				out["page"] = snap
			}
		}
	}
	return out, nil
}

func toolBrowserTabSelect(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	tab := argString(a, "tab")
	if tab == "" {
		return nil, errors.New("tab is required (browser action=tabs lists them)")
	}
	b, err := e.browserFor(ctx, a)
	if err != nil {
		return nil, err
	}
	if err := b.cdp.Activate(ctx, tab); err != nil {
		return nil, err
	}
	return b.cdp.Tabs(ctx)
}

func toolBrowserTabClose(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	tab := argString(a, "tab")
	if tab == "" {
		return nil, errors.New("tab is required (browser action=tabs lists them)")
	}
	b, err := e.browserFor(ctx, a)
	if err != nil {
		return nil, err
	}
	if err := b.cdp.CloseTab(ctx, tab); err != nil {
		return nil, err
	}
	return b.cdp.Tabs(ctx)
}

func toolBrowserLayout(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	b, err := e.browserFor(ctx, a)
	if err != nil {
		return nil, err
	}
	l := cdp.Layout{Mode: argString(a, "mode"), Tabs: argStrings(a, "tabs"), Pane: argString(a, "pane")}
	if r, ok := a["ratio"].(float64); ok {
		l.Ratio = r
	}
	return b.cdp.SetLayout(ctx, l)
}

func toolBrowserResize(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	page, err := e.pageFor(ctx, a)
	if err != nil {
		return nil, err
	}
	scale := 0.0
	if v, ok := a["scale"].(float64); ok {
		scale = v
	}
	w, h := argInt(a, "width", 0), argInt(a, "height", 0)
	if err := page.Resize(ctx, w, h, scale, argBool(a, "mobile")); err != nil {
		return nil, err
	}
	if w <= 0 {
		return "the page uses the browser's own size again", nil
	}
	return fmt.Sprintf("viewport %dx%d CSS px", w, h), nil
}

func toolBrowserClose(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	dev, err := e.device(ctx, argString(a, "device"))
	if err != nil {
		return nil, err
	}
	note, err := e.closeBrowser(ctx, dev, argBool(a, "stop"))
	if err != nil {
		return nil, err
	}
	return strings.TrimSpace("closed. " + note), nil
}

func toolBrowserProfiles(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	dev, err := e.device(ctx, argString(a, "device"))
	if err != nil {
		return nil, err
	}
	if dev == "" {
		return browserhost.Profiles(), nil
	}
	cctx, cancel := withTimeout(ctx, 30*time.Second)
	defer cancel()
	if token := e.grant(ctx, dev); token != "" {
		var g map[string]any
		if err := e.peerCall(cctx, dev, http.MethodGet, "/v1/operate", map[string]string{opgrant.Header: token}, nil, &g); err == nil {
			if p, ok := g["browser_profiles"]; ok {
				return p, nil
			}
		}
	}
	sc, err := e.sshClient(cctx, dev)
	if err != nil {
		return nil, fmt.Errorf("%s does not let this chat see its signed-in profiles (no Signed-in browser grant, and agent SSH: %v)", e.peerName(dev), err)
	}
	defer sc.Close()
	out, err := sshOutput(cctx, sc, "covey browser-profiles")
	var list any
	if err != nil || json.Unmarshal([]byte(lastLine(out)), &list) != nil {
		return nil, fmt.Errorf("%s: %s", e.peerName(dev), lastLine(out))
	}
	return list, nil
}

func toolBrowserCookiesSync(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	dev, err := e.device(ctx, argString(a, "device"))
	if err != nil {
		return nil, err
	}
	e.browsers.mu.Lock()
	b := e.browsers.open[dev]
	e.browsers.mu.Unlock()
	if b == nil {
		b = &mcpBrowser{device: dev}
	}
	return e.syncFirefox(ctx, dev, b), nil
}

// --- ports ---

func portArg(a map[string]any, k string) (int, error) {
	p := argInt(a, k, 0)
	if p < 1 || p > 65535 {
		return 0, fmt.Errorf("%s must be 1–65535", k)
	}
	return p, nil
}

func toolPortExpose(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	port, err := portArg(a, "port")
	if err != nil {
		return nil, err
	}
	dev, err := e.device(ctx, argString(a, "device"))
	if err != nil {
		return nil, err
	}
	if dev == "" {
		return nil, errors.New("the device is this one: the port is already on its localhost")
	}
	res, err := e.expose(ctx, dev, port, argInt(a, "remote_port", 0), false)
	if err != nil {
		return nil, err
	}
	res["url"] = fmt.Sprintf("http://127.0.0.1:%v/ on %s", res["port"], e.peerName(dev))
	return res, nil
}

func toolPortForward(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	port, err := portArg(a, "port")
	if err != nil {
		return nil, err
	}
	dev, err := e.device(ctx, argString(a, "device"))
	if err != nil {
		return nil, err
	}
	return e.forward(ctx, dev, port, argInt(a, "local_port", 0))
}

func toolPortsList(ctx context.Context, e *mcpEnv, _ map[string]any) (any, error) {
	e.ports.mu.Lock()
	fw := append([]*mcpForward(nil), e.ports.list...)
	e.ports.mu.Unlock()
	out := map[string]any{"forwarded_here": fw}
	if e.chat != "" {
		if op, err := e.operator(ctx); err == nil && !op.Here && op.Device != "" {
			if token := e.grant(ctx, op.Device); token != "" {
				var g struct {
					Exposed any `json:"exposed"`
				}
				if err := e.peerCall(ctx, op.Device, http.MethodGet, "/v1/operate", map[string]string{opgrant.Header: token}, nil, &g); err == nil {
					out["exposed_on_"+e.peerName(op.Device)] = g.Exposed
				}
			}
		}
	}
	return out, nil
}

func toolPortClose(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	out := map[string]any{}
	all := argBool(a, "all")
	if lp := argInt(a, "local_port", 0); lp > 0 || all {
		out["forwards_closed"] = e.unforward("*", lp)
	}
	if xp := argInt(a, "exposed_port", 0); xp > 0 || all {
		dev, err := e.device(ctx, argString(a, "device"))
		if err != nil {
			return nil, err
		}
		if dev != "" {
			res, err := e.expose(ctx, dev, 0, xp, true)
			if err != nil {
				return nil, err
			}
			out["exposed_closed"] = res
		}
	}
	if len(out) == 0 {
		return nil, errors.New("name local_port, exposed_port or all")
	}
	return out, nil
}

// --- files ---

func (e *mcpEnv) remote(ctx context.Context, a map[string]any) (string, error) {
	dev, err := e.device(ctx, argString(a, "device"))
	if err != nil {
		return "", err
	}
	if dev == "" {
		return "", errors.New("that is this device: use your own file tools here")
	}
	return dev, nil
}

func toolFilesRoots(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	dev, err := e.remote(ctx, a)
	if err != nil {
		return nil, err
	}
	var roots any
	err = e.peerCall(ctx, dev, http.MethodGet, "/v1/files/roots", nil, nil, &roots)
	return roots, err
}

func toolFilesList(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	dev, err := e.remote(ctx, a)
	if err != nil {
		return nil, err
	}
	q := url.Values{"root": {argString(a, "root")}, "path": {firstNonEmptyString(argString(a, "path"), ".")}}
	if p := argString(a, "page"); p != "" {
		q.Set("page", p)
	}
	op := "list"
	if argBool(a, "stat") {
		op = "stat"
	}
	var v any
	err = e.peerCall(ctx, dev, http.MethodGet, "/v1/files/"+op+"?"+q.Encode(), nil, nil, &v)
	return v, err
}

func toolFilesSend(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	dev, err := e.remote(ctx, a)
	if err != nil {
		return nil, err
	}
	paths := argStrings(a, "paths")
	if len(paths) == 0 {
		return nil, errors.New("paths is required")
	}
	var results []any
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			return nil, fmt.Errorf("%s: use an absolute path", p)
		}
		st, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		cmd := "send-file"
		if st.IsDir() {
			cmd = "send-folder"
		}
		out, err := e.cli(ctx, nil, nil, append(e.routeFlags(), cmd, dev, p)...)
		if err != nil {
			return nil, fmt.Errorf("%s (Covey sends files over the LAN for now: both devices must share a network): %w", p, err)
		}
		results = append(results, json.RawMessage(out))
	}
	return results, nil
}

func toolFilesPull(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	dev, err := e.remote(ctx, a)
	if err != nil {
		return nil, err
	}
	dest := argString(a, "dest")
	if !filepath.IsAbs(dest) {
		return nil, errors.New("dest must be an absolute path")
	}
	if _, err := os.Lstat(dest); err == nil {
		return nil, errors.New("dest exists; Covey never overwrites")
	}
	out, err := e.cli(ctx, nil, nil, append(e.routeFlags(), "pull", dev, argString(a, "root"), argString(a, "path"), dest)...)
	if err != nil {
		return nil, fmt.Errorf("%w (pulls run over the LAN for now: both devices must share a network)", err)
	}
	return json.RawMessage(out), nil
}

// --- commands ---

func toolRunCommand(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	dev, err := e.remote(ctx, a)
	if err != nil {
		return nil, err
	}
	cmd := argString(a, "command")
	if cmd == "" {
		return nil, errors.New("command is required")
	}
	t := argInt(a, "timeout", 120)
	if t < 1 || t > 600 {
		t = 600
	}
	cctx, cancel := withTimeout(ctx, time.Duration(t)*time.Second)
	defer cancel()
	body, _ := json.Marshal(agentSSHRunRequest{PeerID: dev, Command: cmd})
	out, err := e.cli(cctx, body, nil, append(e.routeFlags(), "agent-ssh-run", "-")...)
	if err != nil {
		if cctx.Err() != nil {
			return nil, fmt.Errorf("timed out after %ds", t)
		}
		return nil, err
	}
	return json.RawMessage(out), nil
}

func toolDev(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	args := argStrings(a, "args")
	if len(args) == 0 {
		return nil, errors.New("args is required, e.g. [\"tree\"]")
	}
	if args[0] == "mode" {
		return nil, errors.New("Developer Mode is switched by the owner (Settings → Diagnostics → Developer mode)")
	}
	req, _, err := parseDevRequest(args, strings.NewReader(""))
	if err != nil {
		return nil, err
	}
	dev, err := e.device(ctx, argString(a, "device"))
	if err != nil {
		return nil, err
	}
	cctx, cancel := withTimeout(ctx, 90*time.Second)
	defer cancel()
	var raw json.RawMessage
	if dev == "" {
		raw, err = devmode.Handle(cctx, e.state, req)
	} else {
		peerEndpoint = agentEndpoint(e.state)
		raw, err = peerDeveloperWith(cctx, newPeerDialer(e.store, e.id, e.state, e.route, "", ""), dev, req, e.grant(ctx, dev))
	}
	if err != nil {
		return nil, err
	}
	if req.Op() == "screenshot" {
		var shot struct {
			PNG           string `json:"png"`
			Width, Height int
		}
		if json.Unmarshal(raw, &shot) == nil && shot.PNG != "" {
			png, err := base64.StdEncoding.DecodeString(shot.PNG)
			if err == nil {
				return mcpImage{PNG: png, Note: fmt.Sprintf("%dx%d", shot.Width, shot.Height)}, nil
			}
		}
	}
	return raw, nil
}

// cliDenied are commands an agent may not run through covey_cli: they change who this device
// is or which devices it trusts, start servers, or restore and remove state.
var cliDenied = map[string]bool{
	"agent": true, "mcp": true, "init": true, "identity": true, "migrate": true, "app-backup": true, "export": true,
	"invite": true, "pair": true, "approve": true, "revoke": true, "remove": true, "rename-peer": true,
	"ssh-uninstall": true, "ssh-uninstall-host": true, "ssh-bootstrap": true, "firewall": true, "introduce": true,
	"shell-user": true, "secret": true, "hub": true, "ai": true, "agent-terminal": true, "sync-worker": true,
	"wifi-join": true, "link-host": true, "hotspot-stop": true, "link-stop": true, "wifi-restore": true,
}

func toolCoveyCLI(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	args := argStrings(a, "args")
	if len(args) == 0 {
		return nil, errors.New("args is required")
	}
	if strings.HasPrefix(args[0], "-") {
		return nil, errors.New("start with the command; global flags are set by Covey")
	}
	if cliDenied[args[0]] {
		return nil, fmt.Errorf("`covey %s` is not available to agents; ask the owner to run it", args[0])
	}
	var stdin []byte
	if s, ok := a["stdin"].(string); ok {
		stdin = []byte(s)
	}
	cctx, cancel := withTimeout(ctx, 5*time.Minute)
	defer cancel()
	out, err := e.cli(cctx, stdin, nil, args...)
	if err != nil {
		return nil, err
	}
	if len(out) > 256<<10 {
		out = append(out[:256<<10], []byte("\n…(truncated)")...)
	}
	return string(out), nil
}

// --- hub ---

func toolHubOverview(ctx context.Context, e *mcpEnv, _ map[string]any) (any, error) {
	var hub map[string]any
	if err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/hub", nil, &hub); err != nil {
		return nil, err
	}
	delete(hub, "store")
	return hub, nil
}

func toolHubRead(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	var f map[string]any
	err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/hub/file?path="+url.QueryEscape(argString(a, "path")), nil, &f)
	if err != nil {
		return nil, err
	}
	if t, ok := f["text"].(string); ok {
		head := fmt.Sprintf("%s", f["path"])
		if tr, _ := f["truncated"].(bool); tr {
			head += " (truncated)"
		}
		return head + "\n\n" + t, nil
	}
	return f, nil
}

func toolHubWrite(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	req := agentchat.HubWriteRequest{Path: argString(a, "path"), Append: argBool(a, "append"), Create: argBool(a, "create")}
	if s, ok := a["content"].(string); ok {
		req.Content = s
	}
	var out map[string]any
	err := e.chatAPI(ctx, http.MethodPost, agentchat.Prefix+"/hub/file", req, &out)
	return out, err
}

// hubFile finds a hub file by name in a section of the overview.
func (e *mcpEnv) hubFile(ctx context.Context, section, name string) (string, error) {
	var hub agentchat.Hub
	if err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/hub", nil, &hub); err != nil {
		return "", err
	}
	var files []agentchat.HubFile
	switch section {
	case "memories":
		files = hub.Memories
	default:
		files = hub.Guides
	}
	for _, f := range files {
		if strings.EqualFold(f.Name, name) || strings.EqualFold(filepath.Base(f.Path), name) {
			return f.Path, nil
		}
	}
	return "", fmt.Errorf("the hub has no %s (Covey → Agents → Hub)", name)
}

func toolMemoryAdd(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	text := strings.Join(strings.Fields(argString(a, "text")), " ")
	if text == "" {
		return nil, errors.New("text is required")
	}
	path, err := e.hubFile(ctx, "memories", "MEMORIES.md")
	if err != nil {
		return nil, err
	}
	if cur, err := e.hubText(ctx, path); err == nil {
		want := normalizeMemoryBody(text)
		for _, l := range strings.Split(cur, "\n") {
			if normalizeMemoryBody(l) == want {
				res := map[string]any{"already_present": true, "file": path, "line": strings.TrimSpace(l)}
				if len(cur) > memoriesBudget {
					res["warning"] = fmt.Sprintf("MEMORIES.md is %d bytes (budget %d): condense or remove superseded entries.", len(cur), memoriesBudget)
				}
				return res, nil
			}
		}
	}
	line := "- " + time.Now().UTC().Format("2006-01-02") + ": " + text
	var out agentchat.HubFile
	if err := e.chatAPI(ctx, http.MethodPost, agentchat.Prefix+"/hub/file", agentchat.HubWriteRequest{Path: path, Content: line, Append: true}, &out); err != nil {
		return nil, err
	}
	res := map[string]any{"added": line, "file": path}
	if out.Size > memoriesBudget {
		res["warning"] = fmt.Sprintf("MEMORIES.md is now %d bytes (budget %d): condense or remove superseded entries.", out.Size, memoriesBudget)
	}
	return res, nil
}

// normalizeMemoryBody strips a leading bullet and YYYY-MM-DD date prefix so memory_add can
// spot duplicate facts regardless of the day they were added.
func normalizeMemoryBody(line string) string {
	s := strings.TrimSpace(line)
	if strings.HasPrefix(s, "- ") || strings.HasPrefix(s, "* ") {
		s = strings.TrimSpace(s[2:])
	}
	if len(s) >= 12 && s[4] == '-' && s[7] == '-' && s[10] == ':' {
		s = strings.TrimSpace(s[11:])
	}
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func toolToolInstalled(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	path, err := e.hubFile(ctx, "guides", "tools-installed.md")
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cell := func(k string) string {
		v := strings.ReplaceAll(strings.Join(strings.Fields(argString(a, k)), " "), "|", "\\|")
		if v == "" {
			return "—"
		}
		return v
	}
	row := "| " + time.Now().UTC().Format("2006-01-02T15:04Z") + " | " + cell("tool") + " | " + cell("version") + " | " + cell("how") + " | " + cell("purpose") + " | " + cell("agents") + " |"
	lines := strings.Split(string(b), "\n")
	at := -1
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "|---") {
			at = i + 1
			break
		}
	}
	var text string
	if at < 0 {
		text = strings.TrimRight(string(b), "\n") + "\n\n| Added (UTC) | Tool | Version | Installed with | Purpose | Agents / configs |\n|---|---|---|---|---|---|\n" + row + "\n"
	} else {
		lines = append(lines[:at], append([]string{row}, lines[at:]...)...)
		text = strings.Join(lines, "\n")
	}
	var out map[string]any
	if err := e.chatAPI(ctx, http.MethodPost, agentchat.Prefix+"/hub/file", agentchat.HubWriteRequest{Path: path, Content: text}, &out); err != nil {
		return nil, err
	}
	return map[string]any{"added": row, "file": path}, nil
}

func toolMCPServers(ctx context.Context, e *mcpEnv, _ map[string]any) (any, error) {
	var v json.RawMessage
	err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/hub/mcp", nil, &v)
	return v, err
}

func toolCLITools(ctx context.Context, e *mcpEnv, _ map[string]any) (any, error) {
	var v json.RawMessage
	err := e.chatAPI(ctx, http.MethodGet, toolupdate.Prefix, nil, &v)
	return v, err
}

// liveLinks reads a peer's recorded links and checks the closed ones against this device's
// current LAN, so a link to an address on an old network, or one that no longer answers,
// is reported as such instead of "LAN direct".
func (e *mcpEnv) liveLinks(ctx context.Context, peer string) map[string]peerlink.Link {
	links, err := peerlink.Read(e.state, peer, time.Now())
	if err != nil || len(links) == 0 {
		return nil
	}
	var lan netip.Prefix
	if e.route != nil {
		if _, cidr := e.route(); cidr != "" {
			if p, err := netip.ParsePrefix(cidr); err == nil && !p.Addr().IsLoopback() {
				lan = p.Masked()
			}
		}
	}
	return peerlink.Verify(ctx, links, lan, peerlink.TCPProbe)
}

// stuckHint is what an agent that repeats a failure is asked to do.
const stuckHint = "The same failure has come back several times. Retrying the same way will not fix it: find the root cause or change the approach; if you cannot, stop and tell the owner what blocks you."

func toolStuckReport(ctx context.Context, e *mcpEnv, _ map[string]any) (any, error) {
	path := agentchat.Prefix + "/stuck"
	if cli, ok := e.cliSession(ctx); ok && cli.NativeID != "" {
		path += "?" + url.Values{"agent": {cli.Provider}, "session": {cli.NativeID}}.Encode()
	}
	var rep agentchat.StuckReport
	if err := e.chatAPI(ctx, http.MethodGet, path, nil, &rep); err != nil {
		return nil, err
	}
	if len(rep.Recent) > 10 {
		rep.Recent = rep.Recent[:10]
	}
	out := map[string]any{"after": rep.After, "models": rep.Models, "recent": rep.Recent}
	if rep.Session != nil {
		out["this_chat"] = rep.Session
	} else if info, err := e.chatInfo(ctx); err == nil && info.Stuck != nil {
		out["this_chat"] = info.Stuck
	}
	return out, nil
}
