//go:build !slim || agents || mcp

// Uses named Agent Hub credentials from MCP without returning their values.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"covey/internal/agentchat"
	"covey/internal/hubstore"
)

var credentialEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// credentialRow is one row of guides/credentials.md's index: a Hub name or prefix and what it is for.
type credentialRow struct {
	Key    string
	Grants string
	UsedBy string
}

var backticked = regexp.MustCompile("`([^`]+)`")

// credentialIndex reads the rows of credentials.md's index table (under a heading that names
// the index) whose first cell names Hub entries or prefixes in backticks; paths under ~ are not
// Hub names.
func credentialIndex(text string) []credentialRow {
	var rows []credentialRow
	hasIndex := strings.Contains(strings.ToLower(text), "index\n")
	inIndex := !hasIndex
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			inIndex = !hasIndex || strings.Contains(strings.ToLower(line), "index")
			continue
		}
		if !inIndex || !strings.HasPrefix(line, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) < 2 {
			continue
		}
		grants, usedBy := strings.TrimSpace(cells[1]), ""
		if len(cells) > 2 {
			usedBy = strings.TrimSpace(cells[2])
		}
		for _, m := range backticked.FindAllStringSubmatch(cells[0], -1) {
			k := m[1]
			if strings.HasPrefix(k, "~") || strings.HasPrefix(k, "/") || strings.HasPrefix(k, ".") || strings.ContainsAny(k, " :") {
				continue
			}
			rows = append(rows, credentialRow{Key: k, Grants: grants, UsedBy: usedBy})
		}
	}
	return rows
}

// rowFor finds the index row for a Hub name: an exact name, else the longest prefix ending in /.
func rowFor(rows []credentialRow, name string) *credentialRow {
	var best *credentialRow
	for i := range rows {
		k := rows[i].Key
		if k == name {
			return &rows[i]
		}
		if strings.HasSuffix(k, "/") && strings.HasPrefix(name, k) && (best == nil || len(k) > len(best.Key)) {
			best = &rows[i]
		}
	}
	return best
}

type credentialInfo struct {
	Name     string `json:"name"`
	Kind     string `json:"kind,omitempty"`
	Scope    string `json:"scope,omitempty"` // the credentials.md row (see scopes)
	Rotating bool   `json:"rotating,omitempty"`
}

// credentialsGuide reads guides/credentials.md through the hub.
func (e *mcpEnv) credentialsGuide(ctx context.Context) []credentialRow {
	hub, _ := e.hubOverview(ctx)
	for _, g := range hub.Guides {
		if g.Name == "credentials.md" {
			if text, err := e.hubText(ctx, g.Path); err == nil {
				return credentialIndex(text)
			}
		}
	}
	return nil
}

// credentialDrift lists Hub names no index row covers and index rows that match no Hub entry.
func credentialDrift(rows []credentialRow, entries []hubstore.Entry) (unindexed, stale []string) {
	used := map[string]bool{}
	for _, en := range entries {
		if strings.HasPrefix(en.Name, "legacy-backups/") {
			continue
		}
		if r := rowFor(rows, en.Name); r != nil {
			used[r.Key] = true
		} else {
			unindexed = append(unindexed, en.Name)
		}
	}
	for _, r := range rows {
		if !used[r.Key] && !strings.HasPrefix(r.Key, "legacy-backups/") {
			stale = append(stale, r.Key)
		}
	}
	return unindexed, stale
}

func toolCredentialNames(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	var out struct {
		Entries []hubstore.Entry `json:"entries"`
		Leases  []hubstore.Lease `json:"leases"`
	}
	if err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/hub/secrets", nil, &out); err != nil {
		return nil, err
	}
	rows := e.credentialsGuide(ctx)
	q := strings.ToLower(argString(a, "query"))
	var list []credentialInfo
	scopes := map[string]map[string]string{}
	for _, en := range out.Entries {
		info := credentialInfo{Name: en.Name, Kind: en.Kind, Rotating: en.Rotating}
		r := rowFor(rows, en.Name)
		hay := en.Name
		if r != nil {
			hay += " " + r.Grants + " " + r.UsedBy
		}
		if q != "" && !strings.Contains(strings.ToLower(hay), q) {
			continue
		}
		if r != nil {
			info.Scope = r.Key
			scopes[r.Key] = map[string]string{"grants": clipText(r.Grants, 240), "used_by": clipText(r.UsedBy, 240)}
		}
		list = append(list, info)
	}
	res := map[string]any{"credentials": list, "scopes": scopes, "count": len(list), "state": e.credentialState(ctx)}
	if len(out.Leases) > 0 {
		res["leases"] = out.Leases
	}
	if unindexed, stale := credentialDrift(rows, out.Entries); len(unindexed) > 0 || len(stale) > 0 {
		res["index_drift"] = map[string]any{"not_in_credentials_md": unindexed, "not_in_hub": stale}
	}
	return res, nil
}

