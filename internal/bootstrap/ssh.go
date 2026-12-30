// Package bootstrap sets up, schedules (systemd), firewall-opens, and pairs a target device over user-authorized SSH.
package bootstrap

import (
	"bytes"
	"context"
	"covey/internal/agentunit"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/fileutil"
	"covey/internal/firewall"
	gwsocket "covey/internal/netgw/socket"
	"covey/internal/storage"
	"covey/internal/tailnetipc"
	"covey/internal/transport"
	"covey/internal/transport/direct"
	"covey/internal/transport/tailnet"
	"covey/internal/transport/tailscaled"
	"covey/internal/transport/wireguard"
	"covey/protocol"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
)

type TailnetOptions struct {
	SSHTransport  string          `json:"-"`
	StateDir      string          `json:"-"`
	ControlSocket string          `json:"-"`
	Mode          string          `json:"-"` // "auto" | "app" | "system"
	NetworkPolicy map[string]bool `json:"-"`
}

type Request struct {
	Host                 string            `json:"host"`
	Port                 int               `json:"port"`
	User                 string            `json:"user"`
	Password             string            `json:"password,omitempty"`
	PrivateKeyPEM        string            `json:"private_key_pem,omitempty"`
	KeyPassphrase        string            `json:"key_passphrase,omitempty"`
	SSHHostID            string            `json:"ssh_host_id,omitempty"`
	ExpectedHostKey      string            `json:"expected_host_key,omitempty"`
	PrivilegedSetup      bool              `json:"privileged_setup,omitempty"`
	ServiceUser          string            `json:"service_user,omitempty"`
	SudoPassword         string            `json:"sudo_password,omitempty"`
	OpenFirewall         bool              `json:"open_firewall"`
	InstallSystemd       bool              `json:"install_systemd"`
	InstallSystemService bool              `json:"install_system_service,omitempty"`
	TermuxCompanion      bool              `json:"termux_companion,omitempty"`
	AutoPair             bool              `json:"auto_pair"`
	UpdateBinaries       bool              `json:"update_binaries,omitempty"`
	Reinstall            bool              `json:"reinstall,omitempty"`
	AllowTermuxFiles     bool              `json:"allow_termux_files,omitempty"`
	AllowSyncControl     bool              `json:"allow_sync_control,omitempty"`
	BridgePort           int               `json:"bridge_port,omitempty"`
	Packages             map[string]string `json:"-"` // installed packages, by "target/binary"
	LocalArtifacts       string            `json:"local_artifacts,omitempty"`
	PreferredRoute       string            `json:"preferred_route,omitempty"` // "lan" | "tailnet"
	Transport            string            `json:"transport,omitempty"`       // "auto" | "direct" | "tailnet" | "wireguard" | "adb"
	LocalIface           string            `json:"local_iface,omitempty"`
	LocalCIDR            string            `json:"local_cidr,omitempty"`
	Tailnet              TailnetOptions    `json:"-"`
	// Relays optionally names the owner's relays the target should join (none by default:
	// Covey stays local-only unless the user chooses a relay). RelayClass is its access
	// ("limited" sees only the owner, "trusted" sees all approved devices). Tags are ACL tags
	// for the paired device.
	Relays     []string `json:"relays,omitempty"`
	RelayClass string   `json:"relay_class,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	// The installing device decides everything about the target, which is never asked anything.
	// InstallApp also puts the Covey desktop app on a Linux x86_64 target (the default is the
	// daemon alone, right for VMs without a display); InstallTray also starts its panel icon at
	// login. TargetAccess is what this device may do on the target (the owner's access); Group is
	// the device group this device puts the target in.
	// Ghost installs only the agent, headless: a systemd user service, no desktop app or panel
	// icon (an existing one is removed), and this device gets every access resource, because
	// nobody is at the target's screen to turn things on.
	Ghost bool `json:"ghost,omitempty"`
	// Server makes the ghost install a Server Agent: connections only at first, with services
	// that come and go with the add-ons on the owner's devices (server_addons.go). It keeps
	// agent sign-ins but never runs an agent. Paired devices label it "Server Agent". RelayName also runs a relay there for
	// this device's devices, on RelayListen (default 0.0.0.0:4317, opened in the firewall
	// when it is public).
	Server      bool   `json:"server,omitempty"`
	RelayName   string `json:"relay_name,omitempty"`
	RelayListen string `json:"relay_listen,omitempty"`
	// AppBundleDir is this computer's installed Linux app, packed for InstallApp when no
	// release tarball is among LocalArtifacts.
	AppBundleDir string   `json:"app_bundle_dir,omitempty"`
	InstallApp   bool     `json:"install_app,omitempty"`
	InstallTray  bool     `json:"install_tray,omitempty"`
	TargetAccess []string `json:"target_access,omitempty"`
	Group        string   `json:"group,omitempty"`
	// Preset (or the saved one called PresetName) says which add-ons and plugins the target gets
	// and how they are set up. It may hold secrets and only travels on standard input.
	Preset     json.RawMessage `json:"preset,omitempty"`
	PresetName string          `json:"preset_name,omitempty"`
	// PreparePreset, filled in by the caller, puts the packages for target in dir and returns the
	// preset to apply ("" for none). PresetGiven: the owner chose one, so it also applies to a
	// Covey that was there before.
	PreparePreset func(ctx context.Context, target, dir string) (preset []byte, files, notes []string, err error) `json:"-"`
	PresetGiven   bool                                                                                            `json:"-"`
	// RelayJoin are the resulting `relay join` arguments, filled in by the caller.
	RelayJoin []string `json:"-"`
}

type HostProbe struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	HostKeySHA256 string `json:"host_key_sha256"`
	KeyType       string `json:"key_type"`
	ResolvedHost  string `json:"resolved_host,omitempty"`
	ViaTailnet    bool   `json:"via_tailnet,omitempty"`
}

type Result struct {
	AppInstalled bool   `json:"app_installed,omitempty"`
	TrayEnabled  bool   `json:"tray_enabled,omitempty"`
	AppError     string `json:"app_error,omitempty"`
	AccessError  string `json:"access_error,omitempty"`
	GroupError   string `json:"group_error,omitempty"`
	// Preset is what the target reports about its preset; PresetError when it could not be applied.
	Preset      json.RawMessage `json:"preset,omitempty"`
	PresetError string          `json:"preset_error,omitempty"`
	RelayJoined bool            `json:"relay_joined,omitempty"`
	// ServerStatus is the target's `server setup` result; RelayHost is host:port of the relay
	// it now runs, which the installing device adds to its relays.
	ServerStatus     string   `json:"server_status,omitempty"`
	ServerError      string   `json:"server_error,omitempty"`
	RelayHost        string   `json:"relay_host,omitempty"`
	RelayError       string   `json:"relay_error,omitempty"`
	TagsError        string   `json:"tags_error,omitempty"`
	Host             string   `json:"host"`
	HostKeySHA256    string   `json:"host_key_sha256"`
	RemoteHostname   string   `json:"remote_hostname"`
	ResolvedHost     string   `json:"resolved_host,omitempty"`
	ViaTailnet       bool     `json:"via_tailnet,omitempty"`
	LanIface         string   `json:"lan_iface,omitempty"`
	LanCIDR          string   `json:"lan_cidr,omitempty"`
	LanIP            string   `json:"lan_ip,omitempty"`
	TailscaleIP      string   `json:"tailscale_ip,omitempty"`
	WireGuardIP      string   `json:"wireguard_ip,omitempty"`
	SystemdStatus    string   `json:"systemd_status"`
	FirewallStatus   string   `json:"firewall_status"`
	PairedPeerID     string   `json:"paired_peer_id,omitempty"`
	PairedRoute      string   `json:"paired_route,omitempty"`
	PairedEndpoint   string   `json:"paired_endpoint,omitempty"`
	AgentInstalled   bool     `json:"agent_installed"`
	AssociationError string   `json:"association_error,omitempty"`
	SetupError       string   `json:"setup_error,omitempty"`
	Steps            []string `json:"steps"`
}

func hostKeyFingerprint(k ssh.PublicKey) string {
	sum := sha256.Sum256(k.Marshal())
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

type ExecRequest struct {
	Host            string         `json:"host"`
	Port            int            `json:"port"`
	User            string         `json:"user"`
	Password        string         `json:"password,omitempty"`
	PrivateKeyPEM   string         `json:"private_key_pem,omitempty"`
	KeyPassphrase   string         `json:"key_passphrase,omitempty"`
	ExpectedHostKey string         `json:"expected_host_key,omitempty"`
	Command         string         `json:"command"`
	Tailnet         TailnetOptions `json:"-"`
}

type ExecResult struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	HostKeySHA256 string `json:"host_key_sha256"`
	ViaTailnet    bool   `json:"via_tailnet,omitempty"`
	ExitCode      int    `json:"exit_code"`
	Cancelled     bool   `json:"cancelled,omitempty"`
	Stdout        string `json:"stdout"`
	Stderr        string `json:"stderr"`
}

func sshAuthMethods(password, privateKeyPEM, keyPassphrase string, allowNoAuth bool) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod
	if strings.TrimSpace(privateKeyPEM) != "" {
		normalized := strings.ReplaceAll(strings.TrimSpace(privateKeyPEM), "\r\n", "\n") + "\n"
		var signer ssh.Signer
		var err error
		if keyPassphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(normalized), []byte(keyPassphrase))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(normalized))
		}
		if err != nil {
			var passErr *ssh.PassphraseMissingError
			if errors.As(err, &passErr) {
				if password != "" {
					if s2, e2 := ssh.ParsePrivateKeyWithPassphrase([]byte(normalized), []byte(password)); e2 == nil {
						signer = s2
						err = nil
					}
				}
				if err != nil {
					return nil, errors.New("SSH private key requires passphrase; enter key passphrase")
				}
			} else {
				return nil, fmt.Errorf("invalid private key: %w", err)
			}
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if password != "" {
		pw := password
		methods = append(methods, ssh.Password(pw), ssh.KeyboardInteractive(func(_, _ string, q []string, _ []bool) ([]string, error) {
			ans := make([]string, len(q))
			for i := range q {
				ans[i] = pw
			}
			return ans, nil
		}))
	}
	if len(methods) == 0 {
		if allowNoAuth {
			return methods, nil
		}
		return nil, errors.New("SSH password or private key required")
	}
	return methods, nil
}

func isTailnetIP(ip netip.Addr) bool {
	return netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(ip)
}

func isTailnetIPString(raw string) bool {
	ip, err := netip.ParseAddr(strings.TrimSpace(raw))
	return err == nil && isTailnetIP(ip)
}

func tailnetSocketPath(opts TailnetOptions) string {
	if strings.TrimSpace(opts.ControlSocket) != "" {
		return strings.TrimSpace(opts.ControlSocket)
	}
	if strings.TrimSpace(opts.StateDir) != "" {
		return filepath.Join(opts.StateDir, "tailnet", "control.sock")
	}
	return ""
}

func queryTailnetStatus(ctx context.Context, opts TailnetOptions) (st tailnetipc.Response, systemDaemon bool, sock string, ok bool, note string) {
	if runtime.GOOS != "android" && opts.Mode != "app" {
		sctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		sys, e := (&tailscaled.Provider{}).Status(sctx)
		cancel()
		if e == nil && sys.State == "Running" {
			return sys, true, "", true, sys.State
		}
		if opts.Mode == "system" {
			if e != nil {
				return tailnetipc.Response{}, true, "", false, e.Error()
			}
			return sys, true, "", false, sys.State
		}
	}
	sock = tailnetSocketPath(opts)
	if sock == "" {
		return tailnetipc.Response{}, false, "", false, "no tailnet socket"
	}
	cl := tailnetipc.Client{Socket: sock}
	for i := 0; i < 4; i++ {
		sctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		resp, _, err := cl.Exchange(sctx, tailnetipc.Request{Operation: "status"})
		cancel()
		if err != nil {
			return tailnetipc.Response{}, false, sock, false, err.Error()
		}
		if resp.State == "Running" {
			return resp, false, sock, true, resp.State
		}
		if resp.State != "Starting" {
			return resp, false, sock, false, resp.State
		}
		select {
		case <-ctx.Done():
			return resp, false, sock, false, ctx.Err().Error()
		case <-time.After(350 * time.Millisecond):
		}
	}
	return tailnetipc.Response{}, false, sock, false, "Starting"
}

func preferredTailnetIP(ips []string) string {
	var fallback string
	for _, raw := range ips {
		ip, err := netip.ParseAddr(strings.TrimSpace(raw))
		if err != nil || !isTailnetIP(ip) {
			continue
		}
		if ip.Is4() {
			return ip.String()
		}
		if fallback == "" {
			fallback = ip.String()
		}
	}
	return fallback
}

func matchTailnetPeer(query string, peers []tailnetipc.Peer) (peerIP string, peerName string, matched bool, err error) {
	q := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(query)), ".")
	if q == "" {
		return "", "", false, nil
	}
	type candidate struct {
		name   string
		ip     string
		online bool
	}
	var exact []candidate
	var prefix []candidate
	for _, p := range peers {
		ip := preferredTailnetIP(p.IPs)
		if ip == "" {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(p.Name))
		dns := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(p.DNSName), "."))
		shortDNS := dns
		if dot := strings.IndexByte(shortDNS, '.'); dot > 0 {
			shortDNS = shortDNS[:dot]
		}
		c := candidate{name: p.Name, ip: ip, online: p.Online}
		if name == q || (dns != "" && dns == q) || (shortDNS != "" && shortDNS == q) {
			exact = append(exact, c)
		} else if (name != "" && strings.HasPrefix(name, q)) || (shortDNS != "" && strings.HasPrefix(shortDNS, q)) {
			prefix = append(prefix, c)
		}
	}
	if len(exact) == 1 {
		return exact[0].ip, exact[0].name, true, nil
	}
	if len(exact) > 1 {
		for _, c := range exact {
			if c.online {
				return c.ip, c.name, true, nil
			}
		}
		return exact[0].ip, exact[0].name, true, nil
	}
	if len(prefix) == 1 {
		return prefix[0].ip, prefix[0].name, true, nil
	}
	if len(prefix) > 1 {
		var online []candidate
		var names []string
		for _, c := range prefix {
			names = append(names, c.name)
			if c.online {
				online = append(online, c)
			}
		}
		if len(online) == 1 {
			return online[0].ip, online[0].name, true, nil
		}
		return "", "", false, fmt.Errorf("ambiguous Tailscale hostname %q matches multiple peers (%s); use full hostname or Tailscale IP", query, strings.Join(names, ", "))
	}
	return "", "", false, nil
}

func (opts TailnetOptions) allows(transport string) bool {
	allowed, set := opts.NetworkPolicy["network_"+transport]
	return !set || allowed
}

func dialDirectSSH(ctx context.Context, host string, port int) (net.Conn, error) {
	dialer := &gwsocket.Dialer{
		Timeout: 8 * time.Second,
		ControlContext: func(_ context.Context, _, address string, _ syscall.RawConn) error {
			ip, err := netip.ParseAddrPort(address)
			if err != nil {
				return err
			}
			if isTailnetIP(ip.Addr().Unmap()) {
				return errors.New("choose Tailscale for this SSH address")
			}
			return nil
		},
	}
	return dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
}

func dialTargetTCP(ctx context.Context, opts TailnetOptions, host string, port int) (net.Conn, bool, string, error) {
	if opts.SSHTransport == "adb" {
		if !opts.allows("adb") || !opts.allows("usb") {
			return nil, false, "", errors.New("ADB SSH disabled in Network settings")
		}
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return nil, false, "", errors.New("ADB SSH endpoint must be an owned loopback mapping")
		}
		conn, err := (&gwsocket.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		return conn, false, host, err
	}
	direct := func(host string) (net.Conn, bool, string, error) {
		if !opts.allows("direct") {
			return nil, false, host, errors.New("direct SSH disabled in Network settings")
		}
		conn, err := dialDirectSSH(ctx, host, port)
		return conn, false, host, err
	}
	if opts.SSHTransport == "direct" {
		return direct(host)
	}
	if opts.SSHTransport == "wireguard" {
		if !opts.allows("wireguard") {
			return nil, false, "", errors.New("WireGuard is turned off in Networks")
		}
		p := &wireguard.Provider{StateDir: opts.StateDir, Control: tailnetipc.Client{Socket: filepath.Join(opts.StateDir, "wireguard", "control.sock")}, TunnelOnly: true}
		conn, err := p.Dial(ctx, transport.Candidate{Endpoint: net.JoinHostPort(host, strconv.Itoa(port))})
		return conn, false, host, err
	}
	canUseTailnet := opts.allows("tailnet")
	if opts.SSHTransport == "tailnet" && !canUseTailnet {
		return nil, false, "", errors.New("Tailscale is turned off in Networks")
	}
	cleanHost := strings.TrimSpace(host)
	if cleanHost == "" {
		return nil, false, "", errors.New("target host required")
	}
	if ip, err := netip.ParseAddr(cleanHost); err == nil {
		if opts.SSHTransport == "tailnet" && !isTailnetIP(ip) {
			return nil, false, "", errors.New("selected Tailscale transport requires a tailnet address")
		}
		addr := net.JoinHostPort(ip.String(), strconv.Itoa(port))
		if isTailnetIP(ip.Unmap()) {
			if !canUseTailnet {
				return nil, false, "", errors.New("turn on Tailscale in Networks for this SSH address")
			}
			st, systemDaemon, sock, ok, note := queryTailnetStatus(ctx, opts)
			if ok && !systemDaemon && sock != "" {
				_ = st
				_, conn, dialErr := (tailnetipc.Client{Socket: sock}).Exchange(ctx, tailnetipc.Request{
					Operation:    "stream",
					Target:       addr,
					LegacyStream: true,
					Purpose:      "ssh",
				})
				if dialErr != nil {
					return nil, true, ip.String(), fmt.Errorf("SSH over tsnet (%s): %w", addr, dialErr)
				}
				return conn, true, ip.String(), nil
			}
			conn, dialErr := (&gwsocket.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", addr)
			if dialErr != nil && !ok && sock != "" && note != "" {
				return nil, true, ip.String(), fmt.Errorf("%w (tsnet state: %s)", dialErr, note)
			}
			return conn, true, ip.String(), dialErr
		}
		return direct(ip.String())
	}

	if !canUseTailnet {
		return direct(cleanHost)
	}
	st, systemDaemon, sock, ok, note := queryTailnetStatus(ctx, opts)
	if ok {
		peerIP, peerName, matched, matchErr := matchTailnetPeer(cleanHost, st.Peers)
		if matchErr != nil {
			return nil, false, "", matchErr
		}
		if matched {
			addr := net.JoinHostPort(peerIP, strconv.Itoa(port))
			if !systemDaemon && sock != "" {
				_, conn, dialErr := (tailnetipc.Client{Socket: sock}).Exchange(ctx, tailnetipc.Request{
					Operation:    "stream",
					Target:       addr,
					LegacyStream: true,
					Purpose:      "ssh",
				})
				if dialErr != nil {
					return nil, true, peerIP, fmt.Errorf("SSH over tsnet to %s (%s): %w", peerName, addr, dialErr)
				}
				return conn, true, peerIP, nil
			}
			conn, dialErr := (&gwsocket.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", addr)
			if dialErr != nil {
				return nil, true, peerIP, fmt.Errorf("SSH to Tailscale peer %s (%s): %w", peerName, addr, dialErr)
			}
			return conn, true, peerIP, nil
		}
	}

	if opts.SSHTransport == "tailnet" {
		return nil, false, "", errors.New("target is not reachable through the selected tailnet")
	}
	raw, _, _, err := direct(cleanHost)
	if err != nil && !ok && strings.Contains(err.Error(), "no such host") && (opts.StateDir != "" || opts.ControlSocket != "") {
		return nil, false, cleanHost, fmt.Errorf("%w (app-only Tailscale/tsnet state: %s — enable and log in to Tailscale in Connections to resolve Tailscale hostnames)", err, note)
	}
	return raw, false, cleanHost, err
}

// InspectHost connects over TCP/SSH solely to read and display the server host key fingerprint before confirmation.
func InspectHost(ctx context.Context, host string, port int) (HostProbe, error) {
	return InspectHostWithOptions(ctx, host, port, TailnetOptions{})
}

// InspectHostWithOptions probes SSH host key fingerprint over direct TCP or app-only tsnet/tailscaled.
func InspectHostWithOptions(ctx context.Context, host string, port int, opts TailnetOptions) (HostProbe, error) {
	if port <= 0 {
		port = 22
	}
	var probe HostProbe
	probe.Host = host
	probe.Port = port
	raw, viaTailnet, resolvedHost, err := dialTargetTCP(ctx, opts, host, port)
	probe.ViaTailnet = viaTailnet
	if resolvedHost != "" {
		probe.ResolvedHost = resolvedHost
	}
	if err != nil {
		return probe, err
	}
	defer raw.Close()
	cfg := &ssh.ClientConfig{
		User:    "probe",
		Auth:    []ssh.AuthMethod{ssh.Password("")},
		Timeout: 8 * time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			probe.HostKeySHA256 = hostKeyFingerprint(key)
			probe.KeyType = key.Type()
			return errors.New("probe_captured")
		},
	}
	addrHost := resolvedHost
	if addrHost == "" {
		addrHost = host
	}
	c, _, _, err := ssh.NewClientConn(raw, net.JoinHostPort(addrHost, strconv.Itoa(port)), cfg)
	if c != nil {
		_ = c.Close()
	}
	if probe.HostKeySHA256 != "" {
		return probe, nil
	}
	return probe, err
}

func dialSSHParams(ctx context.Context, opts TailnetOptions, host string, port int, user, password, privateKeyPEM, keyPassphrase, expectedHostKey string) (*ssh.Client, string, bool, string, error) {
	if port <= 0 {
		port = 22
	}
	if strings.TrimSpace(expectedHostKey) == "" {
		return nil, "", false, "", errors.New("expected SSH host key fingerprint confirmation required")
	}
	var actual string
	raw, viaTailnet, resolvedHost, err := dialTargetTCP(ctx, opts, host, port)
	if err != nil {
		return nil, "", viaTailnet, resolvedHost, err
	}
	methods, err := sshAuthMethods(password, privateKeyPEM, keyPassphrase, viaTailnet)
	if err != nil {
		raw.Close()
		return nil, "", viaTailnet, resolvedHost, err
	}
	addrHost := resolvedHost
	if addrHost == "" {
		addrHost = host
	}
	addr := net.JoinHostPort(addrHost, strconv.Itoa(port))
	deadline := time.Now().Add(12 * time.Second)
	if limit, present := ctx.Deadline(); present && limit.Before(deadline) {
		deadline = limit
	}
	if err := raw.SetDeadline(deadline); err != nil {
		raw.Close()
		return nil, "", viaTailnet, resolvedHost, err
	}
	stopOnCancel := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stopOnCancel()
	cfg := &ssh.ClientConfig{
		User:    user,
		Auth:    methods,
		Timeout: 12 * time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			actual = hostKeyFingerprint(key)
			if subtle.ConstantTimeCompare([]byte(actual), []byte(expectedHostKey)) != 1 {
				return fmt.Errorf("SSH host key mismatch: got %s, expected %s", actual, expectedHostKey)
			}
			return nil
		},
	}
	conn, chans, reqs, err := ssh.NewClientConn(raw, addr, cfg)
	if err != nil {
		raw.Close()
		if viaTailnet && password == "" && strings.TrimSpace(privateKeyPEM) == "" && strings.Contains(err.Error(), "unable to authenticate") {
			return nil, actual, viaTailnet, resolvedHost, fmt.Errorf("%w (Tailscale SSH 'none' auth was not accepted on port %d — if this is OpenSSH, enter password or import a PEM key)", err, port)
		}
		return nil, actual, viaTailnet, resolvedHost, err
	}
	_ = raw.SetDeadline(time.Time{})
	return ssh.NewClient(conn, chans, reqs), actual, viaTailnet, resolvedHost, nil
}

func dialSSH(ctx context.Context, req Request) (*ssh.Client, string, bool, string, error) {
	return dialSSHParams(ctx, req.Tailnet, req.Host, req.Port, req.User, req.Password, req.PrivateKeyPEM, req.KeyPassphrase, req.ExpectedHostKey)
}

// RunCommand executes one explicit user-authorized shell command over verified SSH.
func RunCommand(ctx context.Context, req ExecRequest) (ExecResult, error) {
	return RunCommandStreaming(ctx, req, nil)
}

// RunCommandStreaming executes one explicit user-authorized shell command over verified SSH,
// forwarding stdout/stderr chunks to onChunk while active and cleanly terminating on ctx cancellation.
func RunCommandStreaming(ctx context.Context, req ExecRequest, onChunk func(stream, chunk string)) (ExecResult, error) {
	if req.Port <= 0 {
		req.Port = 22
	}
	if strings.TrimSpace(req.Command) == "" {
		return ExecResult{}, errors.New("command required")
	}
	cl, fp, viaTailnet, _, err := dialSSHParams(ctx, req.Tailnet, req.Host, req.Port, req.User, req.Password, req.PrivateKeyPEM, req.KeyPassphrase, req.ExpectedHostKey)
	if err != nil {
		return ExecResult{Host: req.Host, Port: req.Port, HostKeySHA256: fp, ViaTailnet: viaTailnet}, err
	}
	defer cl.Close()

	sess, err := cl.NewSession()
	if err != nil {
		return ExecResult{Host: req.Host, Port: req.Port, HostKeySHA256: fp, ViaTailnet: viaTailnet}, err
	}
	defer sess.Close()

	stdoutPipe, err := sess.StdoutPipe()
	if err != nil {
		return ExecResult{Host: req.Host, Port: req.Port, HostKeySHA256: fp, ViaTailnet: viaTailnet}, err
	}
	stderrPipe, err := sess.StderrPipe()
	if err != nil {
		return ExecResult{Host: req.Host, Port: req.Port, HostKeySHA256: fp, ViaTailnet: viaTailnet}, err
	}
	if err = sess.Start(req.Command); err != nil {
		return ExecResult{Host: req.Host, Port: req.Port, HostKeySHA256: fp, ViaTailnet: viaTailnet}, err
	}

	var stdoutBuf, stderrBuf bytes.Buffer
	var cbMu sync.Mutex
	var readersWG sync.WaitGroup
	readPipe := func(streamName string, r io.Reader, dst *bytes.Buffer) {
		defer readersWG.Done()
		buf := make([]byte, 4096)
		for {
			n, rerr := r.Read(buf)
			if n > 0 {
				chunk := string(buf[:n])
				dst.WriteString(chunk)
				if onChunk != nil {
					cbMu.Lock()
					onChunk(streamName, chunk)
					cbMu.Unlock()
				}
			}
			if rerr != nil {
				return
			}
		}
	}
	readersWG.Add(2)
	go readPipe("stdout", stdoutPipe, &stdoutBuf)
	go readPipe("stderr", stderrPipe, &stderrBuf)

	waitCh := make(chan error, 1)
	go func() {
		readersWG.Wait()
		waitCh <- sess.Wait()
	}()

	var waitErr error
	cancelled := false
	select {
	case waitErr = <-waitCh:
	case <-ctx.Done():
		cancelled = true
		_ = sess.Signal(ssh.SIGTERM)
		_ = sess.Close()
		_ = cl.Close()
		select {
		case waitErr = <-waitCh:
		case <-time.After(750 * time.Millisecond):
		}
	}

	res := ExecResult{
		Host:          req.Host,
		Port:          req.Port,
		HostKeySHA256: fp,
		ViaTailnet:    viaTailnet,
		ExitCode:      0,
		Cancelled:     cancelled,
		Stdout:        strings.TrimSpace(stdoutBuf.String()),
		Stderr:        strings.TrimSpace(stderrBuf.String()),
	}
	if cancelled {
		res.ExitCode = -1
		return res, nil
	}
	if waitErr != nil {
		var exitErr *ssh.ExitError
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitStatus()
			return res, nil
		}
		return res, waitErr
	}
	return res, nil
}

func runSSH(cl *ssh.Client, cmd string, stdin string) (string, string, error) {
	sess, err := cl.NewSession()
	if err != nil {
		return "", "", err
	}
	defer sess.Close()
	var stdout, stderr bytes.Buffer
	sess.Stdout = &stdout
	sess.Stderr = &stderr
	var stdinDone chan struct{}
	if stdin != "" {
		pw, pe := sess.StdinPipe()
		if pe != nil {
			return "", "", pe
		}
		stdinDone = make(chan struct{})
		go func() {
			defer close(stdinDone)
			_, _ = io.WriteString(pw, stdin)
			_ = pw.Close()
		}()
	}
	err = sess.Run(cmd)
	_ = sess.Close()
	if stdinDone != nil {
		<-stdinDone
	}
	return strings.TrimSpace(stdout.String()), strings.TrimSpace(stderr.String()), err
}

func streamUploadSSH(cl *ssh.Client, localPath, remotePath string, wrap func(string) string) error {
	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()
	sess, err := cl.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	sess.Stdin = f
	cmd := fmt.Sprintf("mkdir -p %s && umask 077 && cat > %s.tmp && chmod 700 %s.tmp && mv -f %s.tmp %s",
		shellQuote(filepath.Dir(remotePath)),
		shellQuote(remotePath),
		shellQuote(remotePath),
		shellQuote(remotePath),
		shellQuote(remotePath),
	)
	var stderr bytes.Buffer
	sess.Stderr = &stderr
	if err = sess.Run(wrap(cmd)); err != nil {
		return fmt.Errorf("upload %s failed: %w (%s)", filepath.Base(remotePath), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// AgentUnit and SystemdUnit are agentunit's, under their older names here.
const AgentUnit = agentunit.Name

var SystemdUnit = agentunit.File

func runRemoteRoot(cl *ssh.Client, sshUser, sudoPass, script string) (string, string, error) {
	if strings.TrimSpace(sshUser) == "root" {
		return runSSH(cl, "bash -c "+shellQuote(script), "")
	}
	if sudoPass != "" {
		return runSSH(cl, "sudo -S -p '' bash -c "+shellQuote(script), sudoPass+"\n")
	}
	return runSSH(cl, "sudo -n bash -c "+shellQuote(script), "")
}

func Bootstrap(ctx context.Context, s *storage.Store, id *auth.Identity, req Request) (Result, error) {
	var res Result
	res.Host = req.Host
	if req.PrivilegedSetup && (req.Reinstall || req.TermuxCompanion || !req.InstallSystemd || !req.AutoPair) {
		return res, errors.New("privileged setup requires Linux installation and automatic pairing")
	}
	if req.InstallSystemService {
		return res, errors.New("root system service setup has been removed; use the systemd user service")
	}
	if req.BridgePort <= 0 {
		req.BridgePort = 8731
	}
	if req.Server {
		req.Ghost = true
		if req.RelayName != "" {
			if len(req.RelayName) > 32 || strings.ContainsAny(req.RelayName, " \t/\"'") {
				return res, errors.New("relay name: at most 32 characters, no spaces or quotes")
			}
			if id == nil {
				return res, errors.New("a relay needs this device as its owner")
			}
			if req.RelayListen == "" {
				req.RelayListen = "0.0.0.0:4317"
			}
			if _, _, err := net.SplitHostPort(req.RelayListen); err != nil {
				return res, fmt.Errorf("relay listen address: %w", err)
			}
		}
	} else if req.RelayName != "" {
		return res, errors.New("a relay runs only on a Server Agent")
	}
	if req.Ghost {
		if req.TermuxCompanion || (!req.AutoPair && !req.Reinstall) {
			return res, errors.New("ghost mode installs a paired Linux agent; turn on pairing")
		}
		req.InstallApp, req.InstallTray, req.InstallSystemd = false, false, true
		if len(req.TargetAccess) == 0 {
			req.TargetAccess = append([]string(nil), storage.AccessResources...)
		}
		req.AllowSyncControl = req.AutoPair
	}
	cl, fp, viaTailnet, resolvedHost, err := dialSSH(ctx, req)
	res.HostKeySHA256 = fp
	res.ViaTailnet = viaTailnet
	if resolvedHost != "" {
		res.ResolvedHost = resolvedHost
	}
	if err != nil {
		return res, err
	}
	defer cl.Close()
	stop := context.AfterFunc(ctx, func() { _ = cl.Close() })
	defer stop()
	if viaTailnet {
		res.Steps = append(res.Steps, "SSH authenticated over Tailscale ("+fp+")")
	} else {
		res.Steps = append(res.Steps, "SSH authenticated ("+fp+")")
	}

	sshUser := strings.TrimSpace(req.User)
	wrapUser := func(command string) string { return command }
	if (req.PrivilegedSetup || req.Reinstall) && sshUser == "root" {
		if !validServiceAccount(req.ServiceUser) {
			return res, errors.New("enter an existing unprivileged Linux account to run the agent")
		}
		wrapUser = func(command string) string { return commandAsSSHAccount(req.ServiceUser, command) }
	}
	runUser := func(command, input string) (string, string, error) {
		return runSSH(cl, wrapUser(command), input)
	}
	probeScript := `
set -e
export PATH="$PATH:/usr/local/bin:/usr/sbin:/sbin:$HOME/.local/share/covey/bin:$HOME/.local/bin"
echo "HOST=$(hostname)"
echo "USER=$(id -un 2>/dev/null || echo "$USER")"
echo "HOME=$HOME"
read -r _ _ ssh_local _ <<<"${SSH_CONNECTION:-}"
echo "SSH_LOCAL=$ssh_local"
echo "SSH_UID=$(id -u)"
if command -v ip >/dev/null 2>&1; then
  ip -4 -o addr show scope global 2>/dev/null | awk -v ssh="$ssh_local" '
    $2 !~ /^(tailscale|wg|tun|docker|waydroid|virbr|br-|veth)/ && $3 == "inet" {
      if (!first) first = $0
      split($4, address, "/")
      if (address[1] == ssh) {print; matched = 1; exit}
    }
    END {if (!matched && first) print first}'
fi
if command -v tailscale >/dev/null 2>&1; then
  echo "TS=$(tailscale ip -4 2>/dev/null | head -n 1 || true)"
fi
# Not "ip addr show type wireguard": without the kernel module it lists every interface.
WG_IF="$(grep -ls '^DEVTYPE=wireguard' /sys/class/net/*/uevent 2>/dev/null | head -n 1 | cut -d/ -f5 || true)"
if [ -n "$WG_IF" ] && command -v ip >/dev/null 2>&1; then
  echo "WG=$(ip -4 -o addr show dev "$WG_IF" 2>/dev/null | awk '{print $4}' | cut -d/ -f1 | head -n 1 || true)"
fi
OS_NAME="$(uname -s 2>/dev/null || echo Linux)"
case "$(uname -o 2>/dev/null || true)" in
  *Android*) OS_NAME="Android" ;;
