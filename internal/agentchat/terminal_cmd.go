// The command that runs an agent's own interactive CLI in a terminal (`covey agents`): a new session or a saved one, under any of its sign-ins, so terminal work keeps Covey's accounts and the agents' shared rules.
package agentchat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// TerminalRequest asks for the terminal command of Provider under Account ("" is the sign-in
// terminals use), continuing NativeID or, when it is empty, starting a new session.
type TerminalRequest struct {
	Provider string `json:"provider"`
	Account  string `json:"account,omitempty"`
	NativeID string `json:"native_id,omitempty"`
	// YOLO runs the agent without approval prompts (its own flag for that).
	YOLO bool `json:"yolo,omitempty"`
	// Chat is the Covey chat this terminal continues, so the chat list shows it open there.
	Chat string `json:"chat,omitempty"`
}

// terminalYOLO is each agent CLI's flag for running without approval prompts.
var terminalYOLO = map[string][]string{
	"claude": {"--dangerously-skip-permissions"},
	"codex":  {"--dangerously-bypass-approvals-and-sandbox"},
	"agy":    {"--dangerously-skip-permissions"},
	"qwen":   {"--yolo"},
	"gemini": {"--yolo"},
}

// Environment a terminal agent gets from Covey, read back by the Covey MCP and statusline
// running under it to register the CLI session with what Covey chose.
const (
	EnvCLIAccount     = "COVEY_CLI_ACCOUNT"
	EnvCLIPermissions = "COVEY_CLI_PERMISSIONS"
	EnvCLIChat        = "COVEY_CLI_CHAT"
)

// TerminalCommand is the program and arguments to run (an `env NAME=VALUE …` prefix carries
// the sign-in) and extra environment for it.
type TerminalCommand struct {
	Argv []string          `json:"argv"`
	Env  map[string]string `json:"env,omitempty"`
}

// TerminalCommandFor builds the command for req. Only this device asks: sign-in folders and
// borrowed credentials stay here.
func (m *Manager) TerminalCommandFor(ctx context.Context, req TerminalRequest) (TerminalCommand, error) {
	if err := m.denyProviderRun(); err != nil {
		return TerminalCommand{}, err
	}
	p, err := m.provider(req.Provider)
	if err != nil {
		return TerminalCommand{}, err
	}
	if len(p.Terminal) == 0 {
		return TerminalCommand{}, fmt.Errorf("%w: %s has no terminal command", ErrBadRequest, p.Name)
	}
	account := req.Account
	if account == "" {
		account = m.terminalChoice()[loginFamily(p.ID)]
	}
	if p.ID == "agy" && account != "" {
		// Its account lives in a keyring Covey serves only while it runs the agent itself.
		return TerminalCommand{}, fmt.Errorf("%w: Antigravity in a terminal uses the desktop keyring's account; pick %q under Agents → Accounts → Use in terminal first", ErrBadRequest, account)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	p, release, err := m.prepareAccount(ctx, p, account)
	if err != nil {
		return TerminalCommand{}, err
	}
	release()
	defer p.finish()
	argv := terminalCommand(p, req.NativeID)
	if req.NativeID == "" {
		argv = newTerminalCommand(p.Terminal)
	}
	env := map[string]string{}
	for k, v := range p.Env {
		env[k] = v
	}
	env[EnvCLIAccount] = account
	if req.YOLO {
		flags, ok := terminalYOLO[loginFamily(p.ID)]
		if !ok {
			return TerminalCommand{}, fmt.Errorf("%w: %s has no YOLO flag for terminals", ErrBadRequest, p.Name)
		}
		argv = append(argv, flags...)
		env[EnvCLIPermissions] = CLIYOLO
	}
	if req.Chat != "" {
		env[EnvCLIChat] = req.Chat
	}
	return TerminalCommand{Argv: argv, Env: env}, nil
}

// newTerminalCommand drops the "continue {id}" part of a terminal template ("--resume {id}",
// "resume {id}", "--session {id}"), leaving the command that starts a new session.
func newTerminalCommand(tmpl []string) []string {
	i := slices.IndexFunc(tmpl, func(a string) bool { return strings.Contains(a, "{id}") })
	if i < 0 {
		return slices.Clone(tmpl)
	}
	j := i
	if j > 0 && !strings.Contains(tmpl[j-1], "=") && (strings.HasPrefix(tmpl[j-1], "-") || tmpl[j-1] == "resume") {
		j--
	}
	return append(slices.Clone(tmpl[:j]), tmpl[i+1:]...)
}

func (m *Manager) terminalRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+Prefix+"/terminal-command", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		var req TerminalRequest
		if !decode(w, r, &req) {
			return
		}
		out, err := m.TerminalCommandFor(r.Context(), req)
		if errors.Is(err, ErrNoProvider) {
			err = fmt.Errorf("%w: no agent %q", ErrBadRequest, req.Provider)
		}
		reply(w, out, err)
	})
}
