// Asks a sign-in's own agent which models it offers, without a chat and without using its limits: two profiles of one agent may offer different models (a free and a paid plan), so each has a list of its own. The app asks for the picked profile at once; the others are read once a day while someone uses Covey.
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	modelListWait = 45 * time.Second
	// modelListLook is how often the lists are checked at most, and how long a profile that did
	// not answer is left alone.
	modelListLook = 10 * time.Minute
)

// modelListFresh is how long a list counts as current. A changed CLI makes it old at once.
var modelListFresh = 24 * time.Hour

// fresh reports whether k is the sign-in's own current list. stamp is the installed CLI's.
func (k KnownModels) fresh(stamp string) bool {
	return len(k.Models) > 0 && k.Read > 0 && time.Since(time.UnixMilli(k.Read)) < modelListFresh && k.Stamp == stamp
}

// ModelsOf returns a sign-in's models, asking its agent when the list is missing or old. When the
// agent does not answer, an earlier list of the same sign-in is returned.
func (m *Manager) ModelsOf(ctx context.Context, provider, account string) (KnownModels, error) {
	if err := m.denyProviderRun(); err != nil {
		return KnownModels{}, err
	}
	p, err := m.provider(provider)
	if err != nil {
		return KnownModels{}, err
	}
	key, stamp := knownKey(provider, account), m.binaryStamp(p)
	for {
		if k := m.Known()[key]; k.fresh(stamp) {
			return k, nil
		}
		m.modelMu.Lock()
		wait := m.modelFlight[key]
		if wait == nil {
			if m.modelFlight == nil {
				m.modelFlight = map[string]chan struct{}{}
			}
			break // locked: this call asks
		}
		m.modelMu.Unlock()
		select {
		case <-wait:
			// What that call found is the answer, also when it found nothing.
			if k := m.Known()[key]; len(k.Models) > 0 {
				return k, nil
			}
			return KnownModels{}, fmt.Errorf("%s did not say which models this profile offers", p.Name)
		case <-ctx.Done():
			return KnownModels{}, ctx.Err()
		}
	}
	done := make(chan struct{})
	m.modelFlight[key] = done
	m.modelMu.Unlock()
	defer func() {
		m.modelMu.Lock()
		delete(m.modelFlight, key)
		close(done)
		m.modelMu.Unlock()
	}()
	// The answer is kept for everyone, so it does not end with the one who asked.
	ask, cancel := context.WithTimeout(context.WithoutCancel(ctx), modelListWait)
	defer cancel()
	k, err := m.askModels(ask, p, account)
	if err == nil && len(k.Models) == 0 {
		err = fmt.Errorf("%s did not say which models this profile offers", p.Name)
	}
	if err != nil {
		if old := m.Known()[key]; len(old.Models) > 0 {
			return old, nil
		}
		return KnownModels{}, err
	}
	k.Stamp = stamp
	return m.keepModelList(key, k), nil
}

// keepModelList stores a list the agent gave; what the last chat used stays the profile's choice.
func (m *Manager) keepModelList(key string, k KnownModels) KnownModels {
	knownMu.Lock()
	defer knownMu.Unlock()
	all := m.readKnown()
	old := all[key]
	k.At, k.Read = nowMS(), nowMS()
	offers := func(id string) bool {
		return slices.ContainsFunc(k.Models, func(o Option) bool { return o.ID == id })
	}
	if old.Model != "" && offers(old.Model) {
		k.Model, k.Effort = old.Model, old.Effort
	}
	if len(k.Modes) == 0 {
		k.Modes = old.Modes
	}
	// ACP agents name the efforts of the current model only.
	for i := range k.Models {
		if len(k.Models[i].Efforts) > 0 || k.Models[i].ID == k.Model {
			continue
		}
		for _, o := range old.Models {
			if o.ID == k.Models[i].ID {
				k.Models[i].Efforts = o.Efforts
			}
		}
	}
	all[key] = k
	m.writeKnown(all)
	return k
}

// askModels starts the agent for the sign-in, only to hear its models.
func (m *Manager) askModels(ctx context.Context, p Provider, account string) (KnownModels, error) {
	ap, release, err := m.prepareAccount(ctx, p, account)
	if err != nil {
		return KnownModels{}, err
	}
	release()
	defer ap.finish()
	dir, err := os.MkdirTemp("", "covey-models-")
	if err != nil {
		return KnownModels{}, err
	}
	defer os.RemoveAll(dir)
	switch p.Protocol {
	case ProtoClaude:
		return m.askClaudeModels(ctx, ap, dir)
	case ProtoCodex:
		cmd, stdin, conn, closed, err := startCodex(ctx, m, ap, dir, io.Discard, nil, nil)
		if err != nil {
			return KnownModels{}, err
		}
		defer func() {
			_ = stdin.Close()
			_ = killGroup(cmd, true)
			<-closed
		}()
		list, err := codexModels(ctx, conn)
		return KnownModels{Models: list.options, Model: list.model, Effort: list.effort, Modes: codexModes}, err
	}
	if p.ID == "agy" && account != "" && m.login(p.ID, account) == nil {
		// Its account comes through the private keyring: no conversation is left in the real home.
		if home, err := m.agyUsageHome(); err == nil {
			ap.Env = withEnv(ap.Env, map[string]string{"HOME": home})
		}
	}
	return m.askACPModels(ctx, ap, dir)
}