func toolCredentialCheck(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	names := argStrings(a, "names")
	if len(names) == 0 {
		return nil, errors.New("names is required")
	}
	var out struct {
		Entries []hubstore.Entry `json:"entries"`
	}
	if err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/hub/secrets", nil, &out); err != nil {
		return nil, err
	}
	state := e.credentialState(ctx)
	unlocked, _ := state["unlocked"].(bool)
	hasStore, _ := state["store"].(bool)
	var missing, found []string
	has := func(n string) bool {
		return slices.ContainsFunc(out.Entries, func(en hubstore.Entry) bool {
			return en.Name == n || strings.HasSuffix(n, "/") && strings.HasPrefix(en.Name, n)
		})
	}
	for _, n := range names {
		if has(n) {
			found = append(found, n)
		} else {
			missing = append(missing, n)
		}
	}
	// wait: ask the owner to enter what is missing, one after another, then once for the PIN.
	wait := min(max(argInt(a, "wait", 0), 0), 55)
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	askPath := agentchat.Prefix + "/sessions/" + url.PathEscape(e.chat) + "/secret-wait"
	asked := "" // the missing one whose prompt is open now
	for hasStore && e.chat != "" && wait > 0 {
		at := slices.IndexFunc(missing, hubstore.ValidName)
		if at < 0 {
			break
		}
		name := missing[at]
		left := int((time.Until(deadline) + time.Second - 1) / time.Second)
		if left < 1 {
			break
		}
		var wr agentchat.SecretWaitResult
		asked = name
		if err := e.chatAPI(ctx, http.MethodPost, askPath, map[string]any{"name": name, "add": true, "wait": left}, &wr); err != nil {
			break
		}
		asked = ""
		missing = slices.Delete(missing, at, at+1)
		found = append(found, name)
	}
	var waitOutcome *agentchat.SecretWaitResult
	var waitErr error
	if left := max(int(time.Until(deadline).Seconds()), 1); asked == "" && !unlocked && wait > 0 && e.chat != "" && len(found) > 0 {
		req := map[string]any{"name": strings.Join(found, ", "), "wait": left}
		var wr agentchat.SecretWaitResult
		waitErr = e.chatAPI(ctx, http.MethodPost, askPath, req, &wr)
		if waitErr == nil {
			unlocked = true
			if wr.Status == "" {
				wr.Status = "unlocked"
			}
			state = e.credentialState(ctx)
		} else if wr.Status == "" {
			wr.Status = "error"
			wr.Message = waitErr.Error()
		}
		waitOutcome = &wr
	}
	res := map[string]any{"found": found, "unlocked": unlocked, "ready": len(missing) == 0 && unlocked}
	if unlocked {
		if scope, ok := state["unlock_scope"].(string); ok && scope != "" {
			res["unlock_scope"] = scope
		}
		if until, ok := state["unlock_until"].(string); ok && until != "" {
			res["unlock_until"] = until
		}
		if untilUTC, ok := state["unlock_until_utc"].(string); ok && untilUTC != "" {
			res["unlock_until_utc"] = untilUTC
		}
	}
	if waitOutcome != nil {
		res["wait_outcome"] = waitOutcome.Status
		res["prompt_shown"] = waitOutcome.PromptShown
		if waitOutcome.PromptDevice != "" {
			res["prompt_device"] = waitOutcome.PromptDevice
		}
		if waitOutcome.WaitedSec > 0 {
			res["waited_sec"] = waitOutcome.WaitedSec
		}
		if waitOutcome.Pending {
			res["prompt_pending"] = true
		}
		if waitOutcome.Message != "" {
			res["wait_message"] = waitOutcome.Message
		}
	}
	if len(missing) > 0 {
		res["missing"] = missing
		switch {
		case !hasStore:
			res["missing_hint"] = "This device has no credential store yet: the owner sets one up with a PIN in Covey (Agents → Agent Hub → Credentials)."
		case asked != "":
			res["missing_hint"] = "The owner was asked for " + asked + " and has not entered it yet. The prompt stays open in the chat: call credential_check again with wait, or end your turn and Covey messages this chat once it is saved."
		case e.chat != "":
			res["missing_hint"] = "Not in the Agent Hub, which is not the same as locked: call credential_check again with wait (up to 55 s) and the owner gets a secure field for it in this chat. Never ask for the value in the chat. A file already on this device: credential_store_file (mcp server=covey)."
		default:
			res["missing_hint"] = "Not in the Agent Hub, which is not the same as locked: the owner adds it in Covey (Agents → Agent Hub → Credentials → +) or types it into `covey secret put NAME` in a terminal. Never ask for the value here. A file already on this device: credential_store_file (mcp server=covey)."
		}
	}
	if !unlocked && hasStore && len(found) > 0 {
		if e.chat != "" {
			if waitOutcome != nil && waitOutcome.Pending {
				res["unlock"] = "The PIN prompt stays open in Covey. You can keep waiting with credential_check(wait=55), or end your turn and Covey will message this chat once the owner unlocks."
			} else {
				res["unlock"] = "The owner must unlock the Agent Hub for this chat: call credential_check again with wait (up to 55 s) to ask them on their device, and repeat while they answer, before starting the job."
			}
		} else {
			res["unlock"] = "The owner must unlock credentials for this terminal in `covey agents` (or the Agent Hub in Covey) before credential_run works."
		}
	}
	return res, nil
}

