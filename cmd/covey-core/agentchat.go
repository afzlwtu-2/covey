//go:build !slim || agents || mcp

// Agent chats in the Covey agent: the chat manager with the device's agent environment (login shell on Linux, Termux on Android), the app's private socket STATE/chat.sock with a /peer/<id>/ proxy to paired devices, and `covey chat`.
package main

import (
	"bufio"
	"bytes"
	"context"
	gwsocket "covey/internal/netgw/socket"
	"covey/internal/opgrant"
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
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"covey/internal/agentchat"
	"covey/internal/agentwatch"
	"covey/internal/alerts"
	"covey/internal/bootstrap"
	"covey/internal/fileutil"
	"covey/internal/netgw"
	"covey/internal/peerlink"
	"covey/internal/storage"
	"covey/internal/toolupdate"
)

const chatUsage = `chat [get] PATH                 GET from this device's chat API (for example /v1/chat)
chat post PATH [JSON|-]          POST a JSON body (an argument, - for stdin, {} if none)
chat delete PATH
chat use AGENT [NAME]            the sign-in new terminals use for claude, codex or agy (none: the default)
chat import-aisw                 copy aisw's profiles into Covey's sign-ins
chat loop-done [REASON]          from an agent in a looping chat: nothing is left, stop and call the owner
PATH may start with /peer/<device>/ to reach a paired device`

// newChatManager creates the agent's chat manager.
func newChatManager(state string) *agentchat.Manager {
	m := agentchat.NewManager(state, chatLauncher(state))
	m.OnAttention = func(a agentchat.Attention) { chatAlert(state, a) }
	m.OnNotice = func(n agentchat.Notice) { chatNotice(state, n) }
	m.OnResolved = func(info agentchat.Info) { chatResolved(state, info) }
	m.OnLocalResolved = func(info agentchat.Info) { chatResolvedLocal(state, info) }
	m.OnActivity = agentActivity.kickBusy
	agentActivity.setBusyCheck(m.HasWorking)
	return m
}

// chatAlert tells the owner a chat needs them or finished, the way terminal agents' hooks do:
// a notification here (Android's inbox, a Linux desktop notification) and an alert to the
// devices subscribed to this one's agents. Nothing is sent while a client shows the chat, and
// only this device is told while its owner is using the app here. Each chat keeps one
// notification: a newer alert replaces it, and chatResolved clears it once answered anywhere.
func chatAlert(state string, a agentchat.Attention) {
	operator := a.OperatorTarget()
	mobileAction := runtime.GOOS == "android" && a.Waiting
	if a.Watched && operator == "" && !mobileAction && a.Request != "secret" {
		if a.Waiting && a.Here {
			// The chat is in front but the owner may be reading another window or typing:
			// one chime for a question or approval, without a notification (owner, 2026-12-19).
			watchedChatChime(state)
		}
		return
	}
	kind := alerts.KindDone
	switch {
	case a.Waiting:
		switch a.Request {
		case agentchat.RequestPermission:
			kind = alerts.KindApproval
		case agentchat.RequestQuestion:
			kind = alerts.KindQuestion
		default:
			kind = alerts.KindAttention
		}
	case a.Failed:
		kind = alerts.KindFailed
	}
	host, _ := os.Hostname()
	title := a.Info.ProviderName
	if t := strings.TrimSpace(a.Title); t != "" {
		title += ": " + t
	}
	body := a.Body
	if a.Waiting && len(a.Questions) > 0 {
		// The title is one short line, so the question itself is the text, in full.
		title = a.Info.ProviderName + " asks"
		if len(a.Questions) == 1 && a.Questions[0].Header != "" {
			title += ": " + a.Questions[0].Header
		}
		body = ""
		for _, q := range a.Questions {
			body = strings.TrimSpace(body + "\n" + q.Question)
		}
	}
	alert := alerts.Alert{
		ID:     alerts.NewID(),
		Title:  title,
		Body:   body,
		Kind:   kind,
		Source: chatAlertSource,
		Host:   host,
		Cwd:    a.Info.Cwd,
		Chat:   a.Info.ID,
		At:     time.Now().UnixMilli(),
	}
	if !a.Waiting {
		// A reply on a finished or failed chat's notification is its next message.
		alert.Agent = agentchat.ChatAgent(a.Info.ID)
	}
	if a.Waiting && a.RequestID != "" {
		// Buttons and a reply on the notification answer the chat (agentchat.AlertAnswer).
		alert.Agent = agentchat.AlertAgent(a.Info.ID, a.RequestID)
		for i, label := range agentchat.AlertOptions(a.Choices, a.Questions) {
			alert.Options = append(alert.Options, alerts.Option{Key: fmt.Sprint(i + 1), Label: label})
		}
	}
	// Local activity takes precedence over the normal subscription list.
	// A pending question or approval must still reach the operator, and a credential
	// PIN prompt goes to every device subscribed to the chat so any of them can enter it.
	here, away := chatAlertDestinations(a, operator, mobileAction)
	if a.Request == "secret" && a.Watched && a.Here && !here && !mobileAction {
		watchedChatChime(state)
	}
	sendChatAlert(state, alert, here, away)
}

