//go:build !slim || agents || mcp

// The operating device's side of operator grants in the agent: issuing a token when this device sends a chat on another device a message, and serving that device's localhost ports here (port_expose) over agent SSH until the grant ends.
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"covey/internal/agentchat"
	"covey/internal/browserhost"
	"covey/internal/opgrant"
	"covey/internal/server"
)

// exposer serves paired devices' localhost ports on this device's 127.0.0.1.
type exposer struct {
	// dial opens an agent SSH stream to a peer (set once the agent knows its routes).
	dial func(ctx context.Context, peer string) (net.Conn, error)
	mu   sync.Mutex
	list map[string]*exposedPort // peer + "/" + remote port
}

type exposedPort struct {
	server.ExposedPort
	ln    net.Listener
	fwd   *portForwarder
	timer *time.Timer
	stop  context.CancelFunc
}

func newExposer() *exposer { return &exposer{list: map[string]*exposedPort{}} }

func exposeKey(peer string, remote int) string { return peer + "/" + strconv.Itoa(remote) }

// Expose serves peer's 127.0.0.1:remote on 127.0.0.1:port here (another free port when that
// one is taken) until until, and returns the port used.
func (e *exposer) Expose(ctx context.Context, peer string, port, remote int, until time.Time) (int, error) {
	if e.dial == nil {
		return 0, errors.New("the agent is still starting")
	}
	if port == 0 {
		port = remote
	}
	e.mu.Lock()
	if x := e.list[exposeKey(peer, remote)]; x != nil {
		x.Until = until.UnixMilli()
		x.timer.Reset(time.Until(until))
		e.mu.Unlock()
		return x.Port, nil
	}
	e.mu.Unlock()
	fctx, stop := context.WithCancel(context.Background())
	f := &portForwarder{dial: func(ctx context.Context) (net.Conn, error) { return e.dial(ctx, peer) },
		remote: net.JoinHostPort("127.0.0.1", strconv.Itoa(remote))}
	if _, err := f.sshClient(ctx); err != nil {
		stop()
		return 0, fmt.Errorf("cannot open a terminal connection to that device (this device needs its Terminal and commands): %w", err)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			stop()
			return 0, err
		}
	}
	x := &exposedPort{ExposedPort: server.ExposedPort{Peer: peer, Port: ln.Addr().(*net.TCPAddr).Port, RemotePort: remote, Until: until.UnixMilli()},
		ln: ln, fwd: f, stop: stop}
	x.timer = time.AfterFunc(time.Until(until), func() { _ = e.Unexpose(peer, x.Port) })
	e.mu.Lock()
	e.list[exposeKey(peer, remote)] = x
	e.mu.Unlock()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(fctx, c)
		}
	}()
	fmt.Fprintf(os.Stderr, "{\"operate_expose\":%q,\"port\":%d,\"remote_port\":%d}\n", shortID(peer), x.Port, remote)
	return x.Port, nil
}

// Exposed lists peer's ports served here.
func (e *exposer) Exposed(peer string) []server.ExposedPort {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []server.ExposedPort{}
	for _, x := range e.list {
		if peer == "" || x.Peer == peer {
			out = append(out, x.ExposedPort)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out
}

// Unexpose stops serving one of peer's ports (by the local port; 0 stops all of them).
func (e *exposer) Unexpose(peer string, port int) error {
	e.mu.Lock()
	var stop []*exposedPort
	for k, x := range e.list {
		if x.Peer == peer && (port == 0 || x.Port == port) {
			stop = append(stop, x)
			delete(e.list, k)
		}
	}
	e.mu.Unlock()
	if len(stop) == 0 && port != 0 {
		return fmt.Errorf("port %d is not served here for that device", port)
	}
	for _, x := range stop {
		x.timer.Stop()
		_ = x.ln.Close()
		x.stop()
		x.fwd.mu.Lock()
		if x.fwd.client != nil {
			_ = x.fwd.client.Close()
		}
		x.fwd.mu.Unlock()
	}
	return nil
}

// operateHooks connects the peer server's operate routes to this agent.
func operateHooks(state string, grants *opgrant.Store, ex *exposer) *server.OperateHooks {
	return &server.OperateHooks{
		Grants: grants,
		Browser: func(ctx context.Context, opts url.Values) (string, error) {
			return browserhost.EndpointWith(ctx, state, browserOptions(opts))
		},
		Profiles: func() any { return browserhost.Profiles() },
		BrowserDone: func(opts url.Values) {
			browserhost.MarkUsed(state)
			if o := browserOptions(opts); o.Accounts && o.Browser == "firefox" {
				firefoxWriteBack.after(state, 20*time.Second)
			}
		},
		Expose:   ex.Expose,
		Exposed:  ex.Exposed,
		Unexpose: ex.Unexpose,
	}
}

// operatorGrantFor issues the token sent with this device's messages to a chat on peer, or ""
// when the owner lets agents use nothing here. Scopes turned off since apply to older grants
// at once.
func operatorGrantFor(grants *opgrant.Store, mgr *agentchat.Manager) func(peer, path string) string {
	return func(peer, path string) string {
		if grants == nil || mgr == nil {
			return ""
		}
		scopes, ttl := mgr.OperatorScopes()
		grants.Limit(scopes)
		if len(scopes) == 0 {
			return ""
		}
		chat := ""
		if rest, ok := strings.CutPrefix(path, agentchat.Prefix+"/sessions/"); ok {
			chat, _, _ = strings.Cut(rest, "/")
		}
		token, _, err := grants.Issue(peer, chat, scopes, ttl)
		if err != nil {
			return ""
		}
		return token
	}
}

// grantedPath reports the chat requests that carry a grant: starting a chat and sending one a
// message.
func grantedPath(method, path string) bool {
	if method != "POST" {
		return false
	}
	if path == agentchat.Prefix+"/sessions" {
		return true
	}
	rest, ok := strings.CutPrefix(path, agentchat.Prefix+"/sessions/")
	return ok && strings.HasSuffix(rest, "/prompt") && strings.Count(rest, "/") == 1
}

// browserOptions reads a browser tunnel's or CLI's options (accounts, visible, browser, profile).
func browserOptions(q url.Values) browserhost.Options {
	return browserhost.Options{Accounts: q.Get("accounts") == "1", Visible: q.Get("visible") == "1",
		Browser: q.Get("browser"), Profile: q.Get("profile")}
}

// browserQuery is the inverse of browserOptions ("" for Covey's clean headless browser).
func browserQuery(o browserhost.Options) string {
	q := url.Values{}
	if o.Accounts {
		q.Set("accounts", "1")
	}
	if o.Visible {
		q.Set("visible", "1")
	}
	if o.Browser != "" {
		q.Set("browser", o.Browser)
	}
	if o.Profile != "" {
		q.Set("profile", o.Profile)
	}
	return q.Encode()
}

// firefoxWriteBack writes cookies an agent's Firefox-backed session refreshed back to Firefox
// once its tunnels have been quiet for a while (each CDP request is its own tunnel).
var firefoxWriteBack debouncer

type debouncer struct {
	mu sync.Mutex
	t  *time.Timer
}

func (d *debouncer) after(state string, wait time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.t != nil {
		d.t.Stop()
	}
	d.t = time.AfterFunc(wait, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = browserhost.SyncFirefox(ctx, state)
	})
}