esac
if [ -x /system/bin/getprop ] && [ -n "$(/system/bin/getprop ro.build.version.sdk)" ]; then
  OS_NAME="Android"
fi
echo "TARGET_PLATFORM=${OS_NAME}/$(uname -m 2>/dev/null || echo x86_64)"
# One covey-core binary is both the CLI and the agent (covey-core agent).
CLI_BIN="$HOME/.local/share/covey/bin/covey-core"
if [ ! -x "$CLI_BIN" ]; then CLI_BIN="$(command -v covey-core 2>/dev/null || true)"; fi
AGENT_BIN="$CLI_BIN"
echo "AGENT_BIN=$AGENT_BIN"
echo "CLI_BIN=$CLI_BIN"
echo "HAS_AGENT=$( [ -n "$AGENT_BIN" ] && [ -x "$AGENT_BIN" ] && echo 1 || echo 0 )"
echo "HAS_CLI=$( [ -n "$CLI_BIN" ] && [ -x "$CLI_BIN" ] && echo 1 || echo 0 )"
if [ "$OS_NAME" = Android ]; then
  echo "ANDROID_MODEL=$(getprop ro.product.model 2>/dev/null || true)"
  if [ -n "${COVEY_STATE:-}" ] && [ -x "${COVEY_CLI:-}" ] &&
     [ -d "$COVEY_STATE" ] &&
     [ "${COVEY_STATE%/covey}/home" -ef "$HOME" ]; then
    echo "APP_STATE=$COVEY_STATE"
    echo "APP_CLI=$COVEY_CLI"
    (unset LD_LIBRARY_PATH LD_PRELOAD; "$COVEY_CLI" --state "$COVEY_STATE" tailnet status) 2>/dev/null |
      sed 's/^/APP_TAILNET=/'
  fi
  companion="${HOME%/home}/usr/var/lib/covey-companion/bin"
  [ ! -x "$companion/covey-core" ] || echo 'COMPANION_AGENT=1'
  [ ! -x "$companion/covey-core" ] || echo 'COMPANION_CLI=1'
  [ ! -x "$companion/covey-sync" ] || echo 'COMPANION_ENGINE=1'