func chatAlertDestinations(a agentchat.Attention, operator string, mobileAction bool) (bool, []string) {
	here, away := chatTargets(a.Info)
	if !a.Waiting && a.Here {
		// Another chat is in front here. Keep completions local unless
		// this chat is already visible or its alerts are muted.
		return !a.Watched && (here || len(away) > 0), nil
	}
	if a.Waiting {
		if operator != "" && !slices.Contains(away, operator) {
			away = append(away, operator)
		} else if operator == "" {
			here = true
		}
	}
	if a.Watched || a.Here {
		if a.Request != "secret" {
			// The owner is at this device (or a client shows the chat): the other devices stay
			// quiet, except a remote operator that still has to answer.
			away = nil
			if operator != "" {
				away = []string{operator}
			}
		}
		// Android plays the chime through its notification channel, including
		// for questions and PIN requests in the chat currently on screen.
		// On desktop, a PIN prompt when the owner is not actively here (!a.Here)
		// still alerts locally even if a client poll is open.
		here = here && (!a.Watched || (a.Request == "secret" && !a.Here && operator == "") || mobileAction && a.Here && operator == "")
	}
	return here, away
}

// watchedChatChime plays the chat chime once on this device (a desktop; Android's app has
// its own notification path). A variable for tests.
var watchedChatChime = desktopChimeOnce

// chatTargets splits a chat's alert subscribers into this device and paired devices.
func chatTargets(info agentchat.Info) (here bool, away []string) {
	for _, d := range info.AlertDevices() {
		if d == agentchat.SelfDevice {
			here = true
		} else {
			away = append(away, d)
		}
	}
	return here, away
}

// sendChatAlert shows an alert here when here is set and sends it to the away devices only.
func sendChatAlert(state string, alert alerts.Alert, here bool, away []string) {
	if len(away) > 0 {
		out := alert
		out.To, out.OnlyTo = away, true
		_, _ = alerts.Queue(state, out.Sanitize())
	}
	if here {
		showChatAlert(state, alert.Sanitize(), false)
	}
}

// chatResolved clears a chat's notifications on every device once it was answered or
// continued, here or from another device, so no stale question is left to answer.
func chatResolved(state string, info agentchat.Info) {
	host, _ := os.Hostname()
	title := info.ProviderName
	if t := strings.TrimSpace(info.Title); t != "" {
		title += ": " + t
	}
	_, away := chatTargets(info)
	if info.Origin != "" && !slices.Contains(away, info.Origin) {
		away = append(away, info.Origin) // the operator that was told (resolved() sets it)
	}
	// Always clear locally (here=true) in case this desktop alerted even when not subscribed.
	sendChatAlert(state, alerts.Alert{
		ID: alerts.NewID(), Title: title, Body: "Answered", Kind: alerts.KindClear,
		Source: chatAlertSource, Host: host, Chat: info.ID, At: time.Now().UnixMilli(),
	}, true, away)
}

