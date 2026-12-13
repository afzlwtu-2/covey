// Package peerlink records which link (LAN, Tailscale direct or DERP, WireGuard, Covey relay, ADB) each Covey service last used to reach a paired device, in STATE/links, so the app can show it beside a terminal or file manager.
package peerlink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"covey/internal/transport"
)

// Services whose links are recorded. Other commands (resolve, peer-caps, pairing) probe
// routes and must not change what a terminal or file manager shows.
const (
	ServiceFiles   = "files"
	ServiceSSH     = "ssh"
	ServiceDesktop = "desktop"
	// ServiceChat is the agent's own chat proxy to a paired device's agent chats.
	ServiceChat = "chat"
)

// Tones say how the app colours a link: direct is calm, overlay is a direct tunnel over the
// internet, relayed goes through a relay (slower, and may use mobile data).
const (
	ToneDirect  = "direct"
	ToneOverlay = "overlay"
	ToneRelayed = "relayed"
)

// HeartbeatEvery is how often a process that still holds a link refreshes it; a held link
// whose heartbeat is older than StaleAfter belongs to a process that died without releasing it.
const (
	HeartbeatEvery = 15 * time.Second
	StaleAfter     = 3 * HeartbeatEvery
)

// Link is one service's link to a peer.
type Link struct {
	Peer      string `json:"peer"`
	Service   string `json:"service"`
	Transport string `json:"transport"`           // lan, tailnet, wireguard, relay, adb, ssh
	PathKind  string `json:"path_kind,omitempty"` // direct, derp, peer-relay, direct-lan, wireguard-kernel…
	Endpoint  string `json:"endpoint,omitempty"`
	Interface string `json:"interface,omitempty"`
	Network   string `json:"network,omitempty"` // wifi, ethernet, hotspot, wifi_direct, usb, cellular, lan
	Relay     string `json:"relay,omitempty"`   // Tailscale DERP region
	Direct    bool   `json:"direct"`
	Label     string `json:"label"`  // one short word for a chip
	Tone      string `json:"tone"`   // direct, overlay or relayed
	Detail    string `json:"detail"` // a sentence for the tooltip
	RTTMillis int64  `json:"rtt_ms,omitempty"`
	Since     int64  `json:"since"`          // Unix ms the connection was made
	Seen      int64  `json:"seen"`           // Unix ms of the last heartbeat
	Open      bool   `json:"open"`           // a running process still uses it
	Live      string `json:"live,omitempty"` // set by Verify: in use, answers, not on this network…
	PID       int    `json:"pid,omitempty"`
}

// NormalizeTransport maps provider IDs (direct-lan-v1, tsnet-v1…) to the short names.
func NormalizeTransport(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "direct-lan-v1", "lan", "direct":
		return "lan"
	case "tsnet-v1", "tailscaled-v1", "tailnet", "tailscale":
		return "tailnet"
	case "wireguard-v1", "wireguard":
		return "wireguard"
	case "relay", "covey-relay":
		return "relay"
	case "adb":
		return "adb"
	case "ssh":
		return "ssh"
	}
	return strings.ToLower(strings.TrimSpace(id))
}

// NetworkKind names the local network an interface belongs to.
func NetworkKind(iface string) string {
	low := strings.ToLower(iface)
	switch {
	case low == "":
		return ""
	case strings.HasPrefix(low, "p2p") || strings.HasPrefix(low, "cvp2p"):
		return "wifi_direct"
	case strings.HasPrefix(low, "ap") || strings.HasPrefix(low, "swlan"):
		return "hotspot"
	case strings.HasPrefix(low, "usb") || strings.HasPrefix(low, "rndis"):
		return "usb"
	case strings.HasPrefix(low, "rmnet") || strings.HasPrefix(low, "wwan"):
		return "cellular"
	case strings.HasPrefix(low, "eth") || strings.HasPrefix(low, "en"):
		return "ethernet"
	case strings.HasPrefix(low, "wl"):
		return "wifi"
	}
	return "lan"
}

var networkNames = map[string]string{
	"wifi": "Wi-Fi", "ethernet": "Ethernet", "hotspot": "a hotspot", "wifi_direct": "Wi-Fi Direct",
	"usb": "USB tethering", "cellular": "mobile data", "lan": "the local network",
}

