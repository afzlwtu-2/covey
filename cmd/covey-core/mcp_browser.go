// The MCP server's long-lived connections: a CDP session per device's browser (this device's, or a paired device's through its operator grant or agent SSH) and the port forwards an agent opens, all closed when the MCP server exits.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"covey/internal/auth"
	"covey/internal/bootstrap"
	"covey/internal/browserhost"
	"covey/internal/cdp"
	"covey/internal/client"
	"covey/internal/storage"
	"covey/internal/transport"
)

// tunnelDialer opens an operator-grant tunnel to target on a paired device.
func tunnelDialer(token, target string) agentStreamDialer {
	return func(ctx context.Context, id *auth.Identity, s *storage.Store, p transport.Provider, c transport.Candidate) (net.Conn, error) {
		return client.DialOperateTunnel(ctx, id, s, p, c, token, target)
	}
}

// --- browsers ---

type mcpBrowser struct {
	device string // "" for this device
	via    string // "local", "operator grant" or "agent SSH"
	cdp    *cdp.Browser
	ssh    *ssh.Client
	addr   string
	opts   browserhost.Options // which browser on that device (clean, or a signed-in profile)
}

func (b *mcpBrowser) close() {
	if b.cdp != nil {
		b.cdp.Close()
	}
	if b.ssh != nil {
		_ = b.ssh.Close()
	}
}

type mcpBrowsers struct {
	mu   sync.Mutex
	open map[string]*mcpBrowser
}

func (m *mcpBrowsers) closeAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, b := range m.open {
		b.close()
		delete(m.open, k)
	}
}

// browser returns the CDP session for device ("" this one), connecting when needed. With
// opts nil it keeps the session already open (or starts Covey's clean browser); other options
// than the open session's switch to that browser.
func (e *mcpEnv) browser(ctx context.Context, device string, opts *browserhost.Options) (*mcpBrowser, error) {
	e.browsers.mu.Lock()
	defer e.browsers.mu.Unlock()
	if device == "" {
		browserhost.MarkUsed(e.state) // the agent stops a headless browser nobody used for a while
	}
	if b := e.browsers.open[device]; b != nil {
		if _, err := b.cdp.Tabs(ctx); err == nil && (opts == nil || *opts == b.opts) {
			return b, nil
		}
		// The browser or the route to it went away: connect again.
		b.close()
		delete(e.browsers.open, device)
	}
	o := browserhost.Options{}
	if opts != nil {
		o = *opts
	}
	b, err := e.connectBrowser(ctx, device, o)
	if err != nil {
		return nil, err
	}
	b.opts = o
	e.browsers.open[device] = b
	return b, nil
}

func (e *mcpEnv) connectBrowser(ctx context.Context, device string, o browserhost.Options) (*mcpBrowser, error) {
	if device == "" {
		addr, err := browserhost.EndpointWith(ctx, e.state, o)
		if err != nil {
			return nil, err
		}
		br, err := cdp.OpenBrowser(ctx, addr, nil)
		if err != nil {
			return nil, err
		}
		return &mcpBrowser{via: "local", cdp: br, addr: addr}, nil
	}
	var tried []string
	// The operating device's token reaches its browser without an SSH grant.
	if token := e.grant(ctx, device); token != "" {
		target := "browser"
		if q := browserQuery(o); q != "" {
			target += "?" + q
		}
		dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
			return e.agentStream(ctx, tunnelDialer(token, target), device)
		}
		br, err := cdp.OpenBrowser(ctx, browserhost.AndroidCDP, dial)
		if err == nil {
			return &mcpBrowser{device: device, via: "operator grant", cdp: br, addr: browserhost.AndroidCDP}, nil
		}
		tried = append(tried, "operator grant: "+err.Error())
	}
	// Otherwise agent SSH (needs "Terminal and commands" on that device).
	sc, err := e.sshClient(ctx, device)
	if err != nil {
		tried = append(tried, "agent SSH: "+err.Error())
		return nil, fmt.Errorf("cannot reach the browser on %s (%s)", e.peerName(device), strings.Join(tried, "; "))
	}
	addr := browserhost.AndroidCDP
	if out, err := sshOutput(ctx, sc, "covey browser-endpoint"+browserFlags(o)); err == nil {
		var r struct {
			Address string `json:"address"`
		}
		if json.Unmarshal([]byte(lastLine(out)), &r) == nil && r.Address != "" {
			addr = r.Address
		}
	} else if msg := strings.TrimSpace(out); strings.Contains(msg, "Agent control") || strings.Contains(msg, "no browser") {
		// A current Covey there explained why it has no browser for agents.
		_ = sc.Close()
		return nil, fmt.Errorf("%s: %s", e.peerName(device), lastLine(msg))
	}
	// Otherwise (an older Covey there) try the Android built-in browser's bridge.
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) { return sc.DialContext(ctx, "tcp", addr) }
	br, err := cdp.OpenBrowser(ctx, addr, dial)
	if err != nil {
		_ = sc.Close()
		if addr == browserhost.AndroidCDP {
			return nil, fmt.Errorf("%s: %v (%v)", e.peerName(device), browserhost.ErrAndroidOff, err)
		}
		return nil, err
	}
	return &mcpBrowser{device: device, via: "agent SSH", cdp: br, ssh: sc, addr: addr}, nil
}

