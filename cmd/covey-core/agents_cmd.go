package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"covey/internal/agents"
	"covey/internal/auth"
	"covey/internal/bootstrap"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/protocol"
)

const agentsUsage = `agents status
agents share [on|off]    let paired devices use this device's agents over Covey (off by default); on also sets this device's agent host up
agents providers         agents installed on this device (ACP)
agents hosts             this device and paired devices that offer agents (ACP and T3 Code)
agents gateway           local gateway URL and token for the app (same as t3 gateway)`

const agentsPreference = "agents-v1"

type agentsSettings struct {
	Share bool `json:"share"`
}

func loadAgentsSettings(ctx context.Context, s *storage.Store) agentsSettings {
	var out agentsSettings
	var raw string
	if err := s.DB.QueryRowContext(ctx, "SELECT value FROM preferences WHERE key=?", agentsPreference).Scan(&raw); err == nil {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func saveAgentsSettings(ctx context.Context, s *storage.Store, a agentsSettings) error {
	b, _ := json.Marshal(a)
	_, err := s.DB.ExecContext(ctx, "INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", agentsPreference, string(b))
	return err
}

// agentsLaunchEnv is where agents are found and run: the Covey Termux environment on Android
// (refreshed each minute, so installing Node in the terminal is picked up), the user
// environment with the usual tool directories elsewhere.
func agentsLaunchEnv(stateDir string) func() []string {
	if runtime.GOOS != "android" {
		return agents.DesktopLaunchEnv
	}
	var mu sync.Mutex
	var env []string
	var at time.Time
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		if env == nil || time.Since(at) > time.Minute {
			if _, _, _, e, err := bootstrap.PrepareLocalTerminalEnvironment(stateDir, ""); err == nil {
				env, at = e, time.Now()
			} else if env == nil {
				env = []string{"PATH=/system/bin"}
			}
		}
		return env
	}
}

func newAgentsManager(stateDir string, alerts *notifier) (*agents.Manager, error) {
	return agents.NewManager(agents.Options{
		StateDir:      stateDir,
		Env:           agentsLaunchEnv(stateDir),
		ClientVersion: protocol.GoCoreVersion,
		Alert: func(a agents.Alert) {
			if alerts != nil {
				alerts.submit(server.Notification{Source: a.Source, Kind: a.Kind, Title: a.Title, Body: a.Body})
			}
		},
	})
}

func gatewayGet(ctx context.Context, gi t3GatewayInfo, path string, out any) (int, string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(gi.URL, "/")+path, nil)
	req.Header.Set("X-Covey-Gateway", gi.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		var e struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.NewDecoder(res.Body).Decode(&e)
		return res.StatusCode, e.Code, nil
	}
	return 200, "", json.NewDecoder(res.Body).Decode(out)
}

// enableLocalAgentHost switches on this device's agent host through the local gateway.
func enableLocalAgentHost(ctx context.Context, stateDir string) error {
	gi, err := readGatewayInfo(stateDir)
	if err != nil {
		return errors.New("the Covey agent is not running")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPut, strings.TrimSuffix(gi.URL, "/")+"/d/local/agents/v1/setup", strings.NewReader(`{"enabled":true,"auto":true}`))
	req.Header.Set("X-Covey-Gateway", gi.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the agent host answered HTTP %d", res.StatusCode)
	}
	return nil
}