// chatResolvedLocal clears this device's notification and Linux tray attention badge
// without sending a network alert when no other device was notified.
func chatResolvedLocal(state string, info agentchat.Info) {
	host, _ := os.Hostname()
	title := info.ProviderName
	if t := strings.TrimSpace(info.Title); t != "" {
		title += ": " + t
	}
	sendChatAlert(state, alerts.Alert{
		ID: alerts.NewID(), Title: title, Body: "Answered", Kind: alerts.KindClear,
		Source: chatAlertSource, Host: host, Chat: info.ID, At: time.Now().UnixMilli(),
	}, true, nil)
}

// desktopAlertAsync runs desktopAlert off the caller's path; tests run it synchronously so
// state writes finish before t.TempDir cleanup.
var desktopAlertAsync = func(state string, alert alerts.Alert) {
	go desktopAlert(state, alert)
}

// showChatAlert notifies this device and, when share is set, the devices subscribed to it.
func showChatAlert(state string, alert alerts.Alert, share bool) {
	if share {
		_, _ = alerts.Queue(state, alert)
	}
	switch runtime.GOOS {
	case "android":
		_, _ = alerts.Receive(state, alert)
	case "linux":
		desktopAlertAsync(state, alert)
	}
}

// chatNotice tells the owner about a refilled limit, a stopped loop, a failover or a warm-up.
// Refills and stopped loops ring even while a client shows the chats: they happen outside a turn.
func chatNotice(state string, n agentchat.Notice) {
	kind := alerts.KindInfo
	switch n.Kind {
	case agentchat.NoticeLoop:
		kind = alerts.KindDone
	case agentchat.NoticeFailover:
		kind = alerts.KindFailed
	case agentchat.NoticeWarmup:
		// Quiet: the keeper's bookkeeping, visible in Accounts & limits.
		return
	}
	if n.Urgent {
		kind = alerts.KindAttention
	}
	host, _ := os.Hostname()
	alert := alerts.Alert{ID: alerts.NewID(), Title: n.Title, Body: n.Body, Kind: kind, Source: chatAlertSource, Host: host, At: time.Now().UnixMilli()}
	if n.Chat != nil {
		alert.Cwd = n.Chat.Cwd
		alert.Chat = n.Chat.ID
		here, away := chatAlertDestinations(agentchat.Attention{Info: *n.Chat, Here: n.Here}, "", false)
		sendChatAlert(state, alert, here, away)
		return
	}
	showChatAlert(state, alert.Sanitize(), true)
}

// chatAlertSource marks alerts from agent chats, which open the Agents tab instead of a terminal.
const chatAlertSource = "chat"

// chatLauncher runs agents the way a terminal on this device would.
func chatLauncher(state string) *agentchat.Launcher {
	if runtime.GOOS == "android" {
		return &agentchat.Launcher{
			NetworkState: state,
			Env: func() []string {
				_, _, _, env, err := bootstrap.PrepareLocalTerminalEnvironment(state, "sh")
				if err != nil {
					return []string{"PATH=/system/bin"}
				}
				// Agents never update themselves in the background (Covey's updates do it).
				return append(env, toolupdate.HoldEnv()...)
			},
			Shell:       termuxShell(state),
			BeforeStart: holdToolStamps(state),
		}
	}
	return &agentchat.Launcher{NetworkState: state, Env: func() []string {
		// Agents never update themselves in the background (Covey's updates do it).
		return append(loginEnvironment(), toolupdate.HoldEnv()...)
	}, Shell: "/bin/sh", BeforeStart: holdToolStamps(state)}
}