// Describe turns the candidate a connection used into a Link with its label, tone and detail.
func Describe(peer, service string, c transport.Candidate) Link {
	l := Link{
		Peer: strings.ToLower(peer), Service: service,
		Transport: NormalizeTransport(c.Transport), PathKind: c.PathKind,
		Endpoint: c.Endpoint, Interface: c.Interface, Relay: c.Relay, Direct: c.Direct,
		RTTMillis: c.RTT.Milliseconds(),
	}
	where := func(text string) string {
		if l.Endpoint == "" || l.Transport == "relay" {
			return text
		}
		return text + " · " + l.Endpoint
	}
	switch l.Transport {
	case "lan":
		l.Network = NetworkKind(l.Interface)
		l.Label, l.Tone, l.Direct = "LAN", ToneDirect, true
		on := networkNames[l.Network]
		if on == "" {
			on = networkNames["lan"]
		}
		if l.Interface != "" {
			on += " (" + l.Interface + ")"
		}
		l.Detail = where("Direct on " + on)
	case "adb":
		l.Label, l.Tone, l.Direct = "ADB", ToneDirect, true
		l.Detail = where("Direct over ADB")
	case "ssh":
		l.Label, l.Tone = "SSH", ToneOverlay
		l.Detail = where("Through an SSH tunnel")
	case "tailnet":
		switch l.PathKind {
		case "derp":
			l.Label, l.Tone = "DERP", ToneRelayed
			l.Detail = "Tailscale through a DERP relay"
			if l.Relay != "" {
				l.Detail += " (" + l.Relay + ")"
			}
			l.Detail = where(l.Detail)
		case "peer-relay":
			l.Label, l.Tone = "TS relay", ToneRelayed
			l.Detail = where("Tailscale through a peer relay")
		case "direct":
			l.Label, l.Tone, l.Direct = "Tailscale", ToneOverlay, true
			l.Detail = where("Tailscale, direct between the devices")
		default:
			l.Label, l.Tone = "Tailscale", ToneOverlay
			l.Detail = where("Tailscale (direct or relayed is not known yet)")
		}
	case "wireguard":
		switch {
		case l.PathKind == "direct-lan":
			l.Label, l.Tone, l.Direct = "LAN", ToneDirect, true
			l.Detail = where("WireGuard peer reached directly on the local network")
		case strings.HasSuffix(l.PathKind, "-derp") || strings.HasSuffix(l.PathKind, "-peer-relay"):
			l.Label, l.Tone = "WG relay", ToneRelayed
			l.Detail = where("WireGuard through a relay")
		default:
			l.Label, l.Tone = "WireGuard", ToneOverlay
			l.Detail = where("WireGuard tunnel")
		}
	case "relay":
		l.Label, l.Tone, l.Direct = "Relay", ToneRelayed, false
		l.Detail = "Through your Covey relay over the internet (slower; may use mobile data)"
	default:
		l.Label, l.Tone = l.Transport, ToneOverlay
		if l.Label == "" {
			l.Label = "Link"
		}
		l.Detail = where("Connected")
	}
	if l.RTTMillis > 0 {
		l.Detail += fmt.Sprintf(" · %d ms", l.RTTMillis)
	}
	return l
}

func validPeer(peer string) bool {
	if len(peer) != 64 {
		return false
	}
	for _, r := range peer {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}

func validService(service string) bool {
	switch service {
	case ServiceFiles, ServiceSSH, ServiceDesktop, ServiceChat:
		return true
	}
	return false
}

// Dir is the folder that holds one peer's links.
func Dir(stateDir, peer string) string {
	return filepath.Join(stateDir, "links", strings.ToLower(peer))
}

func path(stateDir, peer, service string) (string, error) {
	peer = strings.ToLower(peer)
	if !validPeer(peer) || !validService(service) {
		return "", errors.New("invalid peer link")
	}
	return filepath.Join(Dir(stateDir, peer), service+".json"), nil
}

// Write stores l atomically as STATE/links/<peer>/<service>.json.
func Write(stateDir string, l Link) error {
	p, err := path(stateDir, l.Peer, l.Service)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(l)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), "."+l.Service+"-*.tmp")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), p)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
	}
	return werr
}

func readOne(p string) (Link, bool) {
	data, err := os.ReadFile(p)
	if err != nil {
		return Link{}, false
	}
	var l Link
	if json.Unmarshal(data, &l) != nil {
		return Link{}, false
	}
	return l, true
}

// Read returns a peer's links by service. A held link whose heartbeat stopped reads as closed.
func Read(stateDir, peer string, now time.Time) (map[string]Link, error) {
	peer = strings.ToLower(peer)
	if !validPeer(peer) {
		return nil, errors.New("invalid peer")
	}
	out := map[string]Link{}
	for _, service := range []string{ServiceFiles, ServiceSSH, ServiceDesktop, ServiceChat} {
		p, _ := path(stateDir, peer, service)
		if l, ok := readOne(p); ok {
			if l.Open && now.UnixMilli()-l.Seen > StaleAfter.Milliseconds() {
				l.Open = false
			}
			out[service] = l
		}
	}
	return out, nil
}