fi
`
	out, errOut, err := runUser("bash -s", probeScript)
	if err != nil {
		return res, fmt.Errorf("target inspection failed: %w (%s)", err, errOut)
	}
	remoteUser := strings.TrimSpace(req.User)
	remoteHome := ""
	targetPlatform, sshLocal, androidModel := "", "", ""
	var appState, appCLI string
	var appTailnet tailnetipc.Response
	sshUID := -1
	agentBin, cliBin := "", ""
	hasAgent, hasCLI := false, false
	var companionAgent, companionCLI, companionEngine bool
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "HOST="):
			res.RemoteHostname = strings.TrimPrefix(line, "HOST=")
		case strings.HasPrefix(line, "USER="):
			if u := strings.TrimSpace(strings.TrimPrefix(line, "USER=")); u != "" {
				remoteUser = u
			}
		case strings.HasPrefix(line, "HOME="):
			remoteHome = strings.TrimPrefix(line, "HOME=")
		case strings.HasPrefix(line, "TARGET_PLATFORM="):
			targetPlatform = strings.TrimSpace(strings.TrimPrefix(line, "TARGET_PLATFORM="))
		case strings.HasPrefix(line, "SSH_LOCAL="):
			sshLocal = strings.TrimPrefix(line, "SSH_LOCAL=")
		case strings.HasPrefix(line, "TS="):
			res.TailscaleIP = strings.TrimSpace(strings.TrimPrefix(line, "TS="))
		case strings.HasPrefix(line, "WG="):
			res.WireGuardIP = strings.TrimSpace(strings.TrimPrefix(line, "WG="))
		case strings.HasPrefix(line, "AGENT_BIN="):
			agentBin = strings.TrimSpace(strings.TrimPrefix(line, "AGENT_BIN="))
		case strings.HasPrefix(line, "CLI_BIN="):
			cliBin = strings.TrimSpace(strings.TrimPrefix(line, "CLI_BIN="))
		case strings.HasPrefix(line, "HAS_AGENT="):
			hasAgent = strings.TrimPrefix(line, "HAS_AGENT=") == "1"
		case strings.HasPrefix(line, "HAS_CLI="):
			hasCLI = strings.TrimPrefix(line, "HAS_CLI=") == "1"
		case strings.HasPrefix(line, "SSH_UID="):
			if uid, err := strconv.Atoi(strings.TrimPrefix(line, "SSH_UID=")); err == nil {
				sshUID = uid
			}
		case strings.HasPrefix(line, "APP_STATE="):
			appState = strings.TrimPrefix(line, "APP_STATE=")
		case strings.HasPrefix(line, "APP_CLI="):
			appCLI = strings.TrimPrefix(line, "APP_CLI=")
		case strings.HasPrefix(line, "APP_TAILNET="):
			_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "APP_TAILNET=")), &appTailnet)
		case strings.HasPrefix(line, "ANDROID_MODEL="):
			androidModel = strings.TrimSpace(strings.TrimPrefix(line, "ANDROID_MODEL="))
		case line == "COMPANION_AGENT=1":
			companionAgent = true
		case line == "COMPANION_CLI=1":
			companionCLI = true
		case line == "COMPANION_ENGINE=1":
			companionEngine = true
		case strings.Contains(line, "inet "):
			fields := strings.Fields(line)
			for i, tok := range fields {
				if tok == "inet" && i+1 < len(fields) && len(fields) > 1 {
					res.LanIface = fields[1]
					res.LanCIDR = fields[i+1]
					ipOnly, _, _ := net.ParseCIDR(res.LanCIDR)
					if ipOnly != nil {
						res.LanIP = ipOnly.String()
					}
					break
				}
			}
		}
	}
	if res.TailscaleIP == "" && viaTailnet && isTailnetIPString(resolvedHost) {
		res.TailscaleIP = resolvedHost
	}
	if remoteHome == "" {
		return res, errors.New("could not resolve target HOME directory")
	}
	if res.LanIface == "" {
		res.LanIface = "eth0"
	}
	if res.LanCIDR == "" {
		res.LanCIDR = "127.0.0.1/8"
	}
	if strings.HasPrefix(strings.ToLower(targetPlatform), "android/") && appState != "" && appCLI != "" {
		if sshUID < 10000 || req.Reinstall || req.TermuxCompanion || !req.AutoPair {
			return res, errors.New("use the unprivileged Android app SSH account and enable automatic pairing")
		}
		if androidModel != "" {
			res.RemoteHostname = androidModel
		}
		if ip := preferredTailnetIP(appTailnet.IPs); ip != "" && strings.HasPrefix(appTailnet.State, "Running") {
			res.TailscaleIP = ip
		}
		if s == nil || id == nil {
			return res, errors.New("local Covey identity is required to pair the Android app")
		}
		req.PrivilegedSetup = false
		res.AgentInstalled = true
		res.Steps = append(res.Steps, "Verified the existing Android app agent over SSH")
		// The APK owns this agent. SSH only uses the existing app identity.
		remoteCommand := fmt.Sprintf("/system/bin/sh -c %s covey %s --state %s ",
			shellQuote(androidNativeShellCommand), shellQuote(appCLI), shellQuote(appState))
		return pairSSHAgent(ctx, s, id, req, res, cl, runUser, remoteCommand, "termux_home", false)
	}
	remoteState := remoteHome + "/.local/share/covey"
	isTermux := strings.EqualFold(targetPlatform, "android/aarch64")
	if req.TermuxCompanion && !isTermux {
		return res, errors.New("the SSH target is not a supported arm64 Termux installation")
	}
	if isTermux {
		if sshUID < 10000 {
			return res, errors.New("sign in as the unprivileged Termux app user")
		}
		remoteState, err = termuxCompanionState(remoteHome)
		if err != nil {
			return res, err
		}
		res.LanCIDR, err = termuxLAN(req.LocalCIDR, sshLocal)
		if err != nil {
			return res, err
		}
		res.LanIP, _, _ = strings.Cut(res.LanCIDR, "/")
		res.LanIface = "wlan0"
		req.BridgePort = termuxCompanionPort
		if androidModel != "" {
			res.RemoteHostname = androidModel
		}
		res.RemoteHostname = "Termux · " + res.RemoteHostname
		hasAgent, hasCLI = companionAgent, companionCLI
		agentBin, cliBin = "", ""
	}
	if req.PrivilegedSetup && (isTermux || !strings.HasPrefix(strings.ToLower(targetPlatform), "linux/") || sshUID <= 0 || !validServiceAccount(remoteUser)) {
		return res, errors.New("elevated agent setup requires an unprivileged Linux service account")
	}
	if !isTermux && (sshUID == 0 || remoteUser == "root") {
		return res, errors.New("sign in as the unprivileged account that will run Covey")
	}
	if req.Reinstall && isTermux {
		return res, errors.New("SSH agent maintenance only supports the managed Linux installation")
	}
	remoteBinDir := remoteState + "/bin"
	remoteAgent := remoteBinDir + "/covey-core"
	if agentBin != "" {
		remoteAgent = agentBin
	}
	fresh := !hasCLI
	remoteCLI := remoteBinDir + "/covey-core"
	if cliBin != "" {
		remoteCLI = cliBin
	}

	targetPlatKey := ""
	switch strings.ToLower(targetPlatform) {
	case "linux/x86_64", "linux/amd64":
		targetPlatKey = "linux-x86_64"
	case "linux/aarch64", "linux/arm64":
		targetPlatKey = "linux-aarch64"
	case "android/aarch64", "android/arm64":
		targetPlatKey = "android-aarch64"
	}
	findLocalArt := func(name string) string {
		if path := req.Packages[targetPlatKey+"/"+name]; path != "" {
			return path
		}
		if req.LocalArtifacts == "" {
			return ""
		}
		if targetPlatKey != "" {
			p := filepath.Join(req.LocalArtifacts, targetPlatKey, name)
			if st, se := os.Stat(p); se == nil && !st.IsDir() {
				return p
			}
		}
		if targetPlatKey == "" || (runtime.GOOS == "linux" && runtime.GOARCH == "amd64" && targetPlatKey == "linux-x86_64") || (runtime.GOOS == "android" && runtime.GOARCH == "arm64" && targetPlatKey == "android-aarch64") {
			p := filepath.Join(req.LocalArtifacts, name)
			if st, se := os.Stat(p); se == nil && !st.IsDir() {
				return p
			}
		}
		return ""
	}

	if req.PrivilegedSetup {
		if (!hasAgent || !hasCLI || req.UpdateBinaries) && findLocalArt("covey-core") == "" {
			return res, missingSetupFiles(targetPlatform)
		}
		sudoPassword := req.SudoPassword
		if sudoPassword == "" {
			sudoPassword = req.Password
		}
		if _, details, err := runRemoteRoot(cl, sshUser, sudoPassword, enableSSHAgentUserManager(remoteUser, sshUID)); err != nil {
			return res, fmt.Errorf("enable the Linux user service using sudo or root: %w (%s)", err, details)
		}
		res.Steps = append(res.Steps, "Enabled the Linux service account using sudo or root")
	}

	if req.Reinstall {
		cliArtifact := findLocalArt("covey-core")
		if cliArtifact == "" {
			return res, missingSetupFiles(targetPlatform)
		}
		prepare := func(mode string) string {
			return "set -- " + shellQuote(remoteHome) + " " + shellQuote(remoteUser) + " " + mode + "\n" + uninstallLinux
		}
		port, details, err := runUser("bash -s", prepare("check-reinstall"))
		if err != nil {
			return res, fmt.Errorf("verify managed installation: %w (%s)", err, details)
		}
		if req.BridgePort, err = strconv.Atoi(port); err != nil || req.BridgePort < 1 || req.BridgePort > 65535 {
			return res, errors.New("could not determine the installed service port")
		}
		stage, details, err := runUser("mktemp -d "+shellQuote(remoteBinDir+"/.covey-reinstall.XXXXXXXX"), "")
		if err != nil {
			return res, fmt.Errorf("stage reinstall: %w (%s)", err, details)
		}
		if path.Dir(stage) != remoteBinDir || !strings.HasPrefix(path.Base(stage), ".covey-reinstall.") {
			return res, errors.New("invalid remote staging directory")
		}
		stagedCLI := stage + "/covey-core"
		defer runUser("rm -f -- "+shellQuote(stagedCLI)+" "+shellQuote(stagedCLI+".tmp")+"; rmdir -- "+shellQuote(stage), "")
		if err := streamUploadSSH(cl, cliArtifact, stagedCLI, wrapUser); err != nil {
			return res, err
		}
		remoteCLI = remoteBinDir + "/covey-core"
		remoteAgent = remoteCLI
		publish := fmt.Sprintf("mv -fT -- %s %s", shellQuote(stagedCLI), shellQuote(remoteCLI))
		if _, details, err := runUser(publish, ""); err != nil {
			return res, fmt.Errorf("publish staged Covey binaries: %w (%s)", err, details)
		}
		hasAgent, hasCLI = true, true
		req.InstallSystemd, req.UpdateBinaries, req.AutoPair = true, false, false
	}

	if (!hasAgent || !hasCLI || req.UpdateBinaries) && (req.LocalArtifacts != "" || len(req.Packages) > 0) {
		if req.UpdateBinaries || !hasCLI {
			remoteCLI = remoteBinDir + "/covey-core"
		}
		remoteAgent = remoteCLI
		if localPath := findLocalArt("covey-core"); localPath != "" {
			if ue := streamUploadSSH(cl, localPath, remoteCLI, wrapUser); ue != nil {
				return res, ue
			}
			hasAgent, hasCLI = true, true
		}
	}
	if !hasAgent || !hasCLI {
		return res, missingSetupFiles(targetPlatform)
	}
	res.AgentInstalled = true
	if localPath := findLocalArt("covey-sync"); !req.Reinstall && localPath != "" && (!isTermux || req.UpdateBinaries || !companionEngine) {
		if err := streamUploadSSH(cl, localPath, remoteBinDir+"/covey-sync", wrapUser); err != nil {
			return res, err
		}
	}
	res.Steps = append(res.Steps, "Verified precompiled agent/CLI on target")

	cliCommand := fmt.Sprintf("%s --state %s ", shellQuote(remoteCLI), shellQuote(remoteState))
	// A new Covey starts with connections only; the preset adds what it should have.
	initialize := cliCommand + "init " + shellQuote(res.RemoteHostname)
	if fresh && req.PreparePreset != nil {
		initialize = cliCommand + "modules bootstrap && " + initialize
	}
	if isTermux {
		initialize += " --home-only"
	}
	if !req.Reinstall {
		if _, errOut, err = runUser(fmt.Sprintf("mkdir -p %s && chmod 700 %s && %s",
			shellQuote(remoteState), shellQuote(remoteState), initialize), ""); err != nil {
			return res, fmt.Errorf("remote init failed: %w (%s)", err, errOut)
		}
	}
	if isTermux {
		res.Steps = append(res.Steps, "Exported Termux Home from the companion")
		if _, details, err := runUser(termuxStartCommand(remoteState, remoteAgent, res.LanIface, res.LanCIDR, req.BridgePort), ""); err != nil {
			return res, fmt.Errorf("Termux companion start failed: %w (%s)", err, details)
		}
		res.SystemdStatus = "Termux companion running"
	} else {
		res.Steps = append(res.Steps, "Initialized remote Covey state & full-storage defaults")
	}

	if req.InstallSystemd && !isTermux {
		unit := SystemdUnit(remoteAgent, remoteState, res.LanIface, "auto", req.BridgePort, true)
		unitCmd := `mkdir -p "$HOME/.config/systemd/user" && cat > "$HOME/.config/systemd/user/` + AgentUnit + `" && ` +
			`systemctl --user daemon-reload && systemctl --user enable ` + AgentUnit + ` && systemctl --user restart ` + AgentUnit + ` && systemctl --user is-active ` + AgentUnit
		if req.PrivilegedSetup || req.ServiceUser != "" {
			unitCmd = "export XDG_RUNTIME_DIR=/run/user/$(id -u); export DBUS_SESSION_BUS_ADDRESS=unix:path=$XDG_RUNTIME_DIR/bus; " + unitCmd
		}
		stOut, stErr, stRunErr := runUser("bash -c "+shellQuote(unitCmd), unit)
		if stRunErr != nil {
			res.SystemdStatus = "systemd user unavailable (" + stErr + ")"
			if req.Reinstall || req.PrivilegedSetup {
				return res, fmt.Errorf("restart user service: %w (%s)", stRunErr, stErr)
			}
		} else {
			res.SystemdStatus = "active (" + stOut + ")"
			res.Steps = append(res.Steps, "Enabled & started systemd user service covey-agent")
		}
	} else if !isTermux {
		res.SystemdStatus = "skipped"
	}

	if req.InstallApp && !isTermux {
		find := findLocalArt
		if findLocalArt("covey-linux-x64.tar.gz") == "" && req.AppBundleDir != "" && targetPlatKey == "linux-x86_64" {
			if tarball, cleanup, err := appBundleTarball(req.AppBundleDir); err == nil {
				defer cleanup()
				find = func(name string) string {
					if name == "covey-linux-x64.tar.gz" {
						return tarball
					}
					return findLocalArt(name)
				}
			}
		}
		installApp(cl, req, targetPlatKey, remoteState, remoteCLI, find, wrapUser, runUser, &res)
	}
	if req.Ghost && !isTermux {
		if _, details, err := runUser("bash -s", ghostScript); err != nil {
			res.AppError = "remove the desktop app: " + strings.TrimSpace(firstNonEmpty(details, err.Error()))
		} else {
			res.Steps = append(res.Steps, "Ghost mode: only the agent runs, with no desktop app or panel icon")
		}
	}

	if req.PreparePreset != nil && (fresh || req.PresetGiven) {
		if err := applyPreset(ctx, cl, req, targetPlatKey, remoteState, cliCommand, wrapUser, runUser, &res); err != nil {
			res.PresetError = err.Error()
		}
	}

	if req.Server && !isTermux {
		cmd := cliCommand + "server setup"
		if req.RelayName != "" {
			cmd += " --relay " + shellQuote(req.RelayName) + " --fleet " + shellQuote(id.ID) + " --listen " + shellQuote(req.RelayListen)
		}
		if out, details, err := runUser(cmd, ""); err != nil {
			res.ServerError = strings.TrimSpace(firstNonEmpty(details, err.Error()))
		} else {
			res.ServerStatus = strings.TrimSpace(out)
			res.Steps = append(res.Steps, "Server Agent: starts with connections only and adds what your devices' add-ons need")
			if req.RelayName != "" {
				res.Steps = append(res.Steps, "Relay "+req.RelayName+" running on "+req.RelayListen)
				if host, port, _ := net.SplitHostPort(req.RelayListen); !isLoopbackHost(host) {
					res.RelayHost = net.JoinHostPort(firstNonEmpty(res.ResolvedHost, req.Host), port)
				}
			}
		}
	}

	if req.OpenFirewall && !isTermux {
		// Every address and interface: a phone's address changes, and every connection is
		// mutually authenticated. Handles ufw, firewalld, iptables and nftables.
		fwScript := "bash -c " + shellQuote(firewall.Script()) + fmt.Sprintf(" bash open %d", req.BridgePort)
		fwOut, fwErr, fwE := runRemoteRoot(cl, remoteUser, req.SudoPassword, fwScript)
		if fwE != nil {
			res.FirewallStatus = "firewall change failed: " + strings.TrimSpace(fwErr)
		} else {
			res.FirewallStatus = strings.TrimSpace(fwOut)
			res.Steps = append(res.Steps, "Opened TCP "+strconv.Itoa(req.BridgePort)+" in the firewall for all addresses")
		}
		if res.RelayHost != "" {
			_, port, _ := net.SplitHostPort(req.RelayListen)
			if _, fwErr, fwE := runRemoteRoot(cl, remoteUser, req.SudoPassword, "bash -c "+shellQuote(firewall.Script())+" bash open "+port); fwE != nil {
				res.FirewallStatus += "; relay port: " + strings.TrimSpace(fwErr)
			} else {
				res.Steps = append(res.Steps, "Opened TCP "+port+" in the firewall for the relay")
			}
		}
	} else {
		res.FirewallStatus = "skipped"
	}

	if req.AutoPair && s != nil && id != nil {
		roots := "all"
		if isTermux {
			roots = "home"
		}
		return pairSSHAgent(ctx, s, id, req, res, cl, runUser, cliCommand, roots, isTermux)
	}
	return res, nil
}

func pairSSHAgent(ctx context.Context, s *storage.Store, id *auth.Identity, req Request, res Result, cl *ssh.Client, runUser func(string, string) (string, string, error), remoteCommand, roots string, isTermux bool) (Result, error) {
	identityRaw, details, err := runUser(remoteCommand+"identity", "")
	if err != nil {
		return res, fmt.Errorf("remote identity failed: %w (%s)", err, details)
	}
	var remote protocol.Device
	if json.Unmarshal([]byte(identityRaw), &remote) != nil || remote.Version != 1 || len(remote.ID) != 64 {
		return res, errors.New("invalid Covey identity returned by target")
	}
	peer, err := s.Peer(remote.ID)
	existing := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return res, err
	}
	if existing && peer.Status != "paired" && peer.Status != "outbound" {
		return res, fmt.Errorf("the existing Covey relationship is %s; review it in Devices", peer.Status)
	}
	var inv protocol.Invitation
	if !existing {
		invRaw, details, err := runUser(remoteCommand+"invite --manual", "")
		if err != nil {
			return res, fmt.Errorf("remote invite failed: %w (%s)", err, details)
		}
		if json.Unmarshal([]byte(invRaw), &inv) != nil || inv.ID != remote.ID {
			return res, errors.New("the invitation does not match the SSH-verified Covey identity")
		}
	}
	type pairTarget struct {
		route    string
		endpoint string
		provider interface {
			ID() string
			Dial(context.Context, transport.Candidate) (net.Conn, error)
		}
		iface  string
		direct bool
	}
	var targets []pairTarget
	lanEp := ""
	if res.LanIP != "" {
		lanEp = net.JoinHostPort(res.LanIP, strconv.Itoa(req.BridgePort))
	}
	if inv.LANEndpoint != "" {
		lanEp = inv.LANEndpoint
	} else if existing {
		if saved, err := s.Connection(remote.ID, nil); err == nil && saved.LanEndpoint != "" {
			lanEp = saved.LanEndpoint
		}
	}
	tsEp := ""
	if res.TailscaleIP != "" {
		tsEp = net.JoinHostPort(res.TailscaleIP, strconv.Itoa(req.BridgePort))
	}
	addLAN := func() {
		if lanEp == "" || !req.Tailnet.allows("direct") {
			return
		}
		iface := req.LocalIface
		cidr := req.LocalCIDR
		if iface == "" {
			iface = "lo"
		}
		if cidr == "" {
			cidr = "127.0.0.1/8"
		}
		if dp, de := direct.NewCIDR(iface, cidr); de == nil && dp.Check(lanEp) == nil {
			targets = append(targets, pairTarget{
				route:    "lan",
				endpoint: lanEp,
				provider: dp,
				iface:    dp.Interface,
				direct:   true,
			})
		}
	}
	addTailnet := func() {
		if tsEp == "" || !req.Tailnet.allows("tailnet") {
			return
		}
		_, sys, sock, ok, _ := queryTailnetStatus(ctx, req.Tailnet)
		if !ok {
			return
		}
		var prov transport.Provider
		if sys {
			prov = &tailscaled.Provider{}
		} else if sock != "" {
			prov = &tailnet.Provider{Control: tailnetipc.Client{Socket: sock}}
		}
		if prov != nil {
			targets = append(targets, pairTarget{
				route:    "tailnet",
				endpoint: tsEp,
				provider: prov,
				direct:   false,
			})
		}
	}
	addWireGuard := func() {
		if !req.Tailnet.allows("wireguard") {
			return
		}
		wgIP := res.WireGuardIP
		if wgIP == "" && req.Transport == "wireguard" {
			if res.ResolvedHost != "" {
				wgIP = res.ResolvedHost
			} else {
				wgIP = req.Host
			}
		}
		if wgIP == "" {
			return
		}
		wp := &wireguard.Provider{
			StateDir: req.Tailnet.StateDir,
			Control:  tailnetipc.Client{Socket: filepath.Join(req.Tailnet.StateDir, "wireguard", "control.sock")},
		}
		targets = append(targets, pairTarget{
			route:    "wireguard",
			endpoint: net.JoinHostPort(wgIP, strconv.Itoa(req.BridgePort)),
			provider: wp,
			direct:   false,
		})
	}
	switch req.Transport {
	case "direct", "adb":
		addLAN()
	case "tailnet":
		addTailnet()
	case "wireguard":
		addWireGuard()
	default:
		preferTailnet := req.PreferredRoute == "tailnet" || (req.PreferredRoute == "" && res.ViaTailnet)
		if preferTailnet {
			addTailnet()
			addWireGuard()
			addLAN()
		} else {
			addLAN()
			addWireGuard()
			addTailnet()
		}
	}
	if req.PrivilegedSetup {
		targets = append(targets, pairTarget{
			route: "ssh-setup", endpoint: net.JoinHostPort("127.0.0.1", strconv.Itoa(req.BridgePort)),
			provider: sshPairRoute{connection: cl},
		})
	}
	if len(targets) == 0 {
		return res, errors.New("cannot determine reachable Covey endpoint (LAN, Tailscale, or WireGuard) for auto-pairing")
	}
	var lastPairErr error
	for _, t := range targets {
		cand := transport.Candidate{DeviceID: remote.ID, Endpoint: t.endpoint, Interface: t.iface, Transport: t.provider.ID(), Direct: t.direct}
		pc := client.New(id, s, t.provider, cand)
		approve := func() error {
			cmd := remoteCommand + fmt.Sprintf("approve %s %s 8760h 1099511627776", shellQuote(id.ID), roots)
			if _, details, err := runUser(cmd, ""); err != nil {
				return fmt.Errorf("remote approve failed: %w (%s)", err, details)
			}
			return nil
		}
		if !existing {
			if pe := requestPairWithRetry(ctx, pc, inv, id.Name); pe != nil {
				pc.Close()
				lastPairErr = fmt.Errorf("auto-pair request to %s (%s) failed: %w", t.endpoint, t.route, pe)
				continue
			}
			if err := approve(); err != nil {
				pc.Close()
				return res, err
			}
		}
		finishErr := pc.FinishPair(ctx)
		if peer.Status == "outbound" && errors.Is(finishErr, client.ErrPairApprovalPending) {
			if err := approve(); err != nil {
				pc.Close()
				return res, err
			}
			finishErr = pc.FinishPair(ctx)
		}
		pc.Close()
		if finishErr != nil {
			lastPairErr = fmt.Errorf("could not verify the pairing over %s: %w", t.route, finishErr)
			if existing {
				continue
			}
			return res, lastPairErr
		}
		if isTermux && req.AllowTermuxFiles {
			command := remoteCommand + "termux-files-access " + shellQuote(id.ID) + " allow"
			if _, details, e := runUser(command, ""); e != nil {
				return res, fmt.Errorf("Termux file management approval failed: %w (%s)", e, details)
			}
		}

		if req.AllowSyncControl {
			command := remoteCommand + "sync-control-access " + shellQuote(id.ID) + " allow"
			if _, details, e := runUser(command, ""); e != nil {
				return res, fmt.Errorf("sync control approval failed: %w (%s)", e, details)
			}
		}
		if len(req.TargetAccess) > 0 {
			command := remoteCommand + "access " + shellQuote(id.ID) + " set " + shellQuote(strings.Join(req.TargetAccess, ","))
			if _, details, e := runUser(command, ""); e != nil {
				res.AccessError = strings.TrimSpace(firstNonEmpty(details, e.Error()))
			} else {
				res.Steps = append(res.Steps, "Set this device's access on the target")
			}
		}
		wgEp := ""
		if res.WireGuardIP != "" {
			wgEp = net.JoinHostPort(res.WireGuardIP, strconv.Itoa(req.BridgePort))
		}
		fallbacks := []string{"lan"}
		if tsEp != "" {
			fallbacks = append(fallbacks, "tailnet")
		}
		if wgEp != "" {
			fallbacks = append(fallbacks, "wireguard")
		}
		if existing {
			if err := s.RecordVerifiedEndpoint(remote.ID, t.route, t.endpoint); err != nil {
				return res, err
			}
		} else {
			activeRoute, activeEndpoint := t.route, t.endpoint
			if activeRoute == "ssh-setup" {
				activeRoute, activeEndpoint = "lan", ""
			}
			_, _ = s.Connection(remote.ID, &storage.Connection{
				Transport:          activeRoute,
				PreferredTransport: "auto",
				Endpoint:           activeEndpoint,
				LanEndpoint:        lanEp,
				TailnetEndpoint:    tsEp,
				WireGuardEndpoint:  wgEp,
				FallbackTransports: fallbacks,
			})
		}
		if len(req.RelayJoin) > 0 {
			args := make([]string, len(req.RelayJoin))
			for i, a := range req.RelayJoin {
				args[i] = shellQuote(a)
			}
			if out, details, err := runUser(remoteCommand+strings.Join(args, " "), ""); err != nil {
				res.RelayError = strings.TrimSpace(firstNonEmpty(details, out, err.Error()))
			} else {
				res.RelayJoined = true
				res.Steps = append(res.Steps, "Joined the owner's covey-relay servers")
			}
		}
		res.PairedPeerID = remote.ID
		res.PairedRoute = t.route
		res.PairedEndpoint = t.endpoint
		action := "Auto-paired"
		if existing {
			action = "Verified existing pairing"
		}
		res.Steps = append(res.Steps, action+" via "+t.route+" with "+remote.Name+" ("+t.endpoint+")")
		return res, nil
	}
	return res, lastPairErr
}

func requestPairWithRetry(ctx context.Context, pc *client.Client, inv protocol.Invitation, name string) error {
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		if _, err = pc.RequestPair(ctx, inv, name); err == nil {
			return nil
		}
		if attempt < 3 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(350 * time.Millisecond):
			}
		}
	}
	return err
}

func firstNonEmpty(values ...string) string { return fileutil.FirstNonEmpty(values...) }

// installApp puts the desktop app (and optionally its panel icon at login) on a Linux x86_64
// target. A failure is reported in the result; the daemon is already installed and paired.
func installApp(cl *ssh.Client, req Request, platform, remoteState, remoteCLI string, findLocalArt func(string) string,
	wrapUser func(string) string, runUser func(string, string) (string, string, error), res *Result) {
	if platform != "linux-x86_64" {
		res.AppError = "the desktop app is only bundled for Linux x86_64"
		return
	}
	tarball := findLocalArt("covey-linux-x64.tar.gz")
	if tarball == "" {
		res.AppError = "the desktop app bundle (covey-linux-x64.tar.gz) is not available on this device"
		return
	}
	appDir := remoteState + "/app"
	staged := remoteState + "/app-install/covey-linux-x64.tar.gz"
	if err := streamUploadSSH(cl, tarball, staged, wrapUser); err != nil {
		res.AppError = err.Error()
		return
	}
	extract := fmt.Sprintf(`set -e