// holdToolStamps renews a CLI's update-check stamp right before Covey starts it, since some
// CLIs ignore their hold variable (Antigravity updated itself during limit readings).
func holdToolStamps(state string) func(env []string, program string) {
	return func(env []string, program string) {
		home := ""
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, "HOME="); ok {
				home = v
			}
		}
		toolupdate.HoldStampsBefore(state, home, program)
	}
}

func termuxShell(state string) string {
	// STATE is <data>/files/covey; Termux's prefix is <data>/files/usr.
	sh := filepath.Join(filepath.Dir(filepath.Clean(state)), "usr", "bin", "sh")
	if st, err := os.Stat(sh); err == nil && !st.IsDir() {
		return sh
	}
	return "/system/bin/sh"
}

// loginEnvironment is the user's login-shell environment, so agents find the same PATH, API
// settings and tools as in a terminal even though the agent runs as a systemd service.
func loginEnvironment() []string {
	env := os.Environ()
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = passwdShell()
	}
	if shell != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		const marker = "__COVEY_ENV__"
		cmd := exec.CommandContext(ctx, shell, "-l", "-c", "printf '\\n"+marker+"\\n'; env -0")
		cmd.Stdin = nil
		if out, err := cmd.Output(); err == nil {
			if i := bytes.Index(out, []byte(marker+"\n")); i >= 0 {
				var login []string
				for _, kv := range bytes.Split(out[i+len(marker)+1:], []byte{0}) {
					if s := string(kv); strings.Contains(s, "=") && !strings.HasPrefix(s, "_=") && !strings.HasPrefix(s, "SHLVL=") {
						login = append(login, s)
					}
				}
				if len(login) > 3 {
					// Keep the session's own variables the login shell does not set.
					have := map[string]bool{}
					for _, kv := range login {
						k, _, _ := strings.Cut(kv, "=")
						have[k] = true
					}
					for _, kv := range env {
						k, _, _ := strings.Cut(kv, "=")
						if !have[k] {
							login = append(login, kv)
						}
					}
					env = login
				}
			}
		}
	}
	return withUserBins(env)
}

// withUserBins adds the usual per-user program folders that exist but are missing from PATH.
func withUserBins(env []string) []string {
	home, _ := os.UserHomeDir()
	path := ""
	idx := -1
	for i, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path, idx = v, i
		}
	}
	parts := filepath.SplitList(path)
	seen := map[string]bool{}
	for _, p := range parts {
		seen[p] = true
	}
	for _, d := range []string{".local/bin", "bin", ".npm-global/bin", ".bun/bin", ".cargo/bin", "go/bin", ".deno/bin"} {
		p := filepath.Join(home, d)
		if st, err := os.Stat(p); err == nil && st.IsDir() && !seen[p] {
			parts = append(parts, p)
			seen[p] = true
		}
	}
	for _, p := range []string{"/usr/local/bin", "/usr/bin", "/bin"} {
		if !seen[p] {
			parts = append(parts, p)
		}
	}
	kv := "PATH=" + strings.Join(parts, string(os.PathListSeparator))
	if idx >= 0 {
		env[idx] = kv
	} else {
		env = append(env, kv)
	}
	return env
}

func passwdShell() string {
	f, err := os.Open("/etc/passwd")
	if err != nil {
		return ""
	}
	defer f.Close()
	uid := fmt.Sprint(os.Getuid())
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Split(sc.Text(), ":")
		if len(fields) >= 7 && fields[2] == uid {
			return fields[6]
		}
	}
	return ""
}