// Refresher re-reads a held link's path (Tailscale moving from DERP to direct, for example).
type Refresher func(context.Context, transport.Candidate) (transport.Candidate, error)

type held struct {
	link    Link
	cand    transport.Candidate
	refresh Refresher
}

// Recorder keeps the links one process holds and their heartbeats.
type Recorder struct {
	StateDir string
	Service  string
	Now      func() time.Time
	PID      int

	mu      sync.Mutex
	links   map[string]*held // by peer
	started bool
	stop    chan struct{}
	done    chan struct{}
}

func (r *Recorder) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Use records that this process reaches peer through c, and keeps it marked open until
// Release. refresh (optional) re-reads the path at each heartbeat.
func (r *Recorder) Use(peer string, c transport.Candidate, refresh Refresher) {
	if r == nil || r.StateDir == "" || !validService(r.Service) || !validPeer(strings.ToLower(peer)) {
		return
	}
	now := r.now().UnixMilli()
	l := Describe(peer, r.Service, c)
	l.Since, l.Seen, l.Open, l.PID = now, now, true, r.PID
	r.mu.Lock()
	if r.links == nil {
		r.links = map[string]*held{}
	}
	r.links[l.Peer] = &held{link: l, cand: c, refresh: refresh}
	if !r.started {
		r.started = true
		r.stop, r.done = make(chan struct{}), make(chan struct{})
		go r.loop()
	}
	r.mu.Unlock()
	_ = Write(r.StateDir, l)
	if refresh != nil {
		go r.refreshOne(l.Peer)
	}
}

// ours is whether the file still holds this process's record, not a newer connection's.
func (r *Recorder) ours(l Link) bool {
	p, err := path(r.StateDir, l.Peer, l.Service)
	if err != nil {
		return false
	}
	cur, ok := readOne(p)
	return ok && cur.PID == l.PID && cur.Since == l.Since
}

func (r *Recorder) refreshOne(peer string) {
	r.mu.Lock()
	h := r.links[peer]
	r.mu.Unlock()
	if h == nil || h.refresh == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	c, err := h.refresh(ctx, h.cand)
	cancel()
	if err != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.links[peer] != h || !r.ours(h.link) {
		return
	}
	next := Describe(peer, r.Service, c)
	next.Since, next.Seen, next.Open, next.PID = h.link.Since, r.now().UnixMilli(), true, h.link.PID
	h.link, h.cand = next, c
	_ = Write(r.StateDir, next)
}

// Heartbeat refreshes every held link once; the background loop calls it.
func (r *Recorder) Heartbeat() {
	r.mu.Lock()
	peers := make([]string, 0, len(r.links))
	for peer, h := range r.links {
		if !r.ours(h.link) {
			delete(r.links, peer) // a newer connection took over this peer's record
			continue
		}
		peers = append(peers, peer)
	}
	r.mu.Unlock()
	for _, peer := range peers {
		r.mu.Lock()
		h := r.links[peer]
		r.mu.Unlock()
		if h == nil {
			continue
		}
		if h.refresh != nil {
			r.refreshOne(peer)
			continue
		}
		r.mu.Lock()
		if r.links[peer] == h {
			h.link.Seen = r.now().UnixMilli()
			_ = Write(r.StateDir, h.link)
		}
		r.mu.Unlock()
	}
}

func (r *Recorder) loop() {
	defer close(r.done)
	t := time.NewTicker(HeartbeatEvery)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			r.Heartbeat()
		case <-r.stop:
			return
		}
	}
}

// Release marks every link this process holds as closed (keeping it as the last one used).
func (r *Recorder) Release() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.started {
		close(r.stop)
		r.started = false
		r.mu.Unlock()
		<-r.done
		r.mu.Lock()
	}
	for peer, h := range r.links {
		if r.ours(h.link) {
			h.link.Open, h.link.Seen = false, r.now().UnixMilli()
			_ = Write(r.StateDir, h.link)
		}
		delete(r.links, peer)
	}
	r.mu.Unlock()
}

// Process is this process's recorder; Configure sets it up once the command is known.
var Process = &Recorder{}

// Configure makes this process record links for service under stateDir (no-op for other services).
func Configure(stateDir, service string) {
	Process.mu.Lock()
	Process.StateDir, Process.Service, Process.PID = stateDir, service, os.Getpid()
	Process.mu.Unlock()
}

// Use records a link on the process recorder.
func Use(peer string, c transport.Candidate, refresh Refresher) { Process.Use(peer, c, refresh) }

// Release closes the process recorder's links.
func Release() { Process.Release() }