d=%[1]s
rm -rf "$d.new" "$d.old"
mkdir -p "$d.new"
tar xzf %[2]s -C "$d.new" --strip-components=1
rm -rf %[3]s
[ -x "$d.new/covey" ]
if [ -d "$d" ]; then mv "$d" "$d.old"; fi
mv "$d.new" "$d"
rm -rf "$d.old"`, shellQuote(appDir), shellQuote(staged), shellQuote(path.Dir(staged)))
	if _, details, err := runUser("bash -c "+shellQuote(extract), ""); err != nil {
		res.AppError = "unpack the desktop app: " + strings.TrimSpace(firstNonEmpty(details, err.Error()))
		return
	}
	res.AppInstalled = true
	res.Steps = append(res.Steps, "Installed the Covey desktop app")
	if !req.InstallTray {
		return
	}
	tray := fmt.Sprintf("%s --state %s tray autostart on --app %s", shellQuote(remoteCLI), shellQuote(remoteState), shellQuote(appDir+"/covey"))
	if _, details, err := runUser(tray, ""); err != nil {
		res.AppError = "panel icon at login: " + strings.TrimSpace(firstNonEmpty(details, err.Error()))
		return
	}
	res.TrayEnabled = true
	res.Steps = append(res.Steps, "Panel icon starts at login")
}

func isLoopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// missingSetupFiles tells the owner how to get the files this app does not carry.
func missingSetupFiles(platform string) error {
	return fmt.Errorf("this app carries no Covey %s for %s: add that version's setup package in Settings → Add-ons → Offline packages", protocol.AppVersion, platform)
}