// runChatSocket serves the chat API to the app on STATE/chat.sock until ctx ends. Paths under
// /peer/<device>/ go to that paired device over mTLS (direct routes first, then the relay).
func runChatSocket(ctx context.Context, state string, local http.Handler, s *storage.Store, dial routedPeerDialer, upgrade directWatcher, grant func(peer, path string) string) {
	path := chatSocket(state)
	// Wait briefly for a stopping predecessor to close chat.sock during an Android or
	// systemd restart instead of giving up permanently on the first busy probe.
	inUse := false
	for attempt := 0; attempt < 20; attempt++ {
		c, err := gwsocket.DialTimeout("unix", path, 500*time.Millisecond)
		if err != nil {
			inUse = false
			break
		}
		_ = c.Close()
		inUse = true
		select {
		case <-ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
	if inUse {
		// Another live agent with this state serves chats; never take its socket.
		fmt.Fprintln(os.Stderr, `{"chat_socket":"in use by another agent"}`)
		return
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		fmt.Fprintln(os.Stderr, `{"chat_socket":"`+err.Error()+`"}`)
		return
	}
	if ul, ok := ln.(*net.UnixListener); ok {
		// Remove the path ourselves only if it is still this listener's socket, so a
		// stopping agent can never unlink a newer replacement agent's chat.sock.
		ul.SetUnlinkOnClose(false)
	}
	_ = os.Chmod(path, 0o600)
	sockInfo, sockErr := os.Stat(path)
	// The route each paired device's chats are reached by, for the chat screen's link chip.
	chatLinks := &peerlink.Recorder{StateDir: state, Service: peerlink.ServiceChat, PID: os.Getpid()}
	defer chatLinks.Release()
	chatDial := func(ctx context.Context, id string) (net.Conn, string, error) {
		return dial(netgw.WithFeature(withLinkRecorder(ctx, chatLinks), "chat"), id)
	}
	proxies := &peerProxies{state: state, dial: chatDial, store: s, m: map[string]*httputil.ReverseProxy{}, ctx: ctx, upgrade: upgrade, grant: grant}
	proxies.followNetwork()
	snap := newChatSnapshot(state)
	paired := func(id string) bool {
		p, err := s.Peer(id)
		return err == nil && p.Status == "paired"
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s != nil && !s.ModuleEnabled("agents") {
				http.NotFound(w, r)
				return
			}
			if rest, ok := strings.CutPrefix(r.URL.Path, "/peer/"); ok {
				peer, sub, _ := strings.Cut(rest, "/")
				r2 := r.Clone(r.Context())
				r2.URL.Path, r2.URL.RawPath = "/"+sub, ""
				snap.wrap(peer, func(w http.ResponseWriter, _ *http.Request) { proxies.serve(w, r, peer, "/"+sub) })(w, r2)
				return
			}
			r.Header.Del(agentchat.PeerHeader) // only the mTLS server says a request came from a peer
			r.Header.Del(agentchat.HubAccessHeader)
			if r.Method == http.MethodGet && r.URL.Path == snapshotPath {
				snap.serve(w, paired)
				return
			}
			snap.wrap("", local.ServeHTTP)(w, r)
		}),
		ReadHeaderTimeout: 10 * time.Second,
		// Without it Go closes idle connections after ReadHeaderTimeout, sooner than the app
		// stops reusing them, and a request on a closed one showed "Reconnecting…".
		IdleTimeout: 2 * time.Minute,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		snap.save()
		if sockErr == nil {
			if cur, err := os.Stat(path); err == nil && os.SameFile(sockInfo, cur) {
				_ = os.Remove(path)
			}
		}
	}()
	_ = srv.Serve(ln)
}

type peerProxies struct {
	state    string
	dial     routedPeerDialer
	store    *storage.Store
	mu       sync.Mutex
	m        map[string]*httputil.ReverseProxy
	conns    map[*proxyConn]struct{}
	lanEpoch uint64
	// ctx and upgrade watch for a direct route while a peer's chats ride the relay.
	ctx      context.Context
	upgrade  directWatcher
	watching map[string]bool
	// grant issues the operator grant sent with this device's messages to a peer's chat.
	grant func(peer, path string) string
}

// directWatcher waits until a direct route to peer answers (true), or ctx ends or keep
// reports false.
type directWatcher func(ctx context.Context, peer string, keep func() bool) bool

// proxyConn is a connection to a peer's chat API that a network change can close.
type proxyConn struct {
	net.Conn
	p     *peerProxies
	peer  string
	relay bool
	once  sync.Once
}

