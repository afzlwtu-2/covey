// Add-on programs behind the peer server: each built-in one registers its routes and features; requests for one that is installed separately are handed to its program, which checks the device and its permissions again.
package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"covey/internal/actions"
	"covey/internal/agentwatch"
	"covey/internal/alerts"
	"covey/internal/devmode"
	"covey/internal/features"
	"covey/internal/opgrant"
	"covey/internal/ring"
	"covey/internal/transfer"
	"covey/protocol"
)

const (
	fileShareEndpoint     = "/v1/share/file"
	folderShareEndpoint   = "/v1/share/folder"
	managedUploadEndpoint = "/v1/termux-files/upload"
	managedRemoveEndpoint = "/v1/termux-files/remove-verified"
	desktopEndpoint       = "/v1/desktop"
	// chatPrefix is agentchat.Prefix; kept here so the server does not import the chat runtime.
	chatPrefix = "/v1/chat"
)

const (
	// AgentSSHFeature tells paired devices that this one accepts terminals and commands.
	AgentSSHFeature      = "agent-ssh-v1"
	agentSSHSetupFeature = "agent-ssh-terminal-setup-v1"
	// agentSSHOffFeature tells a paired device that the owner switched Agent SSH off here, so its
	// Terminal button can say where to turn it on instead of only being greyed out.
	agentSSHOffFeature = "agent-ssh-off-v1"
	// ChatFeature tells paired devices that this one serves agent chats.
	ChatFeature = "agent-chat-v1"
)

// programPart is what an add-on built into this program adds to the peer server.
type programPart struct {
	// modules are services with a versioned contract; they register their own routes.
	modules func(s *Server) []features.Module
	routes  func(s *Server, mux *http.ServeMux)
	// features are the capabilities advertised while the given add-ons are on.
	features func(ctx context.Context, s *Server, on features.Inventory) []string
}

var programParts = map[string]programPart{}

// desktopReasonPrefix marks the entry in a feature list that says why the desktop cannot be shown.
const desktopReasonPrefix = "desktop-unavailable:"

// programRoutes lists every route an add-on's program serves, for the Covey that does not contain
// it. TestForwardedRoutesAreComplete compares it with what the programs register.
var programRoutes = map[string][]string{
	"files": {"GET /v1/files/roots", "GET /v1/files/list", "GET /v1/files/stat", "GET /v1/files/range", "GET /v1/files/preview",
		"GET /v1/files/manifest", "GET /v1/files/tar", "GET /v1/files/stream", "GET " + protocol.TerminalFilesPath, "POST " + protocol.TerminalFilesPath,
		"POST " + managedUploadEndpoint, "POST " + managedRemoveEndpoint, "POST " + fileShareEndpoint, "POST " + folderShareEndpoint},
	"share":     {"POST /v1/share/text"},
	"sync":      {"POST /v1/sync/control"},
	"monitor":   {"GET /v1/monitor"},
	"terminal":  {"POST /v1/ssh"},
	"desktop":   {"POST " + desktopEndpoint},
	"developer": {"POST " + devmode.Path},
	"actions":   {"POST " + ring.Path, "GET /v1/actions/presets", "POST /v1/actions/request"},
	"agents": {"POST " + alerts.Path, "GET " + agentwatch.ListPath, "POST " + agentwatch.SubscriptionPath, "POST " + agentwatch.AnswerPath,
		"GET /v1/operate", "POST /v1/operate/tunnel", "POST /v1/operate/expose", chatPrefix, chatPrefix + "/"},
}

// separateFeatures are the capabilities of separate programs that need no question to them. The
// desktop's depend on the running session, so its program is asked (Programs.Features).
func (s *Server) separateFeatures(ctx context.Context, id string, on features.Inventory) []string {
	var out []string
	add := func(module string, names ...string) {
		if on.Has(module) {
			out = append(out, names...)
		}
	}
	switch id {
	case "files":
		add("files.host", "remote-files-v1")
		if s.TermuxFiles {
			add("files.host", protocol.TermuxFilesFeature)
		}
		add("files.receive", "quick-share-file-v1", transfer.SharedFolderFeature)
	case "share":
		if !s.DisableTextShare {
			add("share.receive", protocol.TextShareFeature)
		}
	case "sync":
		add("sync", protocol.SyncControlFeature)
	case "monitor":
		add("monitor.host", protocol.MonitorFeature)
	case "actions":
		add("actions", ring.Feature, actions.Feature)
	case "agents":
		add("agents", alerts.Feature)
		add("agents.host", agentwatch.Feature, ChatFeature)
	case "terminal":
		if on.Has("terminal") && !s.DisableAgentSSH && !runsAsLinuxRoot() {
			if !s.agentSSHEnabled(ctx) {
				return []string{agentSSHOffFeature}
			}
			add("terminal", AgentSSHFeature)
			add("files.host", protocol.TerminalFilesFeature)
		}
	case "desktop":
		if on.Has("desktop") {
			return s.Programs.Features(ctx, id)
		}
	}
	return out
}

// Programs runs the add-ons that are installed as separate programs.
type Programs interface {
	// Installed reports whether an add-on's program is there and usable.
	Installed(id string) bool
	// Transport reaches the add-on's program, starting it when needed.
	Transport(id string) http.RoundTripper
	// Features asks the program which capabilities it can offer now.
	Features(ctx context.Context, id string) []string
}