// browserFlags are `covey browser-endpoint` flags for o (shell-quoted).
func browserFlags(o browserhost.Options) string {
	s := ""
	if o.Visible {
		s += " --visible"
	}
	if o.Accounts {
		s += " --accounts"
	}
	if o.Browser != "" {
		s += " --browser " + shellQuote(o.Browser)
	}
	if o.Profile != "" {
		s += " --profile " + shellQuote(o.Profile)
	}
	return s
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// closeBrowser drops the session; stop also ends the browser Covey started on this device.
// Cookies a signed-in Firefox session refreshed go back to Firefox first.
func (e *mcpEnv) closeBrowser(ctx context.Context, device string, stop bool) (string, error) {
	e.browsers.mu.Lock()
	b := e.browsers.open[device]
	delete(e.browsers.open, device)
	e.browsers.mu.Unlock()
	note := ""
	if b != nil && b.opts.Accounts && b.opts.Browser == "firefox" {
		note = e.syncFirefox(ctx, device, b)
	}
	if b != nil {
		b.close()
	}
	if stop && device == "" {
		return note, browserhost.Stop(e.state)
	}
	return note, nil
}

// syncFirefox writes cookies refreshed in device's Firefox-backed browser back to Firefox
// (on another device through its agent SSH) and describes the result.
func (e *mcpEnv) syncFirefox(ctx context.Context, device string, b *mcpBrowser) string {
	cctx, cancel := withTimeout(ctx, 30*time.Second)
	defer cancel()
	if device == "" {
		r, err := browserhost.SyncFirefox(cctx, e.state)
		if err != nil {
			return "Firefox cookies: " + err.Error()
		}
		return r.String()
	}
	if b.via == "operator grant" {
		return "Covey on " + e.peerName(device) + " writes the refreshed cookies back to its Firefox shortly (once Firefox there is closed)."
	}
	sc := b.ssh
	if sc == nil {
		var err error
		if sc, err = e.sshClient(cctx, device); err != nil {
			return "Firefox cookies stay in Covey's browser on " + e.peerName(device) + " until its next sync (" + err.Error() + ")"
		}
		defer sc.Close()
	}
	out, err := sshOutput(cctx, sc, "covey browser-sync")
	var r browserhost.SyncResult
	if err != nil || json.Unmarshal([]byte(lastLine(out)), &r) != nil {
		return "Firefox cookies on " + e.peerName(device) + ": " + lastLine(out)
	}
	return e.peerName(device) + ": " + r.String()
}

// sshClient opens an agent SSH client to a paired device.
func (e *mcpEnv) sshClient(ctx context.Context, device string) (*ssh.Client, error) {
	conn, err := e.agentStream(ctx, client.DialAgentSSH, device)
	if err != nil {
		return nil, err
	}
	c, err := bootstrap.NewAgentSSHClient(ctx, conn, "covey-agent")
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return c, nil
}

func sshOutput(ctx context.Context, c *ssh.Client, cmd string) (string, error) {
	sess, err := c.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = sess.Close()
		case <-done:
		}
	}()
	out, err := sess.CombinedOutput(cmd)
	return string(out), err
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[i+1:])
	}
	return s
}

// localhostPort is the port of a URL on localhost/127.0.0.1/[::1] (0 otherwise).
func localhostPort(raw string) (int, *url.URL) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "ws" && u.Scheme != "wss") {
		return 0, nil
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0":
	default:
		return 0, nil
	}
	p := u.Port()
	if p == "" {
		if u.Scheme == "https" || u.Scheme == "wss" {
			p = "443"
		} else {
			p = "80"
		}
	}
	n, _ := strconv.Atoi(p)
	return n, u
}

// --- ports ---