func (c *proxyConn) Close() error {
	c.once.Do(func() {
		c.p.mu.Lock()
		delete(c.p.conns, c)
		c.p.mu.Unlock()
	})
	return c.Conn.Close()
}

func (p *peerProxies) dialTracked(ctx context.Context, id string) (net.Conn, error) {
	p.mu.Lock()
	epoch := p.lanEpoch
	p.mu.Unlock()
	conn, ep, err := p.dial(ctx, id)
	if err != nil {
		return nil, err
	}
	c := &proxyConn{Conn: conn, p: p, peer: id, relay: ep == relayEndpoint}
	p.mu.Lock()
	if epoch != p.lanEpoch {
		p.mu.Unlock()
		_ = conn.Close()
		return nil, errors.New("the network changed while connecting")
	}
	if p.conns == nil {
		p.conns = map[*proxyConn]struct{}{}
	}
	p.conns[c] = struct{}{}
	watch := c.relay && p.upgrade != nil && !p.watching[id]
	if watch {
		if p.watching == nil {
			p.watching = map[string]bool{}
		}
		p.watching[id] = true
	}
	p.mu.Unlock()
	if watch {
		go p.watchDirect(id)
	}
	return c, nil
}

// relayConns lists the open relay connections to peer.
func (p *peerProxies) relayConns(peer string) []*proxyConn {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []*proxyConn
	for c := range p.conns {
		if c.relay && c.peer == peer {
			out = append(out, c)
		}
	}
	return out
}

// watchDirect runs while chats with peer ride the relay. Once a direct route answers it
// closes those connections; the app's open requests and event streams retry at once, and
// the new dial goes direct.
func (p *peerProxies) watchDirect(peer string) {
	defer func() {
		p.mu.Lock()
		delete(p.watching, peer)
		p.mu.Unlock()
	}()
	ctx := p.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if !p.upgrade(ctx, peer, func() bool { return len(p.relayConns(peer)) > 0 }) {
		return
	}
	conns := p.relayConns(peer)
	for _, c := range conns {
		_ = c.Close()
	}
	if len(conns) > 0 {
		fmt.Fprintf(os.Stderr, "{\"chat_direct_upgrade\":%q,\"dropped\":%d}\n", peer, len(conns))
	}
}

// dropConnections closes every peer chat connection, so the next request dials the
// network this device is on now instead of waiting on a link that is gone.
func (p *peerProxies) dropConnections() int {
	p.mu.Lock()
	p.lanEpoch++
	conns := make([]*proxyConn, 0, len(p.conns))
	for c := range p.conns {
		conns = append(conns, c)
	}
	p.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
	return len(conns)
}

// followNetwork drops the peer chat connections when the agent moves to another LAN, so
// a request in flight fails at once and the app asks again over the new route.
func (p *peerProxies) followNetwork() {
	onLANChange(func(now liveLAN) {
		if n := p.dropConnections(); n > 0 {
			fmt.Fprintf(os.Stderr, "{\"chat_network_change\":%q,\"dropped\":%d}\n", now.CIDR, n)
		}
	})
}

