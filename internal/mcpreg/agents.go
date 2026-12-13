// Each coding agent's own MCP config (Claude, Codex, Qwen, Gemini, Antigravity): where it lives, how its entries map to a registry Def, and how a new entry is written in its terms.
package mcpreg

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Target is one agent config file the registry writes.
type Target struct {
	ID     string `json:"id"`    // claude, codex, codex-<home>, qwen, gemini, agy
	Label  string `json:"label"` // Claude Code, Codex, …
	Path   string `json:"path"`
	Show   string `json:"show"` // the path under ~, for screens
	Flavor string `json:"-"`    // claude, gemini, agy or codex
}

// Targets are the agent configs present under home (an agent that is not installed has none).
func Targets(home string) []Target {
	var out []Target
	add := func(id, label, rel, flavor string, needDir string) {
		p := filepath.Join(home, rel)
		if needDir != "" {
			if st, err := os.Stat(filepath.Join(home, needDir)); err != nil || !st.IsDir() {
				return
			}
		} else if _, err := os.Stat(p); err != nil {
			return
		}
		out = append(out, Target{ID: id, Label: label, Path: p, Show: "~/" + filepath.ToSlash(rel), Flavor: flavor})
	}
	add("claude", "Claude Code", ".claude.json", "claude", "")
	add("codex", "Codex", filepath.Join(".codex", "config.toml"), "codex", ".codex")
	// Other Codex homes (CODEX_HOME=~/.codex-<name>) that hold a config of their own.
	if matches, _ := filepath.Glob(filepath.Join(home, ".codex-*", "config.toml")); len(matches) > 0 {
		sort.Strings(matches)
		for _, m := range matches {
			name := strings.TrimPrefix(filepath.Base(filepath.Dir(m)), ".codex-")
			if !ValidName(name) {
				continue
			}
			out = append(out, Target{ID: "codex-" + name, Label: "Codex (" + name + ")", Path: m,
				Show: "~/.codex-" + name + "/config.toml", Flavor: "codex"})
		}
	}
	add("qwen", "Qwen Code", filepath.Join(".qwen", "settings.json"), "gemini", ".qwen")
	add("gemini", "Gemini CLI", filepath.Join(".gemini", "settings.json"), "gemini", ".gemini")
	// The agy CLI reads ~/.gemini/config/mcp_config.json; the Antigravity IDE ~/.gemini/antigravity.
	if _, err := os.Stat(filepath.Join(home, ".gemini", "config", "mcp_config.json")); err == nil {
		add("agy", "Antigravity", filepath.Join(".gemini", "config", "mcp_config.json"), "agy", "")
	} else {
		add("agy", "Antigravity", filepath.Join(".gemini", "antigravity", "mcp_config.json"), "agy", filepath.Join(".gemini", "antigravity"))
	}
	return out
}

// managedKeys are the entry keys a flavor's Def owns; every other key (trust, timeout,
// startup_timeout_sec, enabled, env_vars…) is the agent's own and is kept.
var managedKeys = map[string][]string{
	"claude": {"type", "command", "args", "env", "url", "headers"},
	"gemini": {"type", "command", "args", "env", "url", "httpUrl", "headers"},
	"agy":    {"type", "command", "args", "env", "url", "serverUrl", "headers"},
	"codex":  {"command", "args", "env", "url", "http_headers"},
}

// supports says whether the flavor can run this kind of server (Codex has no SSE client).
func supports(flavor string, d Def) bool {
	return !(flavor == "codex" && d.kind() == "sse")
}

// entryFields is d in the flavor's own keys; a KeptValue takes the value from have (the
// agent's current definition) or, without one, is left out.
func entryFields(flavor string, d Def, have Def) map[string]any {
	fill := func(m, cur map[string]string) map[string]string {
		var out map[string]string
		for k, v := range m {
			if v == KeptValue {
				var ok bool
				if v, ok = cur[k]; !ok || v == KeptValue {
					continue
				}
			}
			if out == nil {
				out = map[string]string{}
			}
			out[k] = v
		}
		return out
	}
	d.Env, d.Headers = fill(d.Env, have.Env), fill(d.Headers, have.Headers)
	out := map[string]any{}
	if d.kind() == "stdio" {
		cmd, args := wrapSecret(d)
		out["command"] = cmd
		if flavor == "claude" {
			out["type"] = "stdio"
			if args == nil {
				args = []string{}
			}
			env := d.Env
			if env == nil {
				env = map[string]string{}
			}
			out["args"], out["env"] = args, env
			return out
		}
		if len(args) > 0 {
			out["args"] = args
		}
		if len(d.Env) > 0 {
			out["env"] = d.Env
		}
		return out
	}
	headers := "headers"
	switch flavor {
	case "claude":
		out["type"] = d.kind()
		out["url"] = d.URL
	case "gemini":
		if d.kind() == "sse" {
			out["url"] = d.URL
		} else {
			out["httpUrl"] = d.URL
		}
	case "agy":
		out["serverUrl"] = d.URL
	case "codex":
		out["url"] = d.URL
		headers = "http_headers"
	}
	if len(d.Headers) > 0 {
		out[headers] = d.Headers
	}
	return out
}

// defFrom reads an entry (decoded JSON or TOML) in the flavor's keys.
func defFrom(flavor string, e map[string]any) Def {
	str := func(k string) string { s, _ := e[k].(string); return s }
	strs := func(k string) []string {
		var out []string
		switch v := e[k].(type) {
		case []any:
			for _, x := range v {
				if s, ok := x.(string); ok {
					out = append(out, s)
				}
			}
		case []string:
			out = v
		}
		return out
	}
	smap := func(k string) map[string]string {
		var out map[string]string
		switch v := e[k].(type) {
		case map[string]any:
			out = map[string]string{}
			for key, x := range v {
				if s, ok := x.(string); ok {
					out[key] = s
				}
			}
		case map[string]string:
			out = v
		}
		return out
	}
	d := Def{Command: str("command"), Args: strs("args"), Env: smap("env")}
	switch flavor {
	case "claude":
		d.Type, d.URL, d.Headers = str("type"), str("url"), smap("headers")
	case "gemini":
		if u := str("httpUrl"); u != "" {
			d.Type, d.URL = "http", u
		} else if u := str("url"); u != "" {
			d.Type, d.URL = "sse", u
		}
		d.Headers = smap("headers")
	case "agy":
		d.URL = firstOf(str("serverUrl"), str("url"))
		d.Headers = smap("headers")
	case "codex":
		d.URL, d.Headers = str("url"), smap("http_headers")
	}
	if d.Command != "" && d.URL == "" {
		d.Type = ""
	} else if d.URL != "" && d.Type == "" {
		d.Type = "http"
	}
	return unwrapSecret(d).normal()
}

func firstOf(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// secretish says whether an env or header name looks like it holds a credential.
func secretish(name string) bool {
	n := strings.ToUpper(name)
	for _, w := range []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "PASSWD", "AUTH", "CREDENTIAL", "COOKIE"} {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}

// InlineSecrets names the env and header entries of d that look like credentials.
func InlineSecrets(d Def) []string {
	var out []string
	for k, v := range d.Env {
		if secretish(k) && v != "" && !strings.Contains(v, "${") || v == KeptValue {
			out = append(out, k)
		}
	}
	for k, v := range d.Headers {
		if (secretish(k) || strings.EqualFold(k, "Authorization")) && v != "" && !strings.Contains(v, "${") || v == KeptValue {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
