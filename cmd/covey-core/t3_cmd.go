package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"covey/internal/agents"
	"covey/internal/auth"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/transport"
)

const t3Usage = `t3 status
t3 setup [--base-dir DIR] [--bin PATH]   use the T3 Code server on this device for the Agents tab
t3 share on|off                          let paired devices use it over Covey (off by default)
t3 gateway                               local gateway URL and token for the app
t3 hosts                                 this device and paired devices that offer agents`

// t3 bearer scopes: everything the Agents tab needs; access and relay management stay with
// Covey, which authenticates peers itself.
var t3Scopes = []string{
	"orchestration:read", "orchestration:operate", "settings:write", "providers:manage",
	"environment:maintain", "preview:operate", "diagnostics:read", "terminal:read",
	"terminal:operate", "source-control:write", "filesystem:read", "filesystem:write",
}

func t3Dir(stateDir string) string { return filepath.Join(stateDir, "t3") }

func defaultT3BaseDir() string {
	if v := os.Getenv("T3CODE_HOME"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".t3")
}

// t3RuntimePort reads the live port T3 records in its data directory.
func t3RuntimePort(baseDir string) (int, error) {
	raw, err := os.ReadFile(filepath.Join(baseDir, "userdata", "server-runtime.json"))
	if err != nil {
		return 0, errors.New("T3 Code server is not running")
	}
	var st struct {
		Port int    `json:"port"`
		Host string `json:"host"`
	}
	if err := json.Unmarshal(raw, &st); err != nil || st.Port <= 0 || st.Port > 65535 {
		return 0, errors.New("T3 Code runtime state is unreadable")
	}
	return st.Port, nil
}

// t3Local is this device's T3 endpoint for Covey, when set up.
func t3Local(ctx context.Context, stateDir string, s *storage.Store) (server.T3Endpoint, storage.T3Settings, error) {
	cfg, err := s.T3Settings(ctx)
	if err != nil {
		return server.T3Endpoint{}, cfg, err
	}
	if !cfg.Enabled {
		return server.T3Endpoint{}, cfg, errors.New("agents are not set up on this device")
	}
	token, err := os.ReadFile(filepath.Join(t3Dir(stateDir), "token"))
	if err != nil {
		return server.T3Endpoint{}, cfg, errors.New("agent server token missing; run t3 setup again")
	}
	port, err := t3RuntimePort(cfg.BaseDir)
	if err != nil {
		return server.T3Endpoint{}, cfg, err
	}
	return server.T3Endpoint{Port: port, Token: strings.TrimSpace(string(token))}, cfg, nil
}