// programOf is the add-on whose program serves a service ("files.host" → "files").
func programOf(module string) string {
	program, _, _ := strings.Cut(module, ".")
	return program
}

// separate reports whether an installed program outside this one serves the add-on.
func (s *Server) separate(id string) bool {
	_, built := programParts[id]
	return !built && s.Programs != nil && programRoutes[id] != nil
}

func (s *Server) programFeatures(ctx context.Context, on features.Inventory) []string {
	var out []string
	for id := range programRoutes {
		if part, ok := programParts[id]; ok && part.features != nil {
			out = append(out, part.features(ctx, s, on)...)
		} else if s.separate(id) && s.Programs.Installed(id) {
			out = append(out, s.separateFeatures(ctx, id, on)...)
		}
	}
	slices.Sort(out)
	return out
}

func (s *Server) addProgramRoutes(mux *http.ServeMux) {
	for id, routes := range programRoutes {
		if part, ok := programParts[id]; ok {
			if part.routes != nil {
				part.routes(s, mux)
			}
			continue
		}
		if s.separate(id) {
			for _, route := range routes {
				mux.HandleFunc(route, s.forward(id))
			}
		}
	}
}

// Headers from Covey to an add-on's program. They are never accepted from a paired device.
const (
	peerCertHeader = "X-Covey-Peer-Cert"
	peerAddrHeader = "X-Covey-Peer-Addr"
)

// forward hands a request to the add-on's program, with who sent it.
func (s *Server) forward(id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.Programs.Installed(id) {
			fail(w, http.StatusNotFound, "service_unavailable")
			return
		}
		if r.Header.Get("Upgrade") != "" {
			defer HoldSession()()
			if id == "terminal" && s.Stats != nil {
				s.Stats.ActiveSSH.Add(1)
				defer s.Stats.ActiveSSH.Add(-1)
			}
		}
		// The program bounds each request; here the connection only has to keep moving.
		control := http.NewResponseController(w)
		_ = control.SetWriteDeadline(time.Time{})
		if r.Body != nil && r.Body != http.NoBody {
			r.Body = readCloser{&streamReader{Reader: r.Body, deadline: streamDeadline{set: control.SetReadDeadline}}, r.Body}
		}
		proxy := newProgramProxy(s.Programs.Transport(id), base64.StdEncoding.EncodeToString(r.TLS.PeerCertificates[0].Raw), r.RemoteAddr)
		proxy.ServeHTTP(movingWriter{w, &streamDeadline{set: control.SetWriteDeadline}}, r)
	}
}

// movingWriter gives each write its own deadline, so a stalled device cannot hold a stream.
type movingWriter struct {
	http.ResponseWriter
	deadline *streamDeadline
}

func (w movingWriter) Write(p []byte) (int, error) {
	w.deadline.renew()
	return w.ResponseWriter.Write(p)
}
func (w movingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// ProgramHandler serves the peer API inside an add-on's program, on the private socket from Covey.
func (s *Server) ProgramHandler() http.Handler {
	s.program = true
	s.slots = make(chan struct{}, 256) // Covey already limits each listener
	next := s.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := base64.StdEncoding.DecodeString(r.Header.Get(peerCertHeader))
		if err != nil {
			fail(w, http.StatusUnauthorized, "client_certificate_required")
			return
		}
		cert, err := x509.ParseCertificate(raw)
		if err != nil {
			fail(w, http.StatusUnauthorized, "client_certificate_required")
			return
		}
		r.TLS = &tls.ConnectionState{HandshakeComplete: true, PeerCertificates: []*x509.Certificate{cert}}
		r.RemoteAddr = r.Header.Get(peerAddrHeader)
		r.Header.Del(peerCertHeader)
		r.Header.Del(peerAddrHeader)
		next.ServeHTTP(w, r)
	})
}

// The types of the agents' routes, which the Covey without that add-on only hands on.

// AgentWatch is this device's side of the chat alerts of paired devices.
type AgentWatch struct {
	State string
}

// ExposedPort is a port of a chat device served on this device's localhost.
type ExposedPort struct {
	Peer       string `json:"peer"`
	Port       int    `json:"port"`        // on this device
	RemotePort int    `json:"remote_port"` // on the peer
	Until      int64  `json:"until"`       // Unix ms
}

// OperateHooks connect the operate routes to the agent.
type OperateHooks struct {
	Grants *opgrant.Store
	// Browser is the address of this device's browser CDP endpoint, starting one when needed;
	// opts is the tunnel target's query (accounts, visible, browser, profile).
	Browser func(ctx context.Context, opts url.Values) (string, error)
	// Profiles lists the signed-in browser profiles here (for the accounts scope).
	Profiles func() any
	// BrowserDone runs when a browser tunnel with these options ends (Firefox write-back).
	BrowserDone func(opts url.Values)
	// Expose serves peer's 127.0.0.1:remotePort on this device's 127.0.0.1:port (another free
	// port when that one is taken) until the time given, and returns the port used.
	Expose func(ctx context.Context, peer string, port, remotePort int, until time.Time) (int, error)
	// Exposed lists peer's ports served here; Unexpose stops one (0: all of them).
	Exposed  func(peer string) []ExposedPort
	Unexpose func(peer string, port int) error
}
