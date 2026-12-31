//go:build !slim || agents || mcp

// Device reachability for the Covey MCP: fresh and stale addresses, the SSH routes that work (Covey's NAME.covey and Tailscale), ADB over Wi-Fi state, adb_connect, and device_wake (a silent push wake, a bounded wait for a direct link, an optional keep-awake lease) that the device tools also run on their own when a device does not answer.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	gwsocket "covey/internal/netgw/socket"
	"covey/internal/storage"
)

// freshAddress is how recently an address must have been seen to count as current.
const freshAddress = 15 * time.Minute

func deviceTools() []mcpTool {
	return []mcpTool{
		{Name: "device_wake", Description: "Wake a sleeping or unreachable device with Covey's silent push (never a sound or vibration), wait up to `wait` seconds for a direct LAN or Tailscale link and report the route. The device tools do this on their own once when a device does not answer. keep_awake_minutes (Android, needs ADB) keeps the screen on and Doze off for testing, then restores the recorded settings; 0 ends the lease now.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "reason": "Why (shown in the result and logs).", "wait": "integer: Seconds to wait for a direct link (default 30, max 90).", "keep_awake_minutes": "integer: Hold the device awake this long (1–120; 0 ends the lease).", "package": "string: With keep_awake_minutes: the app under test to exempt from Doze."}, "device"),
			run:    toolDeviceWake},
		{Name: "adb_connect", Description: "Connect ADB over Wi-Fi to a paired Android device: wakes it if needed, finds its current Wi-Fi address, runs adb connect to port 5555 and returns the serial and state. When the phone asks its owner to allow debugging, it notifies them there and waits up to 45 s; if still unanswered the state is \"waiting for approval on PHONE\" (not a failure: call again once they accept). Says plainly when wireless debugging is off.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "port": "integer: ADB port (default 5555)."}, "device"),
			run:    toolADBConnect},
	}
}

// --- addresses and routes ---

type deviceAddress struct {
	Address string `json:"address"`
	Network string `json:"network,omitempty"`
	State   string `json:"state"` // fresh or stale
	Age     string `json:"age"`
	seen    int64
}

func ageText(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

// peerAddresses lists a peer's recorded addresses newest first, one entry per address: the
// newest is fresh when seen within freshAddress, the others are stale with their age.
func peerAddresses(records []storage.EndpointObservation, now time.Time) []deviceAddress {
	var out []deviceAddress
	seen := map[string]int{}
	for _, r := range records {
		at := r.Observed
		if at > 1e12 {
			at /= 1000
		}
		if i, ok := seen[r.Endpoint]; ok {
			if at > out[i].seen {
				out[i].seen = at
			}
			continue
		}
		seen[r.Endpoint] = len(out)
		network := r.Network
		if network == "agents" {
			network = "" // announced by the agent, not tied to an interface
		}
		out = append(out, deviceAddress{Address: r.Endpoint, Network: network, seen: at})
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].seen > out[j-1].seen; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	for i := range out {
		age := now.Sub(time.Unix(out[i].seen, 0))
		out[i].Age = ageText(age)
		out[i].State = "stale"
		if i == 0 && age <= freshAddress {
			out[i].State = "fresh"
		}
	}
	return out
}

type tailnetPeer struct {
	Host   string `json:"host"`
	IP     string `json:"ip"`
	Online bool   `json:"online"`
	SSH    string `json:"ssh,omitempty"`
}

// tailnetPeers reads `tailscale status --json` (system tailscaled), keyed by MagicDNS label.
func tailnetPeers(ctx context.Context) map[string]tailnetPeer {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "tailscale", "status", "--json").Output()
	if err != nil {
		return nil
	}
	var st struct {
		Peer map[string]struct {
			DNSName      string
			OS           string
			Online       bool
			TailscaleIPs []string
		}
	}
	if json.Unmarshal(out, &st) != nil {
		return nil
	}
	peers := map[string]tailnetPeer{}
	for _, p := range st.Peer {
		label, _, _ := strings.Cut(p.DNSName, ".")
		if label == "" {
			continue
		}
		tp := tailnetPeer{Host: label, Online: p.Online}
		if len(p.TailscaleIPs) > 0 {
			tp.IP = p.TailscaleIPs[0]
		}
		if p.OS == "android" {
			tp.SSH = "ssh termux@" + label // Covey's Termux SSH on the phone's tailnet node
		} else {
			tp.SSH = "ssh " + label
		}
		peers[strings.ToLower(label)] = tp
	}
	return peers
}