func toolCredentialRun(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	name, variable, argv := argString(a, "name"), argString(a, "variable"), argStrings(a, "argv")
	if !hubstore.ValidName(name) || len(argv) == 0 || variable != "" && !credentialEnvName.MatchString(variable) {
		return nil, errors.New("credential name, argv and a valid environment variable are required")
	}
	wait := min(max(argInt(a, "wait", 45), 0), 55)
	q := url.Values{"name": {name}, "chat": {e.secretChat(ctx)}, "wait": {strconv.Itoa(wait)}}
	var secret agentchat.SecretValue
	if err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/hub/secrets/item?"+q.Encode(), nil, &secret); err != nil {
		if strings.Contains(err.Error(), hubstore.ErrNotFound.Error()) {
			return nil, fmt.Errorf("%w: %s is not in the Agent Hub. credential_check with wait asks the owner for it", err, name)
		}
		if e.chat == "" && errors.Is(err, hubstore.ErrLocked) || e.chat == "" && strings.Contains(err.Error(), "locked") {
			return nil, errors.New("credentials are locked for this terminal: start the agent with `covey agents` and unlock them there, or unlock the Agent Hub in Covey")
		}
		return nil, err
	}
	var env []string
	if variable == "" && secret.Entry.Kind == hubstore.KindEnv {
		env = parseEnvFile(secret.Value)
	} else if variable != "" && !strings.ContainsRune(string(secret.Value), 0) {
		env = []string{variable + "=" + string(secret.Value)}
	}
	if len(env) == 0 {
		return nil, errors.New("choose an environment variable for a text credential or use an Env file entry")
	}
	child, cancel := context.WithTimeout(ctx, time.Duration(min(max(argInt(a, "timeout", 120), 1), 600))*time.Second)
	defer cancel()
	cmd := exec.CommandContext(child, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Run(); err != nil {
		if child.Err() != nil {
			return nil, child.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return map[string]int{"exit_code": exit.ExitCode()}, nil
		}
		return nil, err
	}
	return map[string]int{"exit_code": 0}, nil
}

func toolCredentialStoreFile(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	name, filename := argString(a, "name"), argString(a, "file")
	if !hubstore.ValidName(name) || !filepath.IsAbs(filename) {
		return nil, errors.New("a credential name and absolute file path are required")
	}
	info, err := os.Stat(filename)
	if err != nil || !info.Mode().IsRegular() || info.Size() > hubstore.MaxValue {
		return nil, errors.New("the source must be a regular credential file within the size limit")
	}
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, hubstore.MaxValue+1))
	if err != nil {
		return nil, err
	}
	if len(data) > hubstore.MaxValue {
		return nil, hubstore.ErrTooBig
	}
	entry := hubstore.Guess(name)
	if kind := argString(a, "kind"); kind != "" {
		entry.Kind = kind
	}
	entry.Rotating = entry.Rotating || argBool(a, "rotating")
	var out hubstore.Entry
	err = e.chatAPI(ctx, http.MethodPost, agentchat.Prefix+"/hub/secrets/item",
		agentchat.SecretWrite{Entry: entry, Value: data, Chat: e.secretChat(ctx)}, &out)
	return out, err
}
