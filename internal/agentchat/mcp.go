// MCP servers per chat: list an agent's MCP servers with their state and turn them on or off, through Claude's mcp_status/mcp_toggle, Codex's mcpServerStatus/list and config writes, or a provider's mcp CLI commands.
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// mcpDriver is implemented by drivers that talk to the agent about its MCP servers.
type mcpDriver interface {
	mcpList(ctx context.Context) (MCPList, error)
	mcpSet(ctx context.Context, name string, enabled bool) error
}

// MCP lists the chat agent's MCP servers. Claude and Codex answer through the running agent
// (started when needed); other agents through their own `mcp list` command.
func (m *Manager) MCP(id string) (MCPList, error) {
	s, err := m.Get(id)
	if err != nil {
		return MCPList{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p, err := m.provider(s.Info().Provider)
	if err != nil {
		return MCPList{}, err
	}
	if p.Protocol == ProtoACP {
		return m.cliMCPList(ctx, p, s.Info())
	}
	if err := m.ensureLive(s); err != nil {
		return MCPList{}, err
	}
	md, ok := s.driver().(mcpDriver)
	if !ok {
		return MCPList{Note: p.Name + " does not report MCP servers to Covey."}, nil
	}
	return md.mcpList(ctx)
}

// SetMCP turns one of the chat agent's MCP servers on or off.
func (m *Manager) SetMCP(id, name string, enabled bool) (MCPList, error) {
	s, err := m.Get(id)
	if err != nil {
		return MCPList{}, err
	}
	if !mcpNameRE.MatchString(name) {
		return MCPList{}, fmt.Errorf("%w: bad server name", ErrBadRequest)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	info := s.Info()
	p, err := m.provider(info.Provider)
	if err != nil {
		return MCPList{}, err
	}
	if p.Protocol == ProtoACP {
		if err := m.cliMCPSet(ctx, p, info, name, enabled); err != nil {
			return MCPList{}, err
		}
		// ACP agents read their MCP configuration at session start.
		if s.driver() != nil && info.Status != StatusWorking && info.Status != StatusWaiting {
			s.stopDriver()
		}
		return m.cliMCPList(ctx, p, info)
	}
	if err := m.ensureLive(s); err != nil {
		return MCPList{}, err
	}
	md, ok := s.driver().(mcpDriver)
	if !ok {
		return MCPList{}, fmt.Errorf("%w: %s cannot change MCP servers from Covey", ErrBadRequest, p.Name)
	}
	if err := md.mcpSet(ctx, name, enabled); err != nil {
		return MCPList{}, err
	}
	state := "off"
	if enabled {
		state = "on"
	}
	s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "MCP server " + name + " turned " + state})
	return md.mcpList(ctx)
}

var mcpNameRE = regexp.MustCompile(`^[A-Za-z0-9_.@:/-]{1,128}$`)

// --- Claude ---

func (d *claudeDriver) mcpList(ctx context.Context) (MCPList, error) {
	var res struct {
		Servers []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Error  string `json:"error"`
			Scope  string `json:"scope"`
			Config struct {
				Type string `json:"type"`
			} `json:"config"`
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"mcpServers"`
	}
	if err := d.control(ctx, map[string]any{"subtype": "mcp_status"}, &res); err != nil {
		return MCPList{}, err
	}
	out := MCPList{CanToggle: true, Note: "Changes apply to this folder's Claude Code settings."}
	for _, sv := range res.Servers {
		ms := MCPServer{Name: sv.Name, Status: mcpStatus(sv.Status), Scope: sv.Scope, Transport: firstNonEmpty(sv.Config.Type, "stdio"), Error: clipN(sv.Error, 300)}
		ms.Enabled = ms.Status != "disabled"
		for _, t := range sv.Tools {
			ms.Tools = append(ms.Tools, t.Name)
		}
		out.Servers = append(out.Servers, ms)
	}
	sortMCP(out.Servers)
	return out, nil
}

func (d *claudeDriver) mcpSet(ctx context.Context, name string, enabled bool) error {
	return d.control(ctx, map[string]any{"subtype": "mcp_toggle", "serverName": name, "enabled": enabled}, nil)
}

// --- Codex ---

func (d *codexDriver) mcpList(ctx context.Context) (MCPList, error) {
	var cfg struct {
		Config struct {
			Servers map[string]struct {
				Enabled *bool  `json:"enabled"`
				URL     string `json:"url"`
			} `json:"mcp_servers"`
		} `json:"config"`
	}
	info := d.s.Info()
	_ = d.rpc.Call(ctx, "config/read", map[string]any{"cwd": info.Cwd}, &cfg)
	byName := map[string]*MCPServer{}
	var order []string
	for name, c := range cfg.Config.Servers {
		ms := &MCPServer{Name: name, Enabled: c.Enabled == nil || *c.Enabled, Transport: "stdio", Status: "unknown"}
		if c.URL != "" {
			ms.Transport = "http"
		}
		if !ms.Enabled {
			ms.Status = "disabled"
		}
		byName[name] = ms
		order = append(order, name)
	}
	cursor := ""
	for range 10 {
		params := map[string]any{"detail": "toolsAndAuthOnly", "limit": 100}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var res struct {
			Data []struct {
				Name       string          `json:"name"`
				Auth       string          `json:"authStatus"`
				Tools      json.RawMessage `json:"tools"`
				ToolsError *string         `json:"toolsError"`
				Origin     *string         `json:"httpOrigin"`
			} `json:"data"`
			Next *string `json:"nextCursor"`
		}
		if err := d.rpc.Call(ctx, "mcpServerStatus/list", params, &res); err != nil {
			if len(byName) == 0 {
				return MCPList{}, err
			}
			break
		}
		for _, sv := range res.Data {
			ms := byName[sv.Name]
			if ms == nil {
				ms = &MCPServer{Name: sv.Name, Enabled: true, Transport: "stdio"}
				byName[sv.Name] = ms
				order = append(order, sv.Name)
			}
			if sv.Origin != nil && *sv.Origin != "" {
				ms.Transport = "http"
			}
			ms.Tools = toolNames(sv.Tools)
			switch {
			case !ms.Enabled:
				ms.Status = "disabled"
			case sv.ToolsError != nil && *sv.ToolsError != "":
				ms.Status, ms.Error = "failed", clipN(*sv.ToolsError, 300)
			case sv.Auth == "notLoggedIn":
				ms.Status = "needs-auth"
			default:
				ms.Status = "connected"
			}
		}
		if res.Next == nil || *res.Next == "" {
			break
		}
		cursor = *res.Next
	}
	out := MCPList{CanToggle: true, Note: "Changes are written to Codex's config.toml and apply to new turns."}
	for _, n := range order {
		out.Servers = append(out.Servers, *byName[n])
	}
	sortMCP(out.Servers)
	return out, nil
}

func (d *codexDriver) mcpSet(ctx context.Context, name string, enabled bool) error {
	if err := d.rpc.Call(ctx, "config/value/write", map[string]any{
		"keyPath": "mcp_servers." + name + ".enabled", "value": enabled, "mergeStrategy": "upsert"}, nil); err != nil {
		return err
	}
	return d.rpc.Call(ctx, "config/mcpServer/reload", nil, nil)
}

func toolNames(raw json.RawMessage) []string {
	var names []string
	var asMap map[string]json.RawMessage
	if json.Unmarshal(raw, &asMap) == nil {
		for k := range asMap {
			names = append(names, k)
		}
	} else {
		var asList []struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &asList) == nil {
			for _, t := range asList {
				names = append(names, t.Name)
			}
		}
	}
	sort.Strings(names)
	return names
}

// --- CLI (ACP agents) ---

// mcpCLI is how an ACP agent's own CLI lists and toggles MCP servers.
var mcpCLI = map[string]struct {
	list   []string
	toggle bool // `<cli> mcp enable|disable <name>`
}{
	"agy":    {list: []string{"mcp", "list"}, toggle: true},
	"qwen":   {list: []string{"mcp", "list"}},
	"gemini": {list: []string{"mcp", "list"}},
}

func (m *Manager) cliMCPList(ctx context.Context, p Provider, info Info) (MCPList, error) {
	c, ok := mcpCLI[p.ID]
	if !ok {
		return MCPList{Note: p.Name + " has no MCP command Covey knows."}, nil
	}
	text, err := m.runCLI(ctx, p, info, c.list...)
	if err != nil {
		return MCPList{}, err
	}
	out := MCPList{CanToggle: c.toggle, Servers: parseMCPText(text)}
	if c.toggle {
		out.Note = "Changes apply when the agent starts its next session."
	} else {
		out.Note = p.Name + " cannot turn servers on or off; edit its settings to remove one."
	}
	return out, nil
}

func (m *Manager) cliMCPSet(ctx context.Context, p Provider, info Info, name string, enabled bool) error {
	c, ok := mcpCLI[p.ID]
	if !ok || !c.toggle {
		return fmt.Errorf("%w: %s cannot turn MCP servers on or off", ErrBadRequest, p.Name)
	}
	verb := "disable"
	if enabled {
		verb = "enable"
	}
	_, err := m.runCLI(ctx, p, info, "mcp", verb, name)
	return err
}

// runCLI runs the provider's program (its command's first word) with args in the chat's folder.
func (m *Manager) runCLI(ctx context.Context, p Provider, info Info, args ...string) (string, error) {
	env := m.Launcher.environ()
	if info.Quick || isQuickChatDir(info.Cwd, env) {
		if err := ensureQuickChatDir(info.Cwd, env); err != nil {
			return "", err
		}
	}
	cp := Provider{ID: p.ID, Name: p.Name, Command: p.Command[:1], Env: p.Env}
	cp, release, err := m.prepareAccount(ctx, cp, info.Account)
	if err != nil {
		return "", err
	}
	release()
	defer cp.finish()
	cmd, err := m.Launcher.command(ctx, cp, info.Cwd, args...)
	if err != nil {
		return "", err
	}
	b, err := cmd.CombinedOutput()
	text := strings.TrimSpace(ansiRE.ReplaceAllString(string(b), ""))
	if err != nil {
		if text == "" {
			return "", err
		}
		return "", errors.New(lastLines(text, 4))
	}
	return text, nil
}

// parseMCPText reads `mcp list` output: agy's table (NAME TYPE STATUS COMMAND) or
// qwen/gemini lines ("✓ name: command (stdio) - Connected").
func parseMCPText(text string) []MCPServer {
	var out []MCPServer
	lines := strings.Split(text, "\n")
	table := false
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		f := strings.Fields(t)
		if len(f) >= 3 && strings.EqualFold(f[0], "NAME") && strings.EqualFold(f[1], "TYPE") {
			table = true
			continue
		}
		if table {
			if strings.Trim(t, "-─ ") == "" || len(f) < 3 {
				continue
			}
			ms := MCPServer{Name: f[0], Transport: f[1], Status: mcpStatus(f[2])}
			ms.Enabled = ms.Status != "disabled"
			out = append(out, ms)
			continue
		}
		mm := mcpLineRE.FindStringSubmatch(t)
		if mm == nil {
			continue
		}
		ms := MCPServer{Name: mm[1], Transport: strings.ToLower(mm[2]), Status: mcpStatus(mm[3]), Enabled: true}
		if ms.Status == "disabled" {
			ms.Enabled = false
		}
		out = append(out, ms)
	}
	sortMCP(out)
	return out
}

var mcpLineRE = regexp.MustCompile(`^\S*\s*([A-Za-z0-9_.@-]+):\s.*?\((\w+)\)\s*-\s*(.+)$`)

func mcpStatus(s string) string {
	l := strings.ToLower(strings.TrimSpace(s))
	switch {
	case strings.Contains(l, "disabled"), l == "off":
		return "disabled"
	case strings.Contains(l, "connected") && !strings.Contains(l, "disconnected"), l == "enabled", l == "ok", l == "ready", l == "on":
		return "connected"
	case strings.Contains(l, "pending"), strings.Contains(l, "connecting"), strings.Contains(l, "starting"):
		return "pending"
	case strings.Contains(l, "auth"):
		return "needs-auth"
	case strings.Contains(l, "fail"), strings.Contains(l, "error"), strings.Contains(l, "disconnected"):
		return "failed"
	}
	if l == "" {
		return "unknown"
	}
	return l
}

func sortMCP(list []MCPServer) {
	sort.SliceStable(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
}
