// A private Secret Service per Antigravity account: a small D-Bus bus that serves one account's keyring item (STATE/agentchat/agy-keyrings/<account>.json, from a Covey sign-in or an imported aisw profile) while forwarding non-Antigravity keyring lookups (such as `gh`) to the desktop Secret Service, so agy chats on different accounts run at once without breaking desktop CLI auth.
package agentchat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

const (
	ssName       = "org.freedesktop.secrets"
	ssPath       = dbus.ObjectPath("/org/freedesktop/secrets")
	ssService    = "org.freedesktop.Secret.Service"
	ssCollection = "org.freedesktop.Secret.Collection"
	ssItem       = "org.freedesktop.Secret.Item"
	ssSession    = "org.freedesktop.Secret.Session"
	ssLogin      = dbus.ObjectPath("/org/freedesktop/secrets/collection/login")
	ssDefault    = dbus.ObjectPath("/org/freedesktop/secrets/aliases/default")
)

// keyringIdle is how long an unused private keyring keeps running.
var keyringIdle = 2 * time.Minute

// ssSecret is the Secret Service's (oayays) secret.
type ssSecret struct {
	Session     dbus.ObjectPath
	Parameters  []byte
	Value       []byte
	ContentType string
}

type ssStored struct {
	Label       string            `json:"label"`
	Attributes  map[string]string `json:"attributes"`
	Value       []byte            `json:"value"`
	ContentType string            `json:"content_type,omitempty"`
}

type ssFile struct {
	SeededFrom int64      `json:"seeded_from,omitempty"` // the aisw secret's mtime (unix ns)
	Items      []ssStored `json:"items"`
}

// agyKeyring is one account's private bus and Secret Service.
type agyKeyring struct {
	account  string
	file     string
	dir      string
	addr     string
	hostAddr string // desktop session bus address for forwarding non-Antigravity keyring lookups
	daemon   *exec.Cmd
	exited   chan struct{} // closed when the bus daemon has exited
	conn     *dbus.Conn

	hostMu   sync.Mutex
	hostConn *dbus.Conn

	mu          sync.Mutex
	items       map[dbus.ObjectPath]*ssStored
	props       map[dbus.ObjectPath]*prop.Properties
	proxied     map[dbus.ObjectPath]dbus.ObjectPath // private proxy path → host desktop item path
	hostToProxy map[dbus.ObjectPath]dbus.ObjectPath // host desktop item path → private proxy path
	coll        *prop.Properties
	seq         int
	refs        int
	idle        *time.Timer
}

// agyAccountEnv returns the environment that runs agy as account with its own keyring, and a
// release function. It needs dbus-daemon (on Android: pkg install dbus).
func (m *Manager) agyAccountEnv(ctx context.Context, account string) (map[string]string, func(), error) {
	return m.agyEnv(ctx, account, false)
}

// agyEnv is agyAccountEnv; empty allows a keyring with nothing in it yet, for a sign-in.
func (m *Manager) agyEnv(ctx context.Context, account string, empty bool) (map[string]string, func(), error) {
	m.keyringMu.Lock()
	defer m.keyringMu.Unlock()
	if m.keyrings == nil {
		m.keyrings = map[string]*agyKeyring{}
	}
	k := m.keyrings[account]
	if k == nil || k.dead() {
		var err error
		if k, err = m.startKeyring(ctx, account, empty); err != nil {
			label := account
			if b := m.heldBorrow("agy", account); b != nil {
				label = "borrowed from " + firstNonEmpty(b.PeerName, b.Peer)
			}
			return nil, nil, fmt.Errorf("%w: this Antigravity sign-in (%s) needs its own keyring: %w", ErrBadRequest, label, err)
		}
		m.keyrings[account] = k
	}
	k.mu.Lock()
	k.refs++
	if k.idle != nil {
		k.idle.Stop()
		k.idle = nil
	}
	k.mu.Unlock()
	var once sync.Once
	release := func() {
		once.Do(func() {
			k.mu.Lock()
			defer k.mu.Unlock()
			k.refs--
			if k.refs == 0 {
				k.idle = time.AfterFunc(keyringIdle, func() {
					m.keyringMu.Lock()
					defer m.keyringMu.Unlock()
					k.mu.Lock()
					busy := k.refs > 0
					k.mu.Unlock()
					if !busy && m.keyrings[account] == k {
						delete(m.keyrings, account)
						k.close()
					}
				})
			}
		})
	}
	return map[string]string{"DBUS_SESSION_BUS_ADDRESS": k.addr}, release, nil
}