func (p *peerProxies) serve(w http.ResponseWriter, r *http.Request, peerID, path string) {
	if !strings.HasPrefix(path, agentchat.Prefix) {
		http.Error(w, `{"code":"not_found"}`, http.StatusNotFound)
		return
	}
	peer, err := p.store.Peer(peerID)
	if err != nil || peer.Status != "paired" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"code": "unknown_device", "message": "That device is not paired."})
		return
	}
	if err := netgw.Check(r.Context(), p.store, peer.ID, "chat"); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]string{"code": "network_rule", "message": err.Error()})
		return
	}
	p.mu.Lock()
	rp := p.m[peer.ID]
	if rp == nil {
		id := peer.ID
		rp = &httputil.ReverseProxy{
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.Out.URL.Scheme, pr.Out.URL.Host, pr.Out.Host = "https", "covey.peer", "covey.peer"
				pr.Out.Header.Set("X-Covey-Version", "1")
			},
			Transport: &http.Transport{
				DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return p.dialTracked(ctx, id) },
				// Under the peer server's 30-second IdleTimeout, so a request never goes out
				// on a connection the other device just closed.
				IdleConnTimeout: 20 * time.Second, MaxIdleConnsPerHost: 4,
			},
			FlushInterval: -1,
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadGateway)
				_ = json.NewEncoder(w).Encode(map[string]string{"code": "peer_unreachable", "message": "Cannot reach the device: " + err.Error()})
			},
		}
		p.m[id] = rp
	}
	p.mu.Unlock()
	if r.Method == http.MethodPost && strings.HasPrefix(path, agentchat.Prefix+"/sessions") {
		// Chats this device starts or talks to there send their alerts here unasked.
		_ = agentwatch.NoteStarted(p.state, peer.ID)
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path, r2.URL.RawPath = path, ""
	r2.Header.Del(opgrant.Header)
	if p.grant != nil && grantedPath(r.Method, path) {
		// The chat's agent may use this device within the owner's operator scopes.
		if token := p.grant(peer.ID, path); token != "" {
			r2.Header.Set(opgrant.Header, token)
		}
	}
	rp.ServeHTTP(w, r2)
}

// chatCommand talks to the running agent's chat API over its socket.
func chatCommand(state string, args []string, stdin io.Reader) error {
	if len(args) < 2 {
		return errors.New(chatUsage)
	}
	switch args[1] {
	case "use":
		if len(args) < 3 || len(args) > 4 {
			return errors.New(chatUsage)
		}
		req := map[string]string{"provider": args[2]}
		if len(args) == 4 {
			req["name"] = args[3]
		}
		b, _ := json.Marshal(req)
		args = []string{args[0], "post", agentchat.Prefix + "/signins/use", string(b)}
	case "import-aisw":
		args = []string{args[0], "post", agentchat.Prefix + "/signins/import-aisw"}
	case "loop-done":
		// Run by the agent itself: Covey started it with its chat's ID.
		id := os.Getenv("COVEY_CHAT_ID")
		if id == "" {
			return errors.New("loop-done runs inside a Covey agent chat (COVEY_CHAT_ID is not set)")
		}
		b, _ := json.Marshal(map[string]string{"reason": strings.Join(args[2:], " ")})
		args = []string{args[0], "post", agentchat.Prefix + "/sessions/" + id + "/loop-done", string(b)}
	}
	method, path := http.MethodGet, args[1]
	rest := args[2:]
	switch strings.ToLower(args[1]) {
	case "get", "post", "delete":
		if len(args) < 3 {
			return errors.New(chatUsage)
		}
		method, path, rest = strings.ToUpper(args[1]), args[2], args[3:]
	}
	var body io.Reader
	if method == http.MethodPost {
		body = strings.NewReader("{}")
		switch {
		case len(rest) > 0 && rest[0] == "-":
			b, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
			if err != nil {
				return err
			}
			body = bytes.NewReader(b)
		case len(rest) > 0:
			if !json.Valid([]byte(rest[0])) {
				return fmt.Errorf("the body is not valid JSON: %s", rest[0])
			}
			body = strings.NewReader(rest[0])
		}
	}
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d gwsocket.Dialer
		return d.DialContext(ctx, "unix", chatSocket(state))
	}}, Timeout: 90 * time.Second}
	req, err := http.NewRequest(method, "http://covey"+path, body)
	if err != nil {
		return err
	}
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("the Covey agent is not running (%w)", err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if res.StatusCode >= 300 {
		var e struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		}
		_ = json.Unmarshal(raw, &e)
		return errors.New(firstNonEmptyString(e.Message, e.Code, res.Status))
	}
	_, err = os.Stdout.Write(raw)
	return err
}

func firstNonEmptyString(v ...string) string { return fileutil.FirstNonEmpty(v...) }
