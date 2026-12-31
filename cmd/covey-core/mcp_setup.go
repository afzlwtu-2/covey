//go:build !slim || agents || mcp

// `covey mcp connect|disconnect|config|key`: gives coding agents Covey's MCP server. Agents that start programs run `covey mcp`; one that needs an address and a key gets both, served on this computer only while a key exists.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"covey/internal/auth"
	"covey/internal/fileutil"
	"covey/internal/mcpgate"
	"covey/internal/mcpreg"
	"covey/internal/selfexe"
	"covey/internal/storage"
)

const (
	mcpUsage = "mcp | mcp connect | mcp disconnect | mcp config | mcp key list|add NAME|remove NAME"
	mcpPort  = 8733
	// A client that went away without saying so.
	mcpSessionIdle = 2 * time.Hour
	mcpSessionsMax = 64
	mcpBodyMax     = 16 << 20
)

func mcpSetupCommand(state string, a []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	switch {
	case len(a) == 1 && a[0] == "config":
		return mcpConfigCommand()
	case len(a) == 1 && a[0] == "connect":
		return mcpConnect(home)
	case len(a) == 1 && a[0] == "disconnect":
		agents, err := mcpgate.Disconnect(home)
		if err != nil {
			return err
		}
		return output(map[string]any{"disconnected": agents})
	case len(a) >= 2 && a[0] == "key":
		return mcpKeyCommand(state, a[1:])
	}
	return errors.New(mcpUsage)
}

// mcpConnect registers Covey's server with every coding agent found here and leaves their other
// servers to start on demand.
func mcpConnect(home string) error {
	cmd, err := coveyCLIPath()
	if err != nil {
		return err
	}
	agents, err := mcpgate.Connect(home, mcpreg.Def{Command: cmd, Args: []string{"mcp"}})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	moved, kept, err := mcpgate.OnDemand(ctx, home, false)
	if err != nil {
		return err
	}
	return output(map[string]any{"connected": agents, "on_demand": moved, "loaded_by_agents": kept})
}

// mcpConfigCommand prints how to add Covey's MCP server to an agent Covey does not know.
func mcpConfigCommand() error {
	cmd, err := coveyCLIPath()
	if err != nil {
		return err
	}
	server := map[string]any{"command": cmd, "args": []string{"mcp"}}
	return output(map[string]any{
		"command": cmd, "args": []string{"mcp"},
		"json":   map[string]any{"mcpServers": map[string]any{"covey": server}},
		"vscode": map[string]any{"servers": map[string]any{"covey": map[string]any{"type": "stdio", "command": cmd, "args": []string{"mcp"}}}},
		"toml":   "[mcp_servers.covey]\ncommand = \"" + cmd + "\"\nargs = [\"mcp\"]\n",
		"claude": "claude mcp add --scope user covey -- " + cmd + " mcp",
		"note":   "`covey mcp connect` does this for Claude Code, Codex, Qwen Code, Gemini CLI and Antigravity.",
	})
}

// --- keys ---

type mcpKey struct {
	Name    string `json:"name"`
	Hash    string `json:"hash"` // SHA-256 of the key, which is shown once and not kept
	Created int64  `json:"created"`
	Used    int64  `json:"used,omitempty"`
}

type mcpKeys struct {
	Port int      `json:"port"`
	Keys []mcpKey `json:"keys"`
}

func mcpKeysFile(state string) string { return filepath.Join(state, "mcp", "keys.json") }

func readMCPKeys(state string) (mcpKeys, error) {
	k := mcpKeys{Port: mcpPort}
	b, err := os.ReadFile(mcpKeysFile(state))
	if errors.Is(err, os.ErrNotExist) {
		return k, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &k)
	}
	return k, err
}

var mcpKeysMu sync.Mutex

func editMCPKeys(state string, edit func(*mcpKeys) error) error {
	mcpKeysMu.Lock()
	defer mcpKeysMu.Unlock()
	k, err := readMCPKeys(state)
	if err != nil {
		return err
	}
	if err = edit(&k); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(k, "", " ")
	if err = os.MkdirAll(filepath.Dir(mcpKeysFile(state)), 0o700); err != nil {
		return err
	}
	return fileutil.WriteAtomic(mcpKeysFile(state), b, 0o600)
}