func findT3Bin(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	if p, err := exec.LookPath("t3"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{
		filepath.Join(home, ".local", "bin", "t3"),
		filepath.Join(home, ".local", "share", "covey-t3", "node_modules", ".bin", "t3"),
	} {
		if st, err := os.Stat(p); err == nil && st.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", errors.New("T3 Code is not installed (t3 not found)")
}

func writePrivate(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

type t3GatewayInfo struct {
	URL   string `json:"url"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

func readGatewayInfo(stateDir string) (t3GatewayInfo, error) {
	var gi t3GatewayInfo
	raw, err := os.ReadFile(filepath.Join(t3Dir(stateDir), "gateway.json"))
	if err != nil {
		return gi, errors.New("the Covey agent is not running")
	}
	if err := json.Unmarshal(raw, &gi); err != nil {
		return gi, err
	}
	// The file outlives the agent that wrote it; its address and token are dead with it.
	if gi.PID > 0 && errors.Is(syscall.Kill(gi.PID, 0), syscall.ESRCH) {
		return gi, errors.New("the Covey agent is not running")
	}
	return gi, nil
}

func t3Command(s *storage.Store, id *auth.Identity, stateDir string, a []string) error {
	if len(a) < 2 {
		return errors.New(t3Usage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	switch a[1] {
	case "status":
		cfg, err := s.T3Settings(ctx)
		if err != nil {
			return err
		}
		out := map[string]any{"settings": cfg}
		if ep, _, err := t3Local(ctx, stateDir, s); err != nil {
			out["local"] = map[string]any{"available": false, "detail": err.Error()}
		} else {
			out["local"] = map[string]any{"available": true, "port": ep.Port}
		}
		return output(out)
	case "setup":
		cfg, err := s.T3Settings(ctx)
		if err != nil {
			return err
		}
		for i := 2; i < len(a); i++ {
			if i+1 >= len(a) {
				return errors.New(t3Usage)
			}
			switch a[i] {
			case "--base-dir":
				cfg.BaseDir = a[i+1]
			case "--bin":
				cfg.Bin = a[i+1]
			default:
				return errors.New(t3Usage)
			}
			i++
		}
		if cfg.BaseDir == "" {
			cfg.BaseDir = defaultT3BaseDir()
		}
		bin, err := findT3Bin(cfg.Bin)
		if err != nil {
			return err
		}
		cfg.Bin = bin
		args := []string{"auth", "session", "issue", "--base-dir", cfg.BaseDir, "--label", "covey " + id.Name,
			"--ttl", "365d", "--token-only"}
		for _, sc := range t3Scopes {
			args = append(args, "--scope", sc)
		}
		cmd := exec.CommandContext(ctx, bin, args...)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		token, err := cmd.Output()
		if err != nil || len(strings.TrimSpace(string(token))) < 16 {
			return fmt.Errorf("could not issue an agent server token: %v %s", err, strings.TrimSpace(stderr.String()))
		}
		if err := writePrivate(filepath.Join(t3Dir(stateDir), "token"), token); err != nil {
			return err
		}
		cfg.Enabled = true
		if cfg, err = s.SaveT3Settings(ctx, cfg); err != nil {
			return err
		}
		out := map[string]any{"settings": cfg}
		if port, perr := t3RuntimePort(cfg.BaseDir); perr == nil {
			out["port"] = port
		} else {
			out["note"] = perr.Error() + "; start it with: " + bin + " serve --base-dir " + cfg.BaseDir
		}
		return output(out)
	case "share":
		if len(a) != 3 || (a[2] != "on" && a[2] != "off") {
			return errors.New("t3 share on|off")
		}
		cfg, err := s.T3Settings(ctx)
		if err != nil {
			return err
		}
		cfg.Share = a[2] == "on"
		if cfg, err = s.SaveT3Settings(ctx, cfg); err != nil {
			return err
		}
		return output(cfg)
	case "gateway":
		return gatewayCommand(stateDir)
	case "hosts":
		return output(map[string]any{"hosts": t3Hosts(ctx, s, id, stateDir)})
	default:
		return errors.New(t3Usage)
	}
}

// gatewayCommand prints the loopback gateway URL and token (`t3 gateway`, `agents gateway`).
func gatewayCommand(stateDir string) error {
	gi, err := readGatewayInfo(stateDir)
	if err != nil {
		return err
	}
	return output(map[string]string{"url": gi.URL, "token": gi.Token})
}

type t3Host struct {
	Device    string `json:"device"`
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Detail    string `json:"detail,omitempty"`
}

// t3Hosts lists this device and paired devices, probing each through the agent's gateway.
func t3Hosts(ctx context.Context, s *storage.Store, id *auth.Identity, stateDir string) []t3Host {
	hosts := []t3Host{{Device: "local", Name: id.Name + " (this device)"}}
	if peers, err := s.Peers(); err == nil {
		for _, p := range peers {
			if p.Status == "paired" {
				hosts = append(hosts, t3Host{Device: p.ID, Name: p.Name})
			}
		}
	}
	gi, gerr := readGatewayInfo(stateDir)
	var wg sync.WaitGroup
	for i := range hosts {
		if gerr != nil {
			hosts[i].Detail = gerr.Error()
			continue
		}
		wg.Add(1)
		go func(h *t3Host) {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(pctx, http.MethodGet, strings.TrimSuffix(gi.URL, "/")+"/d/"+h.Device+"/", nil)
			req.Header.Set("X-Covey-Gateway", gi.Token)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				h.Detail = "unreachable"
				return
			}
			defer res.Body.Close()
			var body struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}
			if res.StatusCode >= 200 && res.StatusCode < 400 {
				h.Available = true
				return
			}
			_ = json.NewDecoder(res.Body).Decode(&body)
			switch body.Code {
			case "agents_not_shared":
				h.Detail = "agents not shared by that device"
			case "acl_denied":
				h.Detail = "not allowed by that device's ACL"
			case "agents_unavailable", "agents_not_set_up":
				h.Detail = "no agent server on that device"
			case "agent_server_unreachable":
				h.Detail = "agent server not running"
			default:
				h.Detail = strings.TrimSpace(body.Code + " " + body.Message)
				if h.Detail == "" {
					h.Detail = "HTTP " + strconv.Itoa(res.StatusCode)
				}
			}
		}(&hosts[i])
	}
	wg.Wait()
	return hosts
}

// t3PeerDialer opens an mTLS connection to a paired device's Covey agent over the best route.
type t3PeerDialer func(ctx context.Context, peerID string) (net.Conn, error)

func newT3PeerDialer(s *storage.Store, id *auth.Identity, stateDir, iface, cidr string) t3PeerDialer {
	return func(ctx context.Context, peerID string) (net.Conn, error) {
		mtls := func(ctx context.Context, id *auth.Identity, s *storage.Store, p transport.Provider, c transport.Candidate) (net.Conn, error) {
			if peer, err := s.Peer(c.DeviceID); err != nil || peer.Status != "paired" {
				return nil, storage.ErrDenied
			}
			raw, err := p.Dial(ctx, c)
			if err != nil {
				return nil, err
			}
			conn := tls.Client(raw, id.ClientTLS(c.DeviceID))
			if err := conn.HandshakeContext(ctx); err != nil {
				_ = conn.Close()
				return nil, err
			}
			return conn, nil
		}
		conn, _, err := dialAgentStream(ctx, mtls, s, id, peerID, stateDir, iface, cidr, "", "auto", "auto", false, "", "")
		return conn, err
	}
}

func gatewayFail(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": message})
}

// runT3Gateway serves the Agents tab on loopback: /d/local/... reaches this device's T3 server
// and /d/<peer>/... a paired device's, over Covey routes. /d/<device>/agents/v1/... is the
// built-in ACP agent host (covey-agents/1): in-process for local, the peer's mTLS route
// /v1/agents/v1/... otherwise. Requests need the gateway token.
func runT3Gateway(ctx context.Context, stateDir string, s *storage.Store, dial t3PeerDialer, alerts *notifier, agentsAPI http.Handler) error {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return err
	}
	token := hex.EncodeToString(secret[:])
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	var mu sync.Mutex
	transports := map[string]*http.Transport{}
	peerTransport := func(peer string) *http.Transport {
		mu.Lock()
		defer mu.Unlock()
		if t := transports[peer]; t != nil {
			return t
		}
		t := &http.Transport{
			DialTLSContext:        func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx, peer) },
			ForceAttemptHTTP2:     false,
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       60 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
		}
		transports[peer] = t
		return t
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Covey-Gateway")), []byte(token)) != 1 {
			gatewayFail(w, 401, "gateway_token_required", "")
			return
		}
		if r.URL.Path == "/notify" && r.Method == http.MethodPost {
			var req struct {
				server.Notification
				Always bool `json:"always"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
				gatewayFail(w, 400, "invalid_notification", "")
				return
			}
			// Only a person's own alert (--always) passes; agent alerts come through the Agents tab.
			status := "ignored: no agent from the Agents tab is behind this alert"
			if req.Always {
				alerts.submit(req.Notification)
				status = "queued"
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": status})
			return
		}
		rest, ok := strings.CutPrefix(r.URL.Path, "/d/")
		if !ok {
			gatewayFail(w, 404, "not_found", "")
			return
		}
		device, path, _ := strings.Cut(rest, "/")
		acp := path == "agents/v1" || strings.HasPrefix(path, "agents/v1/")
		if acp && device == "local" {
			if agentsAPI == nil {
				gatewayFail(w, 404, "agents_unavailable", "no agent host in this process")
				return
			}
			// The loopback gateway is this device's own app: it may change launch commands.
			http.StripPrefix("/d/local/agents/v1", agentsAPI).ServeHTTP(w, r.WithContext(agents.WithLocal(r.Context())))
			return
		}
		var proxy *httputil.ReverseProxy
		if device == "local" {
			ep, _, err := t3Local(r.Context(), stateDir, s)
			if err != nil {
				code := "agents_unavailable"
				if strings.Contains(err.Error(), "not running") {
					code = "agent_server_unreachable"
				}
				gatewayFail(w, 404, code, err.Error())
				return
			}
			target := "127.0.0.1:" + strconv.Itoa(ep.Port)
			proxy = &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) {
				pr.Out.URL.Scheme, pr.Out.URL.Host, pr.Out.Host = "http", target, target
				pr.Out.URL.Path, pr.Out.URL.RawPath = "/"+path, ""
				pr.Out.Header.Del("X-Covey-Gateway")
				pr.Out.Header.Set("Authorization", "Bearer "+ep.Token)
			}}
		} else {
			if p, err := s.Peer(device); err != nil || p.Status != "paired" {
				gatewayFail(w, 404, "unknown_device", "")
				return
			}
			proxy = &httputil.ReverseProxy{
				Transport: peerTransport(device),
				Rewrite: func(pr *httputil.ProxyRequest) {
					pr.Out.URL.Scheme, pr.Out.URL.Host, pr.Out.Host = "https", "covey.peer", "covey.peer"
					if acp {
						pr.Out.URL.Path = server.AgentsPathPrefix + strings.TrimPrefix(path, "agents/")
					} else {
						pr.Out.URL.Path = server.T3PathPrefix + path
					}
					pr.Out.URL.RawPath = ""
					pr.Out.Header.Del("X-Covey-Gateway")
					pr.Out.Header.Del("Authorization")
					pr.Out.Header.Set("X-Covey-Version", "1")
				},
			}
		}
		proxy.FlushInterval = -1
		proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
			gatewayFail(w, 502, "agent_server_unreachable", err.Error())
		}
		proxy.ServeHTTP(w, r)
	})
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	info, _ := json.Marshal(t3GatewayInfo{URL: "http://" + ln.Addr().String() + "/", Token: token, PID: os.Getpid()})
	if err := writePrivate(filepath.Join(t3Dir(stateDir), "gateway.json"), info); err != nil {
		_ = ln.Close()
		return err
	}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	err = srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