// mcpForward is a port of another device served on this device's 127.0.0.1 while the MCP
// server runs.
type mcpForward struct {
	Device     string `json:"device"`
	DeviceName string `json:"device_name"`
	RemotePort int    `json:"remote_port"`
	LocalPort  int    `json:"local_port"`
	Via        string `json:"via"`
	URL        string `json:"url"`
	ln         net.Listener
	cancel     context.CancelFunc
}

type mcpPorts struct {
	mu   sync.Mutex
	list []*mcpForward
}

func (p *mcpPorts) closeAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, f := range p.list {
		f.cancel()
		_ = f.ln.Close()
	}
	p.list = nil
}

// forward serves device's 127.0.0.1:remote on 127.0.0.1:local here (0: same port when free,
// else any).
func (e *mcpEnv) forward(ctx context.Context, device string, remote, local int) (*mcpForward, error) {
	if device == "" {
		return nil, errors.New("that port is already on this device")
	}
	e.ports.mu.Lock()
	for _, f := range e.ports.list {
		if f.Device == device && f.RemotePort == remote {
			e.ports.mu.Unlock()
			return f, nil
		}
	}
	e.ports.mu.Unlock()
	fctx, cancel := context.WithCancel(context.Background())
	var serve func(net.Conn)
	via := ""
	if token := e.grant(ctx, device); token != "" {
		target := "port:" + strconv.Itoa(remote)
		dctx, dcancel := context.WithTimeout(ctx, 45*time.Second)
		probe, err := e.agentStream(dctx, tunnelDialer(token, target), device)
		dcancel()
		if err == nil {
			_ = probe.Close()
			via = "operator grant"
			serve = func(local net.Conn) {
				defer local.Close()
				up, err := e.agentStream(fctx, tunnelDialer(token, target), device)
				if err != nil {
					return
				}
				defer up.Close()
				pipeBoth(fctx, local, up)
			}
		}
	}
	if serve == nil {
		f := &portForwarder{dial: func(ctx context.Context) (net.Conn, error) {
			return e.agentStream(ctx, client.DialAgentSSH, device)
		}, remote: net.JoinHostPort("127.0.0.1", strconv.Itoa(remote))}
		dctx, dcancel := context.WithTimeout(ctx, 45*time.Second)
		_, err := f.sshClient(dctx)
		dcancel()
		if err != nil {
			cancel()
			return nil, fmt.Errorf("cannot reach %s for a port forward (it needs an operator grant from that device or its \"Terminal and commands\" permission): %w", e.peerName(device), err)
		}
		via = "agent SSH"
		serve = func(local net.Conn) { f.serve(fctx, local) }
	}
	if local == 0 {
		local = remote
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(local)))
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		cancel()
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	fw := &mcpForward{Device: device, DeviceName: e.peerName(device), RemotePort: remote, LocalPort: port, Via: via,
		URL: "http://127.0.0.1:" + strconv.Itoa(port) + "/", ln: ln, cancel: cancel}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	e.ports.mu.Lock()
	e.ports.list = append(e.ports.list, fw)
	e.ports.mu.Unlock()
	return fw, nil
}

func (e *mcpEnv) unforward(device string, local int) int {
	e.ports.mu.Lock()
	defer e.ports.mu.Unlock()
	n := 0
	keep := e.ports.list[:0]
	for _, f := range e.ports.list {
		if (device == "*" || f.Device == device) && (local == 0 || f.LocalPort == local) {
			f.cancel()
			_ = f.ln.Close()
			n++
			continue
		}
		keep = append(keep, f)
	}
	e.ports.list = keep
	return n
}

func pipeBoth(ctx context.Context, a, b net.Conn) {
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(a, b); done <- struct{}{} }()
	go func() { _, _ = io.Copy(b, a); done <- struct{}{} }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// expose serves this device's 127.0.0.1:port on device's localhost through the operating
// device's grant, and returns the port there.
func (e *mcpEnv) expose(ctx context.Context, device string, port, remotePort int, closeIt bool) (map[string]any, error) {
	token := e.grant(ctx, device)
	if token == "" {
		return nil, fmt.Errorf("%s gave this chat no operator grant, so it cannot serve this device's ports. Send the chat a message from %s's Covey (it then grants this chat for a while), or use port_forward from that device", e.peerName(device), e.peerName(device))
	}
	var out map[string]any
	err := e.peerCall(ctx, device, "POST", "/v1/operate/expose", map[string]string{"X-Covey-Operator-Grant": token},
		map[string]any{"port": remotePort, "remote_port": port, "close": closeIt}, &out)
	return out, err
}