var mcpKeyName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._-]{0,39}$`)

func mcpKeyCommand(state string, a []string) error {
	switch {
	case len(a) == 1 && a[0] == "list":
		k, err := readMCPKeys(state)
		if err != nil {
			return err
		}
		rows := []map[string]any{}
		for _, x := range k.Keys {
			rows = append(rows, map[string]any{"name": x.Name, "created": x.Created, "used": x.Used})
		}
		return output(map[string]any{"keys": rows, "url": mcpURL(k.Port)})
	case len(a) == 2 && a[0] == "add":
		name := strings.TrimSpace(a[1])
		if !mcpKeyName.MatchString(name) {
			return errors.New("name the agent the key is for (letters, digits and spaces, at most 40)")
		}
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return err
		}
		key, port := "covey_"+hex.EncodeToString(raw), 0
		if err := editMCPKeys(state, func(k *mcpKeys) error {
			if slices.ContainsFunc(k.Keys, func(x mcpKey) bool { return strings.EqualFold(x.Name, name) }) {
				return fmt.Errorf("there is a key called %q already; remove it first", name)
			}
			k.Keys = append(k.Keys, mcpKey{Name: name, Hash: keyHash(key), Created: time.Now().Unix()})
			port = k.Port
			return nil
		}); err != nil {
			return err
		}
		touchAgentWake(state, agentWakeModules)
		server := map[string]any{"type": "http", "url": mcpURL(port), "headers": map[string]string{"Authorization": "Bearer " + key}}
		return output(map[string]any{"name": name, "key": key, "url": mcpURL(port),
			"json": map[string]any{"mcpServers": map[string]any{"covey": server}}, "vscode": map[string]any{"servers": map[string]any{"covey": server}}})
	case len(a) == 2 && a[0] == "remove":
		if err := editMCPKeys(state, func(k *mcpKeys) error {
			n := len(k.Keys)
			k.Keys = slices.DeleteFunc(k.Keys, func(x mcpKey) bool { return strings.EqualFold(x.Name, a[1]) })
			if len(k.Keys) == n {
				return fmt.Errorf("there is no key called %q", a[1])
			}
			return nil
		}); err != nil {
			return err
		}
		touchAgentWake(state, agentWakeModules)
		return output(map[string]string{"removed": a[1]})
	}
	return errors.New(mcpUsage)
}

func mcpURL(port int) string { return fmt.Sprintf("http://127.0.0.1:%d/mcp", port) }

func keyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// --- serving them ---

// mcpKeyServer answers agents that connect with a key (streamable HTTP, loopback only).
type mcpKeyServer struct {
	ctx   context.Context
	state string
	store *storage.Store
	id    *auth.Identity
	route func() (string, string)
	exe   string

	mu       sync.Mutex
	sessions map[string]*mcpKeySession
}

type mcpKeySession struct {
	*mcpSession
	key  string // hash: a session belongs to the key that opened it
	used time.Time
	end  context.CancelFunc

	mu      sync.Mutex
	waiting map[string]chan any
}

func mcpKeysWanted(state string, s *storage.Store) bool {
	if !s.ModuleEnabled("mcp") {
		return false
	}
	k, err := readMCPKeys(state)
	return err == nil && len(k.Keys) > 0
}

func serveMCPKeys(e *agentEnv) func() {
	if directAgent() {
		return nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		superviseModule(e.ctx, e.store, func() bool { return mcpKeysWanted(e.state, e.store) }, nil, func(ctx context.Context) <-chan struct{} {
			end := make(chan struct{})
			go func() {
				defer close(end)
				k, err := readMCPKeys(e.state)
				var ln net.Listener
				if err == nil {
					ln, err = net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", k.Port))
				}
				if err != nil {
					fmt.Fprintln(os.Stderr, "agents with a key cannot connect:", err)
					<-ctx.Done()
					return
				}
				exe, _ := selfexe.Path()
				srv := &mcpKeyServer{ctx: ctx, state: e.state, store: e.store, id: e.id, route: e.route, exe: exe, sessions: map[string]*mcpKeySession{}}
				hs := &http.Server{Handler: srv, ReadHeaderTimeout: 10 * time.Second}
				context.AfterFunc(ctx, func() { _ = hs.Close() })
				_ = hs.Serve(ln)
				srv.close()
			}()
			return end
		})
	}()
	return func() { <-done }
}

// key finds the key a request carries.
func (s *mcpKeyServer) key(r *http.Request) (mcpKey, bool) {
	given, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return mcpKey{}, false
	}
	k, err := readMCPKeys(s.state)
	if err != nil {
		return mcpKey{}, false
	}
	hash := []byte(keyHash(strings.TrimSpace(given)))
	for _, x := range k.Keys {
		if subtle.ConstantTimeCompare(hash, []byte(x.Hash)) == 1 {
			return x, true
		}
	}
	return mcpKey{}, false
}

// local refuses web pages: a browser names its origin, and a rebound name shows in Host.
func local(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if host != "localhost" && !net.ParseIP(host).IsLoopback() {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && (u.Scheme == "vscode-webview" || u.Scheme == "vscode-file")
}

func (s *mcpKeyServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !local(r) {
		http.Error(w, "only programs on this computer may connect", http.StatusForbidden)
		return
	}
	key, ok := s.key(r)
	if !ok {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "a key from Covey is needed (covey mcp key add NAME)", http.StatusUnauthorized)
		return
	}
	if r.URL.Path != "/mcp" {
		http.NotFound(w, r)
		return
	}
	id := r.Header.Get("Mcp-Session-Id")
	switch r.Method {
	case http.MethodDelete:
		s.drop(id, key.Hash)
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodPost:
	default:
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "this server sends no events", http.StatusMethodNotAllowed)
		return
	}
	var m rpcMsg
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, mcpBodyMax)).Decode(&m) != nil || m.Method == "" && len(m.ID) == 0 {
		http.Error(w, "send one JSON-RPC message", http.StatusBadRequest)
		return
	}
	var sess *mcpKeySession
	if m.Method == "initialize" {
		folder := r.URL.Query().Get("folder")
		if !filepath.IsAbs(folder) {
			folder, _ = os.UserHomeDir()
		}
		var err error
		if id, sess, err = s.open(key, folder); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Mcp-Session-Id", id)
	} else if sess = s.find(id, key.Hash); sess == nil {
		http.Error(w, "the session ended; initialize again", http.StatusNotFound)
		return
	}
	if len(m.ID) == 0 {
		sess.handle(m)
		w.WriteHeader(http.StatusAccepted)
		return
	}
	ch, taken := sess.expect(string(m.ID))
	if !taken {
		http.Error(w, "this id is in use", http.StatusBadRequest)
		return
	}
	defer sess.forget(string(m.ID))
	go sess.handle(m)
	select {
	case v := <-ch:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	case <-r.Context().Done():
		p, _ := json.Marshal(map[string]any{"requestId": m.ID})
		sess.handle(rpcMsg{Method: "notifications/cancelled", Params: p})
	case <-sess.ctx.Done():
		http.Error(w, "the session ended", http.StatusNotFound)
	}
}

func (s *mcpKeyServer) open(key mcpKey, folder string) (string, *mcpKeySession, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	id := hex.EncodeToString(raw)
	ctx, cancel := context.WithCancel(s.ctx)
	e := &mcpEnv{state: s.state, store: s.store, id: s.id, exe: s.exe, route: s.route, byKey: true, folder: folder,
		browsers: &mcpBrowsers{open: map[string]*mcpBrowser{}}, ports: &mcpPorts{}}
	sess := &mcpKeySession{key: key.Hash, used: time.Now(), end: cancel, waiting: map[string]chan any{}}
	sess.mcpSession = newMCPSession(ctx, e, sess.answer)
	s.mu.Lock()
	var old []*mcpKeySession
	for k, x := range s.sessions {
		if time.Since(x.used) > mcpSessionIdle {
			old = append(old, x)
			delete(s.sessions, k)
		}
	}
	full := len(s.sessions) >= mcpSessionsMax
	if !full {
		s.sessions[id] = sess
	}
	s.mu.Unlock()
	for _, x := range old {
		x.finish()
	}
	if full {
		cancel()
		return "", nil, errors.New("too many agents are connected")
	}
	_ = editMCPKeys(s.state, func(k *mcpKeys) error {
		for i := range k.Keys {
			if k.Keys[i].Hash == key.Hash {
				k.Keys[i].Used = time.Now().Unix()
			}
		}
		return nil
	})
	return id, sess, nil
}

func (s *mcpKeyServer) find(id, key string) *mcpKeySession {
	s.mu.Lock()
	defer s.mu.Unlock()
	x := s.sessions[id]
	if x == nil || x.key != key {
		return nil
	}
	x.used = time.Now()
	return x
}

func (s *mcpKeyServer) drop(id, key string) {
	if x := s.find(id, key); x != nil {
		s.mu.Lock()
		delete(s.sessions, id)
		s.mu.Unlock()
		x.finish()
	}
}

func (s *mcpKeyServer) close() {
	s.mu.Lock()
	all := s.sessions
	s.sessions = map[string]*mcpKeySession{}
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, x := range all {
		wg.Go(x.finish)
	}
	wg.Wait()
}

func (x *mcpKeySession) finish() {
	x.end()
	x.wg.Wait()
	x.e.close()
}

func (x *mcpKeySession) expect(id string) (chan any, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.waiting[id] != nil {
		return nil, false
	}
	ch := make(chan any, 1)
	x.waiting[id] = ch
	return ch, true
}

func (x *mcpKeySession) forget(id string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	delete(x.waiting, id)
}

// answer gives a reply to the request that waits for it.
func (x *mcpKeySession) answer(v any) {
	m, _ := v.(map[string]any)
	id, _ := m["id"].(json.RawMessage)
	x.mu.Lock()
	ch := x.waiting[string(id)]
	x.mu.Unlock()
	if ch != nil {
		select {
		case ch <- v:
		default:
		}
	}
}