func (m *Manager) askClaudeModels(ctx context.Context, p Provider, dir string) (KnownModels, error) {
	cmd, err := m.Launcher.command(ctx, p, dir, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--strict-mcp-config")
	if err != nil {
		return KnownModels{}, err
	}
	cmd.Env = filterEnv(cmd.Env, "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_CHILD_SESSION")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return KnownModels{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return KnownModels{}, err
	}
	if err := cmd.Start(); err != nil {
		return KnownModels{}, err
	}
	defer func() {
		_ = stdin.Close()
		_ = killGroup(cmd, true)
		_ = cmd.Wait()
	}()
	_, _ = io.WriteString(stdin, `{"type":"control_request","request_id":"m","request":{"subtype":"initialize"}}`+"\n")
	dec := json.NewDecoder(stdout)
	for {
		var l struct {
			Type     string        `json:"type"`
			Response claudeControl `json:"response"`
		}
		if err := dec.Decode(&l); err != nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return KnownModels{}, fmt.Errorf("Claude Code gave no models: %w", err)
		}
		if l.Type != "control_response" || l.Response.ID != "m" {
			continue
		}
		if l.Response.Subtype == "error" {
			return KnownModels{}, errors.New("Claude Code: " + l.Response.Error)
		}
		var init struct {
			Models []claudeModel `json:"models"`
		}
		err := json.Unmarshal(l.Response.Response, &init)
		return KnownModels{Models: claudeOptions(init.Models), Modes: claudeModes}, err
	}
}

func (m *Manager) askACPModels(ctx context.Context, p Provider, dir string) (KnownModels, error) {
	stderr := &tailBuffer{max: 4096}
	cmd, stdin, conn, closed, err := launchRPC(m, p, dir, stderr, nil, nil)
	if err != nil {
		return KnownModels{}, err
	}
	defer func() {
		_ = stdin.Close()
		_ = killGroup(cmd, true)
		<-closed
	}()
	if err := conn.Call(ctx, "initialize", acpInitParams(), nil); err != nil {
		return KnownModels{}, err
	}
	var res acpSessionResult
	if err := conn.Call(ctx, "session/new", map[string]any{"cwd": dir, "mcpServers": []any{}}, &res); err != nil {
		if tail := strings.TrimSpace(stderr.String()); tail != "" {
			err = fmt.Errorf("%w: %s", err, lastLines(tail, 3))
		}
		return KnownModels{}, err
	}
	var i Info
	d := &acpDriver{p: p}
	d.applyOptions(&i, res)
	k := KnownModels{Models: slices.Clone(i.Models), Model: i.Model, Effort: i.Effort, Modes: i.Modes}
	m.askACPEfforts(ctx, conn, res, k.Models, k.Model)
	return k, nil
}

// askACPEfforts fills in the efforts of the models that are not the current one: the agent names
// them when a model is chosen, which costs nothing in this session without messages.
func (m *Manager) askACPEfforts(ctx context.Context, conn *rpcConn, res acpSessionResult, models []Option, current string) {
	at := slices.IndexFunc(res.ConfigOptions, func(c acpConfigOption) bool { return c.Category == "model" })
	if at < 0 || len(models) > 40 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for n := range models {
		if models[n].ID == current {
			continue
		}
		var now acpSessionResult
		if conn.Call(ctx, "session/set_config_option", map[string]any{"sessionId": res.SessionID, "configId": res.ConfigOptions[at].ID,
			"value": models[n].ID}, &now) != nil {
			return // this agent cannot, or something is wrong: the models are known all the same
		}
		for _, c := range now.ConfigOptions {
			if c.Category != "thought_level" {
				continue
			}
			for _, o := range c.Options {
				models[n].Efforts = append(models[n].Efforts, o.Value)
			}
		}
	}
}

// wantModelLists reads the missing and old lists of this device's profiles, one after another in
// the background. Someone is using Covey: it is called with the overview.
func (m *Manager) wantModelLists() {
	if m.custodyOnly() || m.ModelLists == nil || !m.ModelLists() {
		return
	}
	m.modelMu.Lock()
	if time.Since(m.modelLooked) < modelListLook {
		m.modelMu.Unlock()
		return
	}
	m.modelLooked = time.Now()
	m.modelMu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		available := map[string]bool{}
		for _, ps := range m.Providers() {
			available[ps.ID] = ps.Available
		}
		for _, a := range m.accountList(ctx) {
			// A seat that is elsewhere or signed out has nobody to ask here.
			if !available[a.Provider] || a.SignedOut || a.Empty || a.LentTo != "" || a.HoldState != "" && a.HoldState != "borrowed" {
				continue
			}
			_, _ = m.ModelsOf(ctx, a.Provider, a.Account)
		}
	}()
}