func agentsCommand(s *storage.Store, id *auth.Identity, stateDir string, a []string) error {
	if len(a) < 2 {
		return errors.New(agentsUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	switch a[1] {
	case "status":
		out := map[string]any{"api": agents.APIVersion, "settings": loadAgentsSettings(ctx, s)}
		gi, err := readGatewayInfo(stateDir)
		if err != nil {
			out["daemon"] = map[string]any{"running": false, "detail": err.Error()}
			return output(out)
		}
		var list struct {
			Sessions []agents.Summary `json:"sessions"`
		}
		if code, ecode, err := gatewayGet(ctx, gi, "/d/local/agents/v1/sessions", &list); err != nil || code != 200 {
			out["daemon"] = map[string]any{"running": false, "detail": strings.TrimSpace(fmt.Sprint(err, " ", ecode))}
			return output(out)
		}
		counts := map[string]int{}
		for _, ss := range list.Sessions {
			counts[ss.Status]++
		}
		out["daemon"] = map[string]any{"running": true}
		out["sessions"] = counts
		return output(out)
	case "share":
		if len(a) == 2 {
			return output(loadAgentsSettings(ctx, s))
		}
		if len(a) != 3 || (a[2] != "on" && a[2] != "off") {
			return errors.New("agents share [on|off]")
		}
		set := loadAgentsSettings(ctx, s)
		set.Share = a[2] == "on"
		if err := saveAgentsSettings(ctx, s, set); err != nil {
			return err
		}
		out := map[string]any{"share": set.Share}
		if set.Share {
			// Allowing paired devices is the moment this device's own agent host sets itself up
			// for its platform (a private Node.js and the Claude and Codex adapters on a
			// computer; Termux packages and Qwen Code on a phone). The other devices are never
			// asked to run anything.
			if err := enableLocalAgentHost(ctx, stateDir); err != nil {
				out["host"] = "not switched on: " + err.Error()
			} else {
				out["host"] = "on"
			}
		}
		return output(out)
	case "providers":
		if gi, err := readGatewayInfo(stateDir); err == nil {
			var out map[string]any
			if code, _, err := gatewayGet(ctx, gi, "/d/local/agents/v1/providers", &out); err == nil && code == 200 {
				return output(out)
			}
		}
		return output(map[string]any{"providers": agents.ListProviders(ctx, agents.Options{StateDir: stateDir, Env: agentsLaunchEnv(stateDir)})})
	case "hosts":
		return output(map[string]any{"hosts": agentHosts(ctx, s, id, stateDir)})
	case "gateway":
		return gatewayCommand(stateDir)
	default:
		return errors.New(agentsUsage)
	}
}

type agentHost struct {
	Device    string `json:"device"`
	Name      string `json:"name"`
	Backend   string `json:"backend"` // acp or t3
	Available bool   `json:"available"`
	Detail    string `json:"detail,omitempty"`
}

// agentHosts lists this device and paired devices with their ACP agent host (probed through the
// gateway in parallel), plus a t3 entry wherever T3 Code answers.
func agentHosts(ctx context.Context, s *storage.Store, id *auth.Identity, stateDir string) []agentHost {
	hosts := []agentHost{{Device: "local", Name: id.Name + " (this device)", Backend: "acp"}}
	if peers, err := s.Peers(); err == nil {
		for _, p := range peers {
			if p.Status == "paired" {
				hosts = append(hosts, agentHost{Device: p.ID, Name: p.Name, Backend: "acp"})
			}
		}
	}
	var t3 []t3Host
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); t3 = t3Hosts(ctx, s, id, stateDir) }()
	gi, gerr := readGatewayInfo(stateDir)
	for i := range hosts {
		if gerr != nil {
			hosts[i].Detail = gerr.Error()
			continue
		}
		wg.Add(1)
		go func(h *agentHost) {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			var body struct {
				Providers []agents.ProviderInfo `json:"providers"`
			}
			code, ecode, err := gatewayGet(pctx, gi, "/d/"+h.Device+"/agents/v1/providers", &body)
			switch {
			case err != nil:
				h.Detail = "unreachable"
			case code == 200:
				h.Available = true
				n := 0
				for _, p := range body.Providers {
					if p.Installed {
						n++
					}
				}
				h.Detail = strconv.Itoa(n) + " agent(s) installed"
			case ecode == "agents_not_shared":
				h.Detail = "agents not shared by that device"
			case ecode == "acl_denied":
				h.Detail = "not allowed by that device's ACL"
			case ecode == "unpaired_device":
				h.Detail = "that device does not list this one as paired"
			case ecode == "agents_unavailable" || ecode == "" && code == 404:
				h.Detail = "no agent host on that device (update Covey there)"
			case ecode == "agent_server_unreachable":
				h.Detail = "unreachable"
			default:
				h.Detail = strings.TrimSpace(ecode + " HTTP " + strconv.Itoa(code))
			}
		}(&hosts[i])
	}
	wg.Wait()
	for _, t := range t3 {
		if t.Available {
			hosts = append(hosts, agentHost{Device: t.Device, Name: t.Name, Backend: "t3", Available: true, Detail: "T3 Code"})
		}
	}
	return hosts
}