// stopKeyrings ends every private keyring (when the manager stops).
func (m *Manager) stopKeyrings() {
	m.keyringMu.Lock()
	defer m.keyringMu.Unlock()
	for a, k := range m.keyrings {
		k.close()
		delete(m.keyrings, a)
	}
}

// errNoDbus means this device cannot give an Antigravity account its own keyring.
var errNoDbus = errors.New("dbus-daemon is not installed, so agy accounts cannot run side by side")

func (m *Manager) startKeyring(ctx context.Context, account string, empty bool) (*agyKeyring, error) {
	daemon := m.Launcher.lookPath("dbus-daemon")
	if daemon == "" {
		if runtime.GOOS == "android" {
			return nil, fmt.Errorf("%w; install it in the Terminal with: pkg install dbus", errNoDbus)
		}
		return nil, errNoDbus
	}
	k := &agyKeyring{
		account:     account,
		items:       map[dbus.ObjectPath]*ssStored{},
		props:       map[dbus.ObjectPath]*prop.Properties{},
		proxied:     map[dbus.ObjectPath]dbus.ObjectPath{},
		hostToProxy: map[dbus.ObjectPath]dbus.ObjectPath{},
		file:        m.agyKeyringFile(account),
		hostAddr:    m.hostBusAddr(),
	}
	if b := m.heldBorrow("agy", account); b != nil {
		k.file = filepath.Join(m.heldBorrowDir(*b), b.credential())
	}
	if err := os.MkdirAll(filepath.Dir(k.file), 0o700); err != nil {
		return nil, err
	}
	// A short directory: unix socket paths are limited to about 100 bytes.
	dir, err := os.MkdirTemp("", "covey-kr-")
	if err != nil {
		return nil, err
	}
	k.dir = dir
	conf := filepath.Join(dir, "bus.conf")
	sock := filepath.Join(dir, "bus")
	if err := os.WriteFile(conf, []byte(`<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:path=`+sock+`</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`), 0o600); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	cmd := exec.Command(daemon, "--config-file="+conf, "--nofork", "--nopidfile", "--print-address=1")
	cmd.Env = m.Launcher.environ()
	setProcAttr(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	k.daemon = cmd
	addrCh := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(out).ReadString('\n')
		addrCh <- strings.TrimSpace(line)
		_, _ = bufio.NewReader(out).WriteTo(discard{})
	}()
	k.exited = make(chan struct{})
	go func() { _ = cmd.Wait(); close(k.exited) }()
	select {
	case k.addr = <-addrCh:
	case <-time.After(5 * time.Second):
	case <-ctx.Done():
	}
	if k.addr == "" {
		k.close()
		return nil, errors.New("the private keyring bus did not start")
	}
	if err := k.load("", empty); err != nil {
		k.close()
		return nil, err
	}
	if err := k.serve(); err != nil {
		k.close()
		return nil, fmt.Errorf("private keyring: %w", err)
	}
	return k, nil
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func (k *agyKeyring) dead() bool {
	if k.conn == nil || !k.conn.Connected() {
		return true
	}
	select {
	case <-k.exited:
		return true
	default:
		return false
	}
}

func (k *agyKeyring) close() {
	k.hostMu.Lock()
	if k.hostConn != nil {
		_ = k.hostConn.Close()
		k.hostConn = nil
	}
	k.hostMu.Unlock()
	if k.conn != nil {
		_ = k.conn.Close()
	}
	if k.daemon != nil && k.daemon.Process != nil {
		_ = killGroup(k.daemon, true)
	}
	if k.dir != "" {
		_ = os.RemoveAll(k.dir)
	}
}

// hostBusAddr finds the desktop session D-Bus address so non-Antigravity keyring lookups
// (such as `gh`) can pass through to the user's real Secret Service.
func (m *Manager) hostBusAddr() string {
	env := m.Launcher.environ()
	if a := strings.TrimSpace(envValue(env, "DBUS_SESSION_BUS_ADDRESS")); a != "" {
		return a
	}
	if dir := strings.TrimSpace(envValue(env, "XDG_RUNTIME_DIR")); dir != "" {
		sock := filepath.Join(dir, "bus")
		if _, err := os.Stat(sock); err == nil {
			return "unix:path=" + sock
		}
	}
	if m.Launcher == nil || m.Launcher.Env == nil {
		sock := fmt.Sprintf("/run/user/%d/bus", os.Getuid())
		if _, err := os.Stat(sock); err == nil {
			return "unix:path=" + sock
		}
	}
	return ""
}

// isPrivateAgyAttrs reports whether Secret Service attributes belong to Antigravity (so they
// stay strictly isolated in this account's private keyring and never fall back to the desktop
// keyring).
func (k *agyKeyring) isPrivateAgyAttrs(attrs map[string]string) bool {
	if len(attrs) == 0 {
		return true
	}
	for key, val := range attrs {
		lk, lv := strings.ToLower(key), strings.ToLower(val)
		if strings.Contains(lv, "antigravity") || strings.Contains(lk, "antigravity") {
			return true
		}
		if (lk == "service" || lk == "application") && (lv == "gemini" || strings.HasPrefix(lv, "agy")) {
			return true
		}
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, it := range k.items {
		if matches(it.Attributes, attrs) {
			return true
		}
	}
	return false
}

func (k *agyKeyring) dialHost() (*dbus.Conn, error) {
	if k.hostAddr == "" || k.hostAddr == k.addr {
		return nil, errors.New("no host session bus")
	}
	k.hostMu.Lock()
	defer k.hostMu.Unlock()
	if k.hostConn != nil && k.hostConn.Connected() {
		return k.hostConn, nil
	}
	if k.hostConn != nil {
		_ = k.hostConn.Close()
		k.hostConn = nil
	}
	conn, err := dbus.Connect(k.hostAddr)
	if err != nil {
		return nil, err
	}
	k.hostConn = conn
	return conn, nil
}

func (k *agyKeyring) resetHostConn(conn *dbus.Conn) {
	k.hostMu.Lock()
	if k.hostConn == conn {
		_ = k.hostConn.Close()
		k.hostConn = nil
	}
	k.hostMu.Unlock()
}

func (k *agyKeyring) hostSearch(attrs map[string]string) []dbus.ObjectPath {
	conn, err := k.dialHost()
	if err != nil {
		return nil
	}
	var unlocked, locked []dbus.ObjectPath
	if err := conn.Object(ssName, ssPath).Call(ssService+".SearchItems", 0, attrs).Store(&unlocked, &locked); err != nil {
		k.resetHostConn(conn)
		return nil
	}
	if len(unlocked) == 0 {
		return nil
	}
	out := make([]dbus.ObjectPath, 0, len(unlocked))
	for _, hp := range unlocked {
		if pp, err := k.ensureProxyItem(conn, hp, attrs); err == nil {
			out = append(out, pp)
		}
	}
	return out
}

func (k *agyKeyring) ensureProxyItem(conn *dbus.Conn, hp dbus.ObjectPath, fallbackAttrs map[string]string) (dbus.ObjectPath, error) {
	k.mu.Lock()
	if existing, ok := k.hostToProxy[hp]; ok {
		k.mu.Unlock()
		return existing, nil
	}
	k.mu.Unlock()

	label := ""
	attrs := map[string]string{}
	for a, v := range fallbackAttrs {
		attrs[a] = v
	}
	obj := conn.Object(ssName, hp)
	if v, err := obj.GetProperty(ssItem + ".Label"); err == nil {
		_ = v.Store(&label)
	}
	if v, err := obj.GetProperty(ssItem + ".Attributes"); err == nil {
		var m map[string]string
		if v.Store(&m) == nil && len(m) > 0 {
			attrs = m
		}
	}

	k.mu.Lock()
	if existing, ok := k.hostToProxy[hp]; ok {
		k.mu.Unlock()
		return existing, nil
	}
	k.seq++
	pp := dbus.ObjectPath(fmt.Sprintf("%s/host_%d", ssLogin, k.seq))
	k.proxied[pp] = hp
	k.hostToProxy[hp] = pp
	k.mu.Unlock()

	if err := k.conn.Export(&ssProxyItemObj{k: k, path: pp, hostPath: hp}, pp, ssItem); err != nil {
		k.mu.Lock()
		delete(k.proxied, pp)
		delete(k.hostToProxy, hp)
		k.mu.Unlock()
		return "", err
	}
	if _, err := prop.Export(k.conn, pp, prop.Map{ssItem: {
		"Locked":     {Value: false, Emit: prop.EmitFalse},
		"Attributes": {Value: attrs, Emit: prop.EmitFalse},
		"Label":      {Value: label, Emit: prop.EmitFalse},
		"Created":    {Value: uint64(0), Emit: prop.EmitFalse},
		"Modified":   {Value: uint64(0), Emit: prop.EmitFalse},
	}}); err != nil {
		return "", err
	}
	return pp, nil
}

func (k *agyKeyring) hostGetSecret(hp dbus.ObjectPath) (ssSecret, error) {
	conn, err := k.dialHost()
	if err != nil {
		return ssSecret{}, err
	}
	var ignored dbus.Variant
	var hostSess dbus.ObjectPath
	if err := conn.Object(ssName, ssPath).Call(ssService+".OpenSession", 0, "plain", dbus.MakeVariant("")).Store(&ignored, &hostSess); err != nil {
		k.resetHostConn(conn)
		return ssSecret{}, err
	}
	defer func() { _ = conn.Object(ssName, hostSess).Call(ssSession+".Close", 0).Err }()
	var sec ssSecret
	if err := conn.Object(ssName, hp).Call(ssItem+".GetSecret", 0, hostSess).Store(&sec); err != nil {
		return ssSecret{}, err
	}
	return sec, nil
}

func (k *agyKeyring) hostSetSecret(hp dbus.ObjectPath, value []byte, contentType string) error {
	conn, err := k.dialHost()
	if err != nil {
		return err
	}
	var ignored dbus.Variant
	var hostSess dbus.ObjectPath
	if err := conn.Object(ssName, ssPath).Call(ssService+".OpenSession", 0, "plain", dbus.MakeVariant("")).Store(&ignored, &hostSess); err != nil {
		k.resetHostConn(conn)
		return err
	}
	defer func() { _ = conn.Object(ssName, hostSess).Call(ssSession+".Close", 0).Err }()
	if contentType == "" {
		contentType = "text/plain"
	}
	return conn.Object(ssName, hp).Call(ssItem+".SetSecret", 0, ssSecret{
		Session: hostSess, Parameters: []byte{}, Value: value, ContentType: contentType,
	}).Err
}

func (k *agyKeyring) hostCreateItem(props map[string]dbus.Variant, attrs map[string]string, value []byte, contentType string, replace bool) (dbus.ObjectPath, error) {
	conn, err := k.dialHost()
	if err != nil {
		return "", err
	}
	var ignored dbus.Variant
	var hostSess dbus.ObjectPath
	if err := conn.Object(ssName, ssPath).Call(ssService+".OpenSession", 0, "plain", dbus.MakeVariant("")).Store(&ignored, &hostSess); err != nil {
		k.resetHostConn(conn)
		return "", err
	}
	defer func() { _ = conn.Object(ssName, hostSess).Call(ssSession+".Close", 0).Err }()
	collPath := ssDefault
	var alias dbus.ObjectPath
	if err := conn.Object(ssName, ssPath).Call(ssService+".ReadAlias", 0, "default").Store(&alias); err == nil && alias != "" && alias != "/" {
		collPath = alias
	}
	if contentType == "" {
		contentType = "text/plain"
	}
	var hp, prompt dbus.ObjectPath
	if err := conn.Object(ssName, collPath).Call(ssCollection+".CreateItem", 0, props, ssSecret{
		Session: hostSess, Parameters: []byte{}, Value: value, ContentType: contentType,
	}, replace).Store(&hp, &prompt); err != nil {
		return "", err
	}
	if hp == "" || hp == "/" {
		return "", errors.New("desktop keyring did not create item")
	}
	return k.ensureProxyItem(conn, hp, attrs)
}

func (k *agyKeyring) hostDeleteItem(hp dbus.ObjectPath) error {
	conn, err := k.dialHost()
	if err != nil {
		return err
	}
	var prompt dbus.ObjectPath
	return conn.Object(ssName, hp).Call(ssItem+".Delete", 0).Store(&prompt)
}

// load reads the stored items, then (re)seeds the account's item from an aisw profile folder
// (aiswDir, when importing) that is newer than the last seed.
func (k *agyKeyring) load(aiswDir string, empty bool) error {
	var f ssFile
	if raw, err := os.ReadFile(k.file); err == nil {
		_ = json.Unmarshal(raw, &f)
	}
	k.mu.Lock()
	for i := range f.Items {
		it := f.Items[i]
		k.seq++
		k.items[dbus.ObjectPath(fmt.Sprintf("%s/%d", ssLogin, k.seq))] = &it
	}
	k.mu.Unlock()
	return k.reseedFrom(aiswDir, f.SeededFrom, empty)
}

// reseedFrom copies the account's aisw profile into the keyring when aisw's copy is newer.
// An account Covey signed in itself has no aisw profile and keeps what agy stored.
func (k *agyKeyring) reseedFrom(aiswDir string, seeded int64, empty bool) error {
	secretPath := filepath.Join(aiswDir, "keyring-secret.json")
	st, err := os.Stat(secretPath)
	if aiswDir == "" || err != nil {
		k.mu.Lock()
		n := len(k.items)
		k.mu.Unlock()
		if n == 0 && !empty {
			return fmt.Errorf("%w: Antigravity account %q is not signed in; sign it in under Agents → Accounts", ErrBadRequest, k.account)
		}
		return nil
	}
	if st.ModTime().UnixNano() <= seeded {
		return nil
	}
	var meta struct {
		Service string `json:"service"`
		Account string `json:"account"`
	}
	raw, err := os.ReadFile(filepath.Join(aiswDir, "keyring.json"))
	if err != nil || json.Unmarshal(raw, &meta) != nil || meta.Service == "" || meta.Account == "" {
		return fmt.Errorf("aisw's Antigravity profile %q has no keyring entry", k.account)
	}
	value, err := os.ReadFile(secretPath)
	if err != nil {
		return err
	}
	attrs := map[string]string{"service": meta.Service, "username": meta.Account}
	k.mu.Lock()
	var found *ssStored
	for _, it := range k.items {
		if matches(it.Attributes, attrs) {
			found = it
		}
	}
	if found == nil {
		k.seq++
		found = &ssStored{Attributes: attrs}
		k.items[dbus.ObjectPath(fmt.Sprintf("%s/%d", ssLogin, k.seq))] = found
	}
	found.Label = fmt.Sprintf("Password for '%s' on '%s'", meta.Account, meta.Service)
	found.Value = []byte(strings.TrimSpace(string(value)))
	found.ContentType = "text/plain"
	k.mu.Unlock()
	return k.save(st.ModTime().UnixNano())
}

func (k *agyKeyring) save(seeded int64) error {
	k.mu.Lock()
	f := ssFile{SeededFrom: seeded}
	if seeded == 0 {
		var old ssFile
		if raw, err := os.ReadFile(k.file); err == nil && json.Unmarshal(raw, &old) == nil {
			f.SeededFrom = old.SeededFrom
		}
	}
	for _, it := range k.items {
		f.Items = append(f.Items, *it)
	}
	k.mu.Unlock()
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return writeAtomic(k.file, b)
}

func matches(have, want map[string]string) bool {
	for key, v := range want {
		if have[key] != v {
			return false
		}
	}
	return true
}

// serve connects to the private bus, takes the Secret Service name and exports its objects.
func (k *agyKeyring) serve() error {
	conn, err := dbus.Connect(k.addr)
	if err != nil {
		return err
	}
	k.conn = conn
	if reply, err := conn.RequestName(ssName, dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		return fmt.Errorf("could not own %s (%v)", ssName, err)
	}
	svc := &ssServiceObj{k: k}
	if err := conn.Export(svc, ssPath, ssService); err != nil {
		return err
	}
	if _, err := prop.Export(conn, ssPath, prop.Map{ssService: {
		"Collections": {Value: []dbus.ObjectPath{ssLogin}, Emit: prop.EmitFalse},
	}}); err != nil {
		return err
	}
	coll := &ssCollectionObj{k: k}
	for _, p := range []dbus.ObjectPath{ssLogin, ssDefault} {
		if err := conn.Export(coll, p, ssCollection); err != nil {
			return err
		}
		pp, err := prop.Export(conn, p, prop.Map{ssCollection: {
			"Items":    {Value: k.itemPaths(), Emit: prop.EmitFalse},
			"Label":    {Value: "Login", Emit: prop.EmitFalse},
			"Locked":   {Value: false, Emit: prop.EmitFalse},
			"Created":  {Value: uint64(0), Emit: prop.EmitFalse},
			"Modified": {Value: uint64(0), Emit: prop.EmitFalse},
		}})
		if err != nil {
			return err
		}
		if p == ssLogin {
			k.coll = pp
		}
	}
	k.mu.Lock()
	paths := make([]dbus.ObjectPath, 0, len(k.items))
	for p := range k.items {
		paths = append(paths, p)
	}
	k.mu.Unlock()
	for _, p := range paths {
		if err := k.exportItem(p); err != nil {
			return err
		}
	}
	return nil
}

func (k *agyKeyring) itemPaths() []dbus.ObjectPath {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := make([]dbus.ObjectPath, 0, len(k.items))
	for p := range k.items {
		out = append(out, p)
	}
	return out
}

func (k *agyKeyring) exportItem(p dbus.ObjectPath) error {
	if err := k.conn.Export(&ssItemObj{k: k, path: p}, p, ssItem); err != nil {
		return err
	}
	k.mu.Lock()
	it := k.items[p]
	attrs, label := map[string]string{}, ""
	if it != nil {
		for a, v := range it.Attributes {
			attrs[a] = v
		}
		label = it.Label
	}
	k.mu.Unlock()
	pp, err := prop.Export(k.conn, p, prop.Map{ssItem: {
		"Locked":     {Value: false, Emit: prop.EmitFalse},
		"Attributes": {Value: attrs, Emit: prop.EmitFalse},
		"Label":      {Value: label, Emit: prop.EmitFalse},
		"Created":    {Value: uint64(0), Emit: prop.EmitFalse},
		"Modified":   {Value: uint64(0), Emit: prop.EmitFalse},
	}})
	if err != nil {
		return err
	}
	k.mu.Lock()
	k.props[p] = pp
	k.mu.Unlock()
	if k.coll != nil {
		k.coll.SetMust(ssCollection, "Items", k.itemPaths())
	}
	return nil
}

func (k *agyKeyring) search(attrs map[string]string) []dbus.ObjectPath {
	k.mu.Lock()
	out := []dbus.ObjectPath{}
	for p, it := range k.items {
		if matches(it.Attributes, attrs) {
			out = append(out, p)
		}
	}
	k.mu.Unlock()
	if len(out) > 0 || k.isPrivateAgyAttrs(attrs) {
		return out
	}
	if hostItems := k.hostSearch(attrs); len(hostItems) > 0 {
		return hostItems
	}
	return out
}

type ssServiceObj struct{ k *agyKeyring }

func (s *ssServiceObj) OpenSession(algorithm string, _ dbus.Variant) (dbus.Variant, dbus.ObjectPath, *dbus.Error) {
	if algorithm != "plain" {
		return dbus.MakeVariant(""), "/", dbus.NewError("org.freedesktop.DBus.Error.NotSupported", []any{"only plain sessions"})
	}
	s.k.mu.Lock()
	s.k.seq++
	p := dbus.ObjectPath(fmt.Sprintf("/org/freedesktop/secrets/session/%d", s.k.seq))
	s.k.mu.Unlock()
	_ = s.k.conn.Export(ssSessionObj{k: s.k, path: p}, p, ssSession)
	return dbus.MakeVariant(""), p, nil
}

func (s *ssServiceObj) SearchItems(attrs map[string]string) ([]dbus.ObjectPath, []dbus.ObjectPath, *dbus.Error) {
	return s.k.search(attrs), []dbus.ObjectPath{}, nil
}

func (s *ssServiceObj) Unlock(objects []dbus.ObjectPath) ([]dbus.ObjectPath, dbus.ObjectPath, *dbus.Error) {
	return objects, "/", nil
}

func (s *ssServiceObj) Lock(objects []dbus.ObjectPath) ([]dbus.ObjectPath, dbus.ObjectPath, *dbus.Error) {
	return []dbus.ObjectPath{}, "/", nil
}

func (s *ssServiceObj) GetSecrets(items []dbus.ObjectPath, session dbus.ObjectPath) (map[dbus.ObjectPath]ssSecret, *dbus.Error) {
	out := map[dbus.ObjectPath]ssSecret{}
	var proxyPaths [][2]dbus.ObjectPath
	s.k.mu.Lock()
	for _, p := range items {
		if it := s.k.items[p]; it != nil {
			out[p] = ssSecret{Session: session, Parameters: []byte{}, Value: it.Value, ContentType: it.ContentType}
		} else if hp, ok := s.k.proxied[p]; ok {
			proxyPaths = append(proxyPaths, [2]dbus.ObjectPath{p, hp})
		}
	}
	s.k.mu.Unlock()
	for _, pair := range proxyPaths {
		if sec, err := s.k.hostGetSecret(pair[1]); err == nil {
			out[pair[0]] = ssSecret{Session: session, Parameters: []byte{}, Value: sec.Value, ContentType: sec.ContentType}
		}
	}
	return out, nil
}

func (s *ssServiceObj) ReadAlias(name string) (dbus.ObjectPath, *dbus.Error) {
	if name == "default" || name == "login" {
		return ssLogin, nil
	}
	return "/", nil
}

func (s *ssServiceObj) SetAlias(string, dbus.ObjectPath) *dbus.Error { return nil }

func (s *ssServiceObj) CreateCollection(map[string]dbus.Variant, string) (dbus.ObjectPath, dbus.ObjectPath, *dbus.Error) {
	return ssLogin, "/", nil
}

type ssCollectionObj struct{ k *agyKeyring }

func (c *ssCollectionObj) SearchItems(attrs map[string]string) ([]dbus.ObjectPath, *dbus.Error) {
	return c.k.search(attrs), nil
}

func (c *ssCollectionObj) CreateItem(props map[string]dbus.Variant, secret ssSecret, replace bool) (dbus.ObjectPath, dbus.ObjectPath, *dbus.Error) {
	attrs := map[string]string{}
	if v, ok := props[ssItem+".Attributes"]; ok {
		_ = v.Store(&attrs)
	}
	label := ""
	if v, ok := props[ssItem+".Label"]; ok {
		_ = v.Store(&label)
	}
	k := c.k
	if !k.isPrivateAgyAttrs(attrs) && k.hostAddr != "" {
		if pp, err := k.hostCreateItem(props, attrs, secret.Value, secret.ContentType, replace); err == nil {
			return pp, "/", nil
		}
	}
	var path dbus.ObjectPath
	k.mu.Lock()
	if replace {
		for p, it := range k.items {
			if len(it.Attributes) == len(attrs) && matches(it.Attributes, attrs) {
				path = p
				it.Label, it.Value, it.ContentType = label, secret.Value, secret.ContentType
			}
		}
	}
	fresh := path == ""
	if fresh {
		k.seq++
		path = dbus.ObjectPath(fmt.Sprintf("%s/%d", ssLogin, k.seq))
		k.items[path] = &ssStored{Label: label, Attributes: attrs, Value: secret.Value, ContentType: secret.ContentType}
	}
	k.mu.Unlock()
	if fresh {
		if err := k.exportItem(path); err != nil {
			return "/", "/", dbus.MakeFailedError(err)
		}
	}
	if err := k.save(0); err != nil {
		return "/", "/", dbus.MakeFailedError(err)
	}
	return path, "/", nil
}

func (c *ssCollectionObj) Delete() (dbus.ObjectPath, *dbus.Error) {
	return "/", dbus.NewError("org.freedesktop.DBus.Error.NotSupported", []any{"the login collection stays"})
}

type ssItemObj struct {
	k    *agyKeyring
	path dbus.ObjectPath
}

func (i *ssItemObj) GetSecret(session dbus.ObjectPath) (ssSecret, *dbus.Error) {
	i.k.mu.Lock()
	defer i.k.mu.Unlock()
	it := i.k.items[i.path]
	if it == nil {
		return ssSecret{}, dbus.NewError("org.freedesktop.Secret.Error.NoSuchObject", []any{"no such item"})
	}
	return ssSecret{Session: session, Parameters: []byte{}, Value: it.Value, ContentType: it.ContentType}, nil
}

func (i *ssItemObj) SetSecret(secret ssSecret) *dbus.Error {
	i.k.mu.Lock()
	if it := i.k.items[i.path]; it != nil {
		it.Value, it.ContentType = secret.Value, secret.ContentType
	}
	i.k.mu.Unlock()
	if err := i.k.save(0); err != nil {
		return dbus.MakeFailedError(err)
	}
	return nil
}

func (i *ssItemObj) Delete() (dbus.ObjectPath, *dbus.Error) {
	k := i.k
	k.mu.Lock()
	delete(k.items, i.path)
	delete(k.props, i.path)
	k.mu.Unlock()
	_ = k.conn.Export(nil, i.path, ssItem)
	if k.coll != nil {
		k.coll.SetMust(ssCollection, "Items", k.itemPaths())
	}
	if err := k.save(0); err != nil {
		return "/", dbus.MakeFailedError(err)
	}
	return "/", nil
}

type ssProxyItemObj struct {
	k        *agyKeyring
	path     dbus.ObjectPath
	hostPath dbus.ObjectPath
}

func (i *ssProxyItemObj) GetSecret(session dbus.ObjectPath) (ssSecret, *dbus.Error) {
	sec, err := i.k.hostGetSecret(i.hostPath)
	if err != nil {
		return ssSecret{}, dbus.NewError("org.freedesktop.Secret.Error.NoSuchObject", []any{err.Error()})
	}
	return ssSecret{Session: session, Parameters: []byte{}, Value: sec.Value, ContentType: sec.ContentType}, nil
}

func (i *ssProxyItemObj) SetSecret(secret ssSecret) *dbus.Error {
	if err := i.k.hostSetSecret(i.hostPath, secret.Value, secret.ContentType); err != nil {
		return dbus.MakeFailedError(err)
	}
	return nil
}

func (i *ssProxyItemObj) Delete() (dbus.ObjectPath, *dbus.Error) {
	if err := i.k.hostDeleteItem(i.hostPath); err != nil {
		return "/", dbus.MakeFailedError(err)
	}
	i.k.mu.Lock()
	delete(i.k.proxied, i.path)
	delete(i.k.hostToProxy, i.hostPath)
	i.k.mu.Unlock()
	_ = i.k.conn.Export(nil, i.path, ssItem)
	return "/", nil
}

type ssSessionObj struct {
	k    *agyKeyring
	path dbus.ObjectPath
}

func (s ssSessionObj) Close() *dbus.Error {
	_ = s.k.conn.Export(nil, s.path, ssSession)
	return nil
}

// coveyAgyAccounts are the Antigravity accounts Covey holds: a private keyring file with a
// sign-in in it (from agy login in Covey, or imported from aisw).
func (m *Manager) coveyAgyAccounts() []string {
	dir := filepath.Join(m.State, "agentchat", "agy-keyrings")
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		file := strings.TrimSuffix(e.Name(), "."+parkedSignin)
		name, ok := strings.CutSuffix(file, ".json")
		if !ok || e.IsDir() || !loginNameRE.MatchString(name) {
			continue
		}
		if m.isCoveyAgy(name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// isCoveyAgy reports whether account is an Antigravity sign-in Covey holds itself.
func (m *Manager) isCoveyAgy(account string) bool {
	if account == "" {
		return false
	}
	if !loginNameRE.MatchString(account) {
		return false
	}
	file := m.agyKeyringFile(account)
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		// A lent seat is parked, on a Hub as an encrypted recovery copy: it is still held here
		// (as a parked Claude Code or Codex sign-in is), so the Hub keeps listing and lending it.
		raw, _, err = m.readRecovery(file + "." + parkedSignin)
	}
	if err != nil {
		return false
	}
	var f ssFile
	if json.Unmarshal(raw, &f) != nil {
		return false
	}
	for _, it := range f.Items {
		if len(it.Value) > 0 {
			return true
		}
	}
	return false
}
