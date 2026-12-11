// A private Secret Service per Antigravity account: a small D-Bus bus that serves one account's keyring item (seeded from its aisw profile), so agy chats on different accounts run at once without switching aisw.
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
	account string
	file    string
	dir     string
	addr    string
	daemon  *exec.Cmd
	exited  chan struct{} // closed when the bus daemon has exited
	conn    *dbus.Conn

	mu    sync.Mutex
	items map[dbus.ObjectPath]*ssStored
	props map[dbus.ObjectPath]*prop.Properties
	coll  *prop.Properties
	seq   int
	refs  int
	idle  *time.Timer
}

// agyAccountEnv returns the environment that runs agy as account with its own keyring, and a
// release function. Without dbus-daemon it reports an error, and callers fall back to aisw.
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
			if empty || m.isCoveyAgy(account) {
				// No aisw profile to switch to instead.
				return nil, nil, fmt.Errorf("%w: Antigravity account %q needs its own keyring: %w", ErrBadRequest, account, err)
			}
			return nil, nil, err
		}
		m.keyrings[account] = k
	} else if err := k.reseed(m.aiswAgyDir(account), empty); err != nil {
		return nil, nil, err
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

func (m *Manager) aiswAgyDir(account string) string {
	return filepath.Join(envValue(m.Launcher.environ(), "HOME"), ".aisw", "profiles", "antigravity", account)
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
	k := &agyKeyring{account: account, items: map[dbus.ObjectPath]*ssStored{}, props: map[dbus.ObjectPath]*prop.Properties{},
		file: filepath.Join(m.State, "agentchat", "agy-keyrings", account+".json")}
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
	if err := k.load(m.aiswAgyDir(account), empty); err != nil {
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

// load reads the stored items, then (re)seeds the account's item from aisw when its profile is
// newer than the last seed (the owner signed in again with aisw).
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

func (k *agyKeyring) reseed(aiswDir string, empty bool) error {
	var f ssFile
	if raw, err := os.ReadFile(k.file); err == nil {
		_ = json.Unmarshal(raw, &f)
	}
	return k.reseedFrom(aiswDir, f.SeededFrom, empty)
}

// reseedFrom copies the account's aisw profile into the keyring when aisw's copy is newer.
// An account Covey signed in itself has no aisw profile and keeps what agy stored.
func (k *agyKeyring) reseedFrom(aiswDir string, seeded int64, empty bool) error {
	secretPath := filepath.Join(aiswDir, "keyring-secret.json")
	st, err := os.Stat(secretPath)
	if err != nil {
		k.mu.Lock()
		n := len(k.items)
		k.mu.Unlock()
		if n == 0 && !empty {
			return fmt.Errorf("%w: Antigravity account %q is not signed in (no aisw profile, and Covey holds no sign-in for it)", ErrBadRequest, k.account)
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
	defer k.mu.Unlock()
	out := []dbus.ObjectPath{}
	for p, it := range k.items {
		if matches(it.Attributes, attrs) {
			out = append(out, p)
		}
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
	s.k.mu.Lock()
	defer s.k.mu.Unlock()
	for _, p := range items {
		if it := s.k.items[p]; it != nil {
			out[p] = ssSecret{Session: session, Parameters: []byte{}, Value: it.Value, ContentType: it.ContentType}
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

type ssSessionObj struct {
	k    *agyKeyring
	path dbus.ObjectPath
}

func (s ssSessionObj) Close() *dbus.Error {
	_ = s.k.conn.Export(nil, s.path, ssSession)
	return nil
}

// coveyAgyAccounts are the Antigravity accounts signed in through Covey (agy login against the
// account's private keyring): a keyring file holding a sign-in, and no aisw profile.
func (m *Manager) coveyAgyAccounts() []string {
	dir := filepath.Join(m.State, "agentchat", "agy-keyrings")
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || e.IsDir() || !loginNameRE.MatchString(name) {
			continue
		}
		if m.isCoveyAgy(name) {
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
	if _, err := os.Stat(filepath.Join(m.aiswAgyDir(account), "keyring-secret.json")); err == nil {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(m.State, "agentchat", "agy-keyrings", account+".json"))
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