// sshRoutes are the SSH commands for a peer: NAME.covey always goes through Covey (LAN,
// Tailscale or relay with a push wake); the plain NAME is also a Tailscale MagicDNS name, so
// it is ambiguous and not offered.
func (e *mcpEnv) sshRoutes(peer string, tail map[string]tailnetPeer) map[string]any {
	name, ok := e.sshName(peer)
	if !ok {
		return nil
	}
	r := map[string]any{"covey": "ssh " + name + ".covey"}
	if tp, ok := tail[strings.ToLower(name)]; ok {
		r["tailscale"] = tp.SSH
		r["tailscale_online"] = tp.Online
	}
	return r
}

// --- ADB ---

type adbDevice struct {
	Serial string `json:"serial"`
	State  string `json:"state"`
}

func adbDevices(ctx context.Context) ([]adbDevice, bool) {
	if _, err := exec.LookPath("adb"); err != nil {
		return nil, false
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "adb", "devices").Output()
	if err != nil {
		return nil, true
	}
	var list []adbDevice
	for _, l := range strings.Split(string(out), "\n")[1:] {
		f := strings.Fields(l)
		if len(f) >= 2 {
			list = append(list, adbDevice{Serial: f[0], State: f[1]})
		}
	}
	return list, true
}

func tcpOpen(ctx context.Context, addr string, d time.Duration) bool {
	cctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	c, err := (&gwsocket.Dialer{}).DialContext(cctx, "tcp", addr)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// adbState reports ADB over Wi-Fi for an Android peer at its fresh address.
func adbState(ctx context.Context, addrs []deviceAddress, devices []adbDevice, haveADB bool) map[string]any {
	if len(addrs) == 0 || addrs[0].State != "fresh" {
		return map[string]any{"wifi": "unknown: no fresh address (device_wake first)"}
	}
	host, _, err := net.SplitHostPort(addrs[0].Address)
	if err != nil {
		return nil
	}
	out := map[string]any{"wifi_ip": host}
	serial := net.JoinHostPort(host, "5555")
	out["port_5555_open"] = tcpOpen(ctx, serial, 1500*time.Millisecond)
	if !haveADB {
		out["adb"] = "not installed on this device"
		return out
	}
	for _, d := range devices {
		if h, _, err := net.SplitHostPort(d.Serial); err == nil && h == host {
			out["serial"], out["state"] = d.Serial, d.State
		}
	}
	return out
}

// --- wake ---

// unreachable reports errors that mean the device did not answer (asleep, off the network).
func unreachable(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	for _, k := range []string{"cannot reach", "i/o timeout", "connection refused", "no route to host", "offline",
		"deadline exceeded", "not answering", "timed out", "host is down", "network is unreachable", "connection reset"} {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

type wakeReport struct {
	Device  string `json:"device"`
	Reason  string `json:"reason,omitempty"`
	Pushed  bool   `json:"push_sent"`
	Online  bool   `json:"online"`
	Route   string `json:"route,omitempty"`
	Address string `json:"address,omitempty"`
	Waited  string `json:"waited"`
	Note    string `json:"note,omitempty"`
}

// wakePeer asks the relay to reach the peer (which wakes a dozing phone with a silent,
// data-only push), then waits for a direct link. It never rings or vibrates.
func (e *mcpEnv) wakePeer(ctx context.Context, peer, reason string, wait time.Duration) wakeReport {
	start := time.Now()
	rep := wakeReport{Device: e.peerName(peer), Reason: reason}
	read := func(mode string, d time.Duration) (map[string]any, error) {
		cctx, cancel := context.WithTimeout(ctx, d)
		defer cancel()
		out, err := e.cli(cctx, nil, nil, append(e.routeFlags(), "peer-status", peer, mode)...)
		if err != nil {
			return nil, err
		}
		var m map[string]any
		return m, json.Unmarshal(out, &m)
	}
	label := func(m map[string]any) string {
		t, _ := m["transport"].(string)
		ep, _ := m["endpoint"].(string)
		rep.Address = ep
		return t
	}
	if m, err := read("local", 5*time.Second); err == nil && m["status"] != "sleeping" {
		if t := label(m); t != "" {
			rep.Online, rep.Route = true, t
			rep.Waited = time.Since(start).Round(time.Second).String()
			rep.Note = "already reachable"
			return rep
		}
	}
	m, err := read("refresh", 30*time.Second)
	rep.Pushed = true
	if err != nil {
		rep.Note = "relay could not reach it: " + err.Error()
	} else if t := label(m); t != "" && t != "relay" {
		rep.Online, rep.Route = true, t
	}
	for !rep.Online && time.Since(start) < wait && ctx.Err() == nil {
		if m, err := read("local", 4*time.Second); err == nil && m["status"] != "sleeping" {
			if t := label(m); t != "" {
				rep.Online, rep.Route = true, t
				break
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}
	if !rep.Online && err == nil {
		rep.Online, rep.Route = true, "relay"
		rep.Note = "awake on the relay only; no direct LAN or Tailscale link within the wait"
	}
	rep.Waited = time.Since(start).Round(time.Second).String()
	return rep
}

// withWake runs a device tool and, when the named device does not answer, wakes it once and
// retries, adding what happened to the result.
func withWake(run func(ctx context.Context, e *mcpEnv, a map[string]any) (any, error)) func(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	return func(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
		v, err := run(ctx, e, a)
		if !unreachable(err) || ctx.Err() != nil {
			return v, err
		}
		peer, derr := e.device(ctx, argString(a, "device"))
		if derr != nil || peer == "" {
			return v, err
		}
		rep := e.wakePeer(ctx, peer, "auto: the device did not answer", 30*time.Second)
		if !rep.Online {
			b, _ := json.Marshal(rep)
			return nil, fmt.Errorf("%w (woke it with a silent push, still unreachable: %s)", err, b)
		}
		v, err = run(ctx, e, a)
		if err != nil {
			return nil, fmt.Errorf("%w (after a silent wake; route %s)", err, rep.Route)
		}
		if img, ok := v.(mcpImage); ok {
			img.Note = strings.TrimSpace(img.Note + " (woke " + rep.Device + " first)")
			return img, nil
		}
		return map[string]any{"result": v, "woke": rep}, nil
	}
}

// --- keep-awake lease (guides/android-testing.md) ---

type awakeLease struct {
	Peer        string   `json:"peer"`
	Serial      string   `json:"serial"`
	Until       string   `json:"until_utc"`
	ScreenOff   string   `json:"screen_off_timeout"`
	StayOn      string   `json:"stay_on_while_plugged_in"`
	DozeOn      bool     `json:"doze_enabled"`
	Whitelisted []string `json:"whitelisted,omitempty"`
}

func leasePath(state, peer string) string {
	return filepath.Join(state, "mcp", "awake-"+shortID(peer)+".json")
}

func adbShell(ctx context.Context, serial string, cmd string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "adb", "-s", serial, "shell", cmd).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// restoreScript puts the recorded settings back and removes only the whitelist entries the
// lease added; com.termux and other earlier entries stay.
func restoreScript(l awakeLease) string {
	var b strings.Builder
	// stay_on_while_plugged_in is what `svc power stayon` changes, so restoring it undoes that.
	fmt.Fprintf(&b, "settings put system screen_off_timeout %s; settings put global stay_on_while_plugged_in %s", shellQuote(l.ScreenOff), shellQuote(l.StayOn))
	if l.DozeOn {
		b.WriteString("; cmd deviceidle enable")
	}
	for _, p := range l.Whitelisted {
		fmt.Fprintf(&b, "; dumpsys deviceidle whitelist -%s", shellQuote(p))
	}
	return b.String()
}

func (e *mcpEnv) startLease(ctx context.Context, peer string, minutes int, pkg string, serial string) (any, error) {
	path := leasePath(e.state, peer)
	if old, err := os.ReadFile(path); err == nil {
		var l awakeLease
		if json.Unmarshal(old, &l) == nil && l.Serial == serial {
			// Extend: keep the values recorded before the first lease.
			l.Until = time.Now().Add(time.Duration(minutes) * time.Minute).UTC().Format(time.RFC3339)
			return e.applyLease(ctx, path, l, pkg, minutes)
		}
	}
	l := awakeLease{Peer: peer, Serial: serial, Until: time.Now().Add(time.Duration(minutes) * time.Minute).UTC().Format(time.RFC3339)}
	var err error
	if l.ScreenOff, err = adbShell(ctx, serial, "settings get system screen_off_timeout"); err != nil {
		return nil, fmt.Errorf("adb %s: %v %s", serial, err, l.ScreenOff)
	}
	l.StayOn, _ = adbShell(ctx, serial, "settings get global stay_on_while_plugged_in")
	doze, _ := adbShell(ctx, serial, "cmd deviceidle enabled deep")
	l.DozeOn = strings.TrimSpace(doze) != "0"
	if l.ScreenOff == "null" || l.ScreenOff == "" {
		l.ScreenOff = "60000"
	}
	if l.StayOn == "null" || l.StayOn == "" {
		l.StayOn = "0"
	}
	return e.applyLease(ctx, path, l, pkg, minutes)
}

func (e *mcpEnv) applyLease(ctx context.Context, path string, l awakeLease, pkg string, minutes int) (any, error) {
	focus, _ := adbShell(ctx, l.Serial, "dumpsys window | grep -m1 mCurrentFocus")
	if pkg != "" && !strings.ContainsAny(pkg, " ;&|'\"$`") {
		list, _ := adbShell(ctx, l.Serial, "dumpsys deviceidle whitelist")
		already := strings.Contains(list, ","+pkg+",")
		for _, w := range l.Whitelisted {
			already = already || w == pkg
		}
		if !already {
			if _, err := adbShell(ctx, l.Serial, "dumpsys deviceidle whitelist +"+pkg); err == nil {
				l.Whitelisted = append(l.Whitelisted, pkg)
			}
		}
	}
	// Wake the screen without touching the foreground app.
	if _, err := adbShell(ctx, l.Serial, "input keyevent KEYCODE_WAKEUP; settings put system screen_off_timeout 1800000; svc power stayon true; cmd deviceidle disable"); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	b, _ := json.MarshalIndent(l, "", "  ")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return nil, err
	}
	// The phone restores itself when the lease ends, even if this server is gone by then.
	// The trailing ": covey-awake-lease" names the timer for pkill; the [e] keeps pkill from
	// matching its own command line.
	timer := fmt.Sprintf("sleep %d; %s; : covey-awake-lease", minutes*60, restoreScript(l))
	_, _ = adbShell(ctx, l.Serial, "pkill -f 'covey-awake-leas[e]'; (setsid sh -c "+shellQuote(timer)+" >/dev/null 2>&1 &)")
	return map[string]any{"lease": l, "foreground": strings.TrimSpace(focus),
		"note": "The phone restores the recorded settings itself at until_utc; keep_awake_minutes=0 ends it now."}, nil
}

func (e *mcpEnv) endLease(ctx context.Context, peer string) (any, error) {
	path := leasePath(e.state, peer)
	raw, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{"lease": "none"}, nil
	}
	var l awakeLease
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, err
	}
	out, err := adbShell(ctx, l.Serial, "pkill -f 'covey-awake-leas[e]'; "+restoreScript(l))
	if err != nil {
		return nil, fmt.Errorf("restore on %s failed (%v %s); the phone's own timer still restores at %s", l.Serial, err, out, l.Until)
	}
	_ = os.Remove(path)
	return map[string]any{"restored": l}, nil
}

func toolDeviceWake(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	peer, err := e.device(ctx, argString(a, "device"))
	if err != nil {
		return nil, err
	}
	if peer == "" {
		return nil, errors.New("this device is awake: name another device")
	}
	if _, set := a["keep_awake_minutes"]; set && argInt(a, "keep_awake_minutes", 0) == 0 {
		return e.endLease(ctx, peer)
	}
	wait := time.Duration(min(max(argInt(a, "wait", 30), 0), 90)) * time.Second
	rep := e.wakePeer(ctx, peer, argString(a, "reason"), wait)
	out := map[string]any{"wake": rep}
	if minutes := argInt(a, "keep_awake_minutes", 0); minutes > 0 {
		minutes = min(minutes, 120)
		serial, err := e.adbSerial(ctx, peer, argInt(a, "port", 5555))
		if err != nil {
			out["keep_awake"] = map[string]any{"error": err.Error()}
			return out, nil
		}
		lease, err := e.startLease(ctx, peer, minutes, argString(a, "package"), serial)
		if err != nil {
			out["keep_awake"] = map[string]any{"error": err.Error()}
		} else {
			out["keep_awake"] = lease
		}
	}
	return out, nil
}

// adbSerial finds or makes the ADB-over-Wi-Fi connection to peer and returns its serial.
func (e *mcpEnv) adbSerial(ctx context.Context, peer string, port int) (string, error) {
	devices, haveADB := adbDevices(ctx)
	if !haveADB {
		return "", errors.New("adb is not installed on this device")
	}
	recs, _ := e.store.EndpointRecords(peer)
	addrs := peerAddresses(recs, time.Now())
	if len(addrs) == 0 || addrs[0].State != "fresh" {
		return "", errors.New("no current Wi-Fi address for " + e.peerName(peer) + " (it may be off this network)")
	}
	host, _, err := net.SplitHostPort(addrs[0].Address)
	if err != nil {
		return "", err
	}
	serial := net.JoinHostPort(host, strconv.Itoa(port))
	for _, d := range devices {
		if d.Serial == serial && d.State == "device" {
			return serial, nil
		}
	}
	if !tcpOpen(ctx, serial, 2*time.Second) {
		return "", fmt.Errorf("wireless debugging is off on %s (nothing listens on %s): turn it on over USB with `adb tcpip %d`, or pair it in Developer options → Wireless debugging", e.peerName(peer), serial, port)
	}
	if err := adbConnect(ctx, serial, e.peerName(peer)); err != nil {
		return "", err
	}
	return serial, nil
}

// adbApproval is adb_connect's error while the phone asks its owner to allow this computer.
type adbApproval struct{ serial, phone string }

func (a *adbApproval) Error() string {
	return a.phone + " is asking whether to allow debugging from this computer (" + a.serial + "): accept \"Allow debugging\" on the phone, then call again"
}

// adbConnect connects adb to serial once; *adbApproval means that the phone waits for its owner.
func adbConnect(ctx context.Context, serial, phone string) error {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(cctx, "adb", "connect", serial).CombinedOutput()
	out := strings.TrimSpace(string(raw))
	// "failed to authenticate" is what adb says when the phone has the key but no answer yet.
	if state := adbDeviceState(cctx, serial); state == "device" {
		return nil
	} else if state == "unauthorized" || state == "authorizing" || strings.Contains(out, "failed to authenticate") {
		return &adbApproval{serial, phone}
	} else if err != nil || strings.Contains(out, "failed") || strings.Contains(out, "unable") || state == "" {
		return fmt.Errorf("adb connect %s: %s", serial, firstNonEmptyString(out, "no answer"))
	} else {
		return fmt.Errorf("adb connected to %s but its state is %q", serial, state)
	}
}

// adbDeviceState is serial's state in "adb devices", empty when it is not listed.
func adbDeviceState(ctx context.Context, serial string) string {
	devices, _ := adbDevices(ctx)
	for _, d := range devices {
		if d.Serial == serial {
			return d.State
		}
	}
	return ""
}

// adbApprovalPoll is how often waitADBApproval looks again.
var adbApprovalPoll = 2 * time.Second

// waitADBApproval waits up to d for the owner to accept the prompt on the phone. An open
// connection is left alone, because a new one would close the prompt.
func waitADBApproval(ctx context.Context, a *adbApproval, d time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	for {
		switch adbDeviceState(ctx, a.serial) {
		case "device":
			return true
		case "unauthorized", "authorizing":
		default:
			if adbConnect(ctx, a.serial, a.phone) == nil {
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(adbApprovalPoll):
		}
	}
}

func toolADBConnect(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	peer, err := e.device(ctx, argString(a, "device"))
	if err != nil {
		return nil, err
	}
	if peer == "" {
		return nil, errors.New("name the Android device to connect to")
	}
	port := argInt(a, "port", 5555)
	serial, err := e.adbSerial(ctx, peer, port)
	var rep *wakeReport
	var approval *adbApproval
	if err != nil && !errors.As(err, &approval) && !strings.Contains(err.Error(), "not installed") && !strings.Contains(err.Error(), "wireless debugging is off") {
		r := e.wakePeer(ctx, peer, "adb_connect", 30*time.Second)
		rep = &r
		serial, err = e.adbSerial(ctx, peer, port)
	}
	if errors.As(err, &approval) {
		// The phone shows the prompt; a notification there helps when its screen is off.
		_, nerr := toolNotify(ctx, e, map[string]any{"device": peer,
			"message": "Allow debugging from this computer? Accept the prompt on this phone."})
		if !waitADBApproval(ctx, approval, 45*time.Second) {
			out := map[string]any{"serial": approval.serial, "state": "waiting for approval on " + approval.phone, "notified": nerr == nil,
				"hint": "Accept \"Allow debugging\" on the phone, then call adb_connect again. If no prompt shows, unlock the phone and call again."}
			if rep != nil {
				out["woke"] = rep
			}
			return out, nil
		}
		serial, err = approval.serial, nil
	}
	if err != nil {
		if rep != nil {
			return nil, fmt.Errorf("%w (after a silent wake: online=%v route=%s)", err, rep.Online, rep.Route)
		}
		return nil, err
	}
	out := map[string]any{"serial": serial, "state": "device"}
	if rep != nil {
		out["woke"] = rep
	}
	return out, nil
}
