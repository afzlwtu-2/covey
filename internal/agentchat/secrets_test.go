// Tests the credential store through the chat API: writes while locked, the secure PIN prompt in a chat, per-chat and New chat unlocks, paired-device grants, use leases for rotating tokens and RAM-only file leases.
package agentchat

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"covey/internal/hubstore"
)

type hubCall struct {
	t   *testing.T
	h   http.Handler
	mu  sync.Mutex
	att []Attention
	// hubLevel is the Agent Hub level the mTLS server would pass on for a paired device.
	hubLevel string
}

func TestRemoteManageMayUnlockStoreForALimitedTime(t *testing.T) {
	m, _ := newTestManager(t)
	c := &hubCall{t: t, h: m.Handler(), hubLevel: "read"}
	if code, _ := c.do("POST", "/hub/store/setup", "", UnlockRequest{PIN: "246810"}); code != 200 {
		t.Fatalf("setup: %d", code)
	}
	// A paired device with no Agent Hub permission can still inspect chat credential readiness
	// and submit the PIN for a single chat or a new-chat ticket.
	c.hubLevel = ""
	if code, out := c.do("GET", "/sessions/credentials", "phone", nil); code != 200 || out["status"] == nil {
		t.Fatalf("new-chat credentials without Hub access: %d %v", code, out)
	}
	if code, out := c.do("POST", "/hub/store/unlock", "phone", UnlockRequest{PIN: "246810", Ticket: true}); code != 200 || out["ticket"] == "" {
		t.Fatalf("ticket unlock without Hub access: %d %v", code, out)
	}
	c.hubLevel = "read"
	open := UnlockRequest{PIN: "246810", Minutes: 5}
	if code, _ := c.do("POST", "/hub/store/unlock", "phone", open); code != http.StatusForbidden {
		t.Fatalf("remote Read opened the entire store: %d", code)
	}
	c.hubLevel = "manage"
	for _, req := range []UnlockRequest{{PIN: open.PIN}, {PIN: open.PIN, Minutes: 481}, {PIN: open.PIN, Minutes: 5, Terminal: true}} {
		if code, _ := c.do("POST", "/hub/store/unlock", "phone", req); code != http.StatusForbidden {
			t.Fatalf("unbounded or out-of-scope remote unlock: %d", code)
		}
	}
	if code, _ := c.do("POST", "/hub/store/unlock", "phone", open); code != 200 {
		t.Fatalf("remote timed Manage unlock: %d", code)
	}
	if status := m.Secrets().Status(); !status.Unlocked || status.Until == 0 {
		t.Fatal("the store did not receive a timed unlock")
	}
}

func (c *hubCall) do(method, path, peer string, in any) (int, map[string]any) {
	c.t.Helper()
	var body *bytes.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	} else {
		body = bytes.NewReader(nil)
	}
	r := httptest.NewRequest(method, Prefix+path, body)
	if peer != "" {
		r.Header.Set(PeerHeader, peer)
		if c.hubLevel != "" {
			r.Header.Set(HubAccessHeader, c.hubLevel)
		}
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestSecretStoreThroughChats(t *testing.T) {
	m, state := newTestManager(t)
	home := envValue(m.Launcher.environ(), "HOME")
	c := &hubCall{t: t, h: m.Handler()}
	m.OnAttention = func(a Attention) { c.mu.Lock(); c.att = append(c.att, a); c.mu.Unlock() }

	if code, out := c.do("GET", "/hub/store", "", nil); code != 200 || out["status"].(map[string]any)["exists"] != false {
		t.Fatalf("status before setup: %d %v", code, out)
	}
	if code, _ := c.do("POST", "/hub/store/setup", "peer1", map[string]string{"pin": "246810"}); code != http.StatusForbidden {
		t.Fatalf("setup from a paired device: %d", code)
	}
	code, out := c.do("POST", "/hub/store/setup", "", map[string]string{"pin": "246810"})
	if code != 200 || len(out["recovery_key"].(string)) != 39 {
		t.Fatalf("setup: %d %v", code, out)
	}
	if st, err := os.Stat(filepath.Join(state, "hub-device.key")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("device key: %v", err)
	}
	// Agents may store a credential while the hub is locked.
	if code, out := c.do("POST", "/hub/secrets/item", "", SecretWrite{Entry: entryNamed("svc/token", "token"), Value: []byte("TOKEN-1")}); code != 200 {
		t.Fatalf("write while locked: %d %v", code, out)
	}
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: home})
	if err != nil {
		t.Fatal(err)
	}
	if code, out := c.do("GET", "/hub/secrets/item?name=svc/token&chat="+info.ID, "", nil); code != http.StatusLocked || out["code"] != "hub_locked" {
		t.Fatalf("locked read: %d %v", code, out)
	}
	// The agent asks; the chat shows the PIN prompt until the owner unlocks it.
	got := make(chan map[string]any, 1)
	go func() {
		_, out := c.do("GET", "/hub/secrets/item?name=svc/token&wait=20&chat="+info.ID, "", nil)
		got <- out
	}()
	waitFor(t, m, info.ID, "the PIN prompt", func(i Info, _ []Item) bool {
		return i.SecretWait != nil && i.SecretWait.Name == "svc/token"
	})
	c.mu.Lock()
	asked := len(c.att) > 0 && c.att[len(c.att)-1].Request == "secret" && c.att[len(c.att)-1].Waiting
	c.mu.Unlock()
	if !asked {
		t.Fatal("no attention for the PIN prompt")
	}
	if code, out := c.do("POST", "/hub/store/unlock", "", UnlockRequest{PIN: "000000", Chat: info.ID}); code != http.StatusUnauthorized || out["code"] != "wrong_pin" {
		t.Fatalf("wrong PIN: %d %v", code, out)
	}
	if code, out := c.do("POST", "/hub/store/unlock", "", UnlockRequest{PIN: "246810", Chat: info.ID}); code != 200 {
		t.Fatalf("unlock: %d %v", code, out)
	}
	select {
	case out := <-got:
		if v, _ := out["value"].(string); v != "VE9LRU4tMQ==" { // base64("TOKEN-1")
			t.Fatalf("read after the PIN: %v", out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the waiting read did not finish")
	}
	waitFor(t, m, info.ID, "the prompt to close", func(i Info, _ []Item) bool {
		return i.SecretWait == nil && i.HubUnlocked && i.Status != StatusWaiting
	})
	// The unlock is this chat's alone: not the device's, nor a paired device's chat of that ID.
	other, _ := m.Create(CreateRequest{Provider: "fake-acp", Cwd: home})
	if code, _ := c.do("GET", "/hub/secrets/item?name=svc/token&chat="+other.ID, "", nil); code != http.StatusLocked {
		t.Fatal("another chat read without the PIN")
	}
	if code, _ := c.do("GET", "/hub/secrets/item?name=svc/token&chat="+info.ID, "peer1", nil); code != http.StatusLocked {
		t.Fatal("a paired device's chat used this chat's unlock")
	}
	if code, _ := c.do("GET", "/hub/secrets/item?name=svc/token", "", nil); code != http.StatusLocked {
		t.Fatal("a read without a chat used a chat's unlock")
	}
	// Stopping the chat keeps its unlock open until explicit Lock, Delete, or Covey agent restart.
	if err := m.Stop(info.ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := c.do("GET", "/hub/secrets/item?name=svc/token&chat="+info.ID, "", nil); code != http.StatusOK || !m.mustInfo(t, info.ID).HubUnlocked {
		t.Fatal("Stop should keep chat credentials unlocked until restart or Lock")
	}
	// Deleting the chat cleans up its unlock.
	if err := m.Delete(info.ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := c.do("GET", "/hub/secrets/item?name=svc/token&chat="+info.ID, "", nil); code != http.StatusLocked {
		t.Fatal("Delete did not revoke chat unlock")
	}
	// New chat: the PIN comes first, as a ticket the new chat claims.
	code, out = c.do("POST", "/hub/store/unlock", "", UnlockRequest{PIN: "246810", Ticket: true})
	ticket, _ := out["ticket"].(string)
	if code != 200 || ticket == "" {
		t.Fatalf("ticket: %d %v", code, out)
	}
	fresh, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: home, HubTicket: ticket})
	if err != nil || !fresh.HubUnlocked {
		t.Fatalf("new chat with a ticket: %+v %v", fresh, err)
	}
	if code, _ := c.do("GET", "/hub/secrets/item?name=svc/token&chat="+fresh.ID, "", nil); code != 200 {
		t.Fatal("the new chat cannot read")
	}
	// A paired device's chat unlocks for itself, and takes a rotating token's use lease.
	if code, _ := c.do("POST", "/hub/secrets/item", "", SecretWrite{Entry: rotating("google/oauth"), Value: []byte("R1")}); code != 200 {
		t.Fatal("rotating write")
	}
	if code, _ := c.do("POST", "/hub/store/unlock", "peer1", UnlockRequest{PIN: "246810"}); code != http.StatusForbidden {
		t.Fatal("a paired device unlocked this whole device")
	}
	if code, out := c.do("POST", "/hub/store/unlock", "peer1", UnlockRequest{PIN: "246810", Chat: "remote-chat"}); code != 200 {
		t.Fatalf("paired unlock: %d %v", code, out)
	}
	if code, out := c.do("POST", "/hub/secrets/lease", "peer1", SecretRead{Name: "google/oauth", Chat: "remote-chat"}); code != 200 || out["lease"] == nil {
		t.Fatalf("lease: %d %v", code, out)
	}
	if code, out := c.do("GET", "/hub/secrets/item?name=google/oauth&chat="+fresh.ID, "", nil); code != http.StatusConflict || out["code"] != "in_use" {
		t.Fatalf("read while another device holds the lease: %d %v", code, out)
	}
	if code, _ := c.do("POST", "/hub/secrets/item", "", SecretWrite{Entry: rotating("google/oauth"), Value: []byte("X")}); code != http.StatusConflict {
		t.Fatal("this device overwrote a token another device holds")
	}
	if code, _ := c.do("POST", "/hub/secrets/item", "peer1", SecretWrite{Entry: entryNamed("google/oauth", "note"), Value: []byte("R2")}); code != 200 {
		t.Fatal("the holder could not write back")
	}
	// Without Agent Hub (manage) a paired device only writes a leased value back.
	if code, out := c.do("POST", "/hub/secrets/item", "peer1", SecretWrite{Entry: entryNamed("peer/new", "token"), Value: []byte("N")}); code != http.StatusForbidden || out["code"] != "hub_access_required" {
		t.Fatalf("a paired device added a credential without manage: %d %v", code, out)
	}
	c.hubLevel = "manage"
	if code, _ := c.do("POST", "/hub/secrets/item", "peer1", SecretWrite{Entry: entryNamed("peer/new", "token"), Value: []byte("N")}); code != 200 {
		t.Fatal("manage could not add a credential")
	}
	c.hubLevel = ""
	if code, _ := c.do("DELETE", "/hub/secrets/lease?name=google/oauth", "peer1", nil); code != 200 {
		t.Fatal("release")
	}
	code, out = c.do("GET", "/hub/secrets/item?name=google/oauth&chat="+fresh.ID, "", nil)
	if code != 200 || out["value"] != "UjI=" || out["entry"].(map[string]any)["kind"] != "token" {
		t.Fatalf("read after write-back: %d %v", code, out)
	}
	// File leases stay private and go away when released.
	code, out = c.do("POST", "/hub/secrets/file", "", SecretRead{Name: "svc/token", Chat: fresh.ID})
	p, _ := out["path"].(string)
	if code != 200 || !strings.HasPrefix(p, filepath.Join(state, "secret-files")) {
		t.Fatalf("file lease: %d %v", code, out)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "TOKEN-1" {
		t.Fatalf("lease file %q %v", b, err)
	}
	if code, _ := c.do("POST", "/hub/secrets/file", "peer1", SecretRead{Name: "svc/token", Chat: "remote-chat"}); code != http.StatusForbidden {
		t.Fatal("a paired device wrote a file lease here")
	}
	if code, _ := c.do("DELETE", "/hub/secrets/file?path="+p, "", nil); code != 200 {
		t.Fatal("release file")
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("released file still there")
	}
	if code, _ := c.do("DELETE", "/hub/secrets/item?name=svc/token", "peer1", nil); code != http.StatusForbidden {
		t.Fatal("a paired device deleted a credential")
	}
	// Lock ends every unlock; the hub and the activity log never carry values.
	c.do("POST", "/hub/store/lock", "", nil)
	if code, _ := c.do("GET", "/hub/secrets/item?name=svc/token&chat="+fresh.ID, "", nil); code != http.StatusLocked || m.mustInfo(t, fresh.ID).HubUnlocked {
		t.Fatal("Lock left the chat unlocked")
	}
	_, hub := c.do("GET", "/hub", "", nil)
	_, act := c.do("GET", "/hub/activity", "", nil)
	b, _ := json.Marshal([]any{hub, act})
	if bytes.Contains(b, []byte("TOKEN-1")) || bytes.Contains(b, []byte("R2")) && bytes.Contains(b, []byte("\"R2\"")) {
		t.Fatal("hub or activity shows a value")
	}
	if hub["store"].(map[string]any)["count"].(float64) != 3 {
		t.Fatalf("hub store: %v", hub["store"])
	}
	if !bytes.Contains(b, []byte(`"wrong_pin"`)) || !bytes.Contains(b, []byte(`"read"`)) {
		t.Fatalf("activity misses reads or wrong PINs: %s", b)
	}
}

func TestSecretPromptTimesOut(t *testing.T) {
	m, _ := newTestManager(t)
	m.OperatorNotes = func() bool { return false }
	home := envValue(m.Launcher.environ(), "HOME")
	c := &hubCall{t: t, h: m.Handler()}
	c.do("POST", "/hub/store/setup", "", map[string]string{"pin": "135790"})
	c.do("POST", "/hub/secrets/item", "", SecretWrite{Entry: entryNamed("a", "password"), Value: []byte("x")})
	info, _ := m.Create(CreateRequest{Provider: "fake-acp", Cwd: home})
	start := time.Now()
	code, out := c.do("GET", "/hub/secrets/item?name=a&wait=1&chat="+info.ID, "", nil)
	if code != http.StatusLocked || time.Since(start) < time.Second || !strings.Contains(out["message"].(string), "nobody entered") {
		t.Fatalf("timeout: %d %v", code, out)
	}
	// After timeout the agent is no longer stuck in StatusWaiting, but one pending PIN prompt
	// stays open in Covey so the owner can unlock later and wake the idle chat.
	if i := m.mustInfo(t, info.ID); i.Status == StatusWaiting || i.SecretWait == nil || !i.SecretWait.TimedOut {
		t.Fatalf("expected timed-out pending prompt: %+v", i)
	}
	// Ending the turn while the PIN prompt is still open must NOT clear the local PIN alert/chime
	// or replace it with a "Finished" alert.
	localResolved := 0
	var afterTurn []Attention
	m.OnLocalResolved = func(Info) { localResolved++ }
	m.OnAttention = func(a Attention) { afterTurn = append(afterTurn, a) }
	s, _ := m.Get(info.ID)
	m.turnDone(s, "")
	if localResolved != 0 {
		t.Fatalf("turnDone cleared local alert while PIN prompt is still open (%d calls)", localResolved)
	}
	if len(afterTurn) != 0 {
		t.Fatalf("turnDone emitted alert while PIN prompt is still open: %+v", afterTurn)
	}
	// Unlocking later clears the pending prompt and delivers a resume message to the idle chat.
	if code, out := c.do("POST", "/sessions/"+info.ID+"/credentials", "", UnlockRequest{PIN: "135790"}); code != http.StatusOK {
		t.Fatalf("late unlock: %d %v", code, out)
	}
	waitFor(t, m, info.ID, "late unlock clears prompt and wakes idle chat", func(i Info, items []Item) bool {
		if i.SecretWait != nil || !i.HubUnlocked {
			return false
		}
		for _, it := range items {
			if it.Kind == KindUser && strings.Contains(it.Text, "Credentials are now unlocked") && strings.Contains(it.Text, "requested: a") {
				return true
			}
		}
		return false
	})
}

func entryNamed(name, kind string) hubEntry { return hubEntry{Name: name, Kind: kind} }

func rotating(name string) hubEntry { return hubEntry{Name: name, Kind: "token", Rotating: true} }

func (m *Manager) mustInfo(t *testing.T, id string) Info {
	t.Helper()
	s, err := m.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return s.Info()
}

// A terminal started with covey secret shell reads with its own grant, which is never logged,
// does not wait for a PIN in a chat, ends with lock and cannot be asked for by a paired device.
func TestSecretTerminalGrant(t *testing.T) {
	m, _ := newTestManager(t)
	c := &hubCall{t: t, h: m.Handler()}
	if code, _ := c.do("POST", "/hub/store/setup", "", map[string]string{"pin": "246810"}); code != 200 {
		t.Fatal("setup", code)
	}
	if code, _ := c.do("POST", "/hub/secrets/item", "", SecretWrite{Entry: entryNamed("svc/token", "token"), Value: []byte("TOKEN-1")}); code != 200 {
		t.Fatal("write", code)
	}
	if code, _ := c.do("POST", "/hub/store/unlock", "peer1", UnlockRequest{PIN: "246810", Terminal: true}); code != http.StatusForbidden {
		t.Fatalf("terminal unlock from a paired device: %d", code)
	}
	if code, _ := c.do("POST", "/hub/store/unlock", "", UnlockRequest{PIN: "000000", Terminal: true}); code != http.StatusUnauthorized {
		t.Fatalf("wrong PIN: %d", code)
	}
	code, out := c.do("POST", "/hub/store/unlock", "", UnlockRequest{PIN: "246810", Terminal: true, Minutes: 30})
	grant, _ := out["ticket"].(string)
	if code != 200 || !strings.HasPrefix(grant, "term-") || len(grant) < 30 {
		t.Fatalf("terminal unlock: %d %v", code, out)
	}
	st := out["status"].(map[string]any)
	if st["unlocked"] == true || st["terminals"] != float64(1) || st["chats"] != nil {
		t.Fatalf("status after a terminal unlock: %v", st)
	}
	if code, out := c.do("GET", "/hub/secrets/item?name=svc/token&chat="+grant, "", nil); code != 200 || out["value"] != "VE9LRU4tMQ==" {
		t.Fatalf("read with the grant: %d %v", code, out)
	}
	// Another terminal's guess is locked at once (no chat to ask in), and so is a paired device
	// presenting the grant.
	start := time.Now()
	if code, _ := c.do("GET", "/hub/secrets/item?name=svc/token&wait=20&chat=term-guess", "", nil); code != http.StatusLocked || time.Since(start) > 5*time.Second {
		t.Fatalf("other terminal: %d after %s", code, time.Since(start))
	}
	if code, _ := c.do("GET", "/hub/secrets/item?name=svc/token&chat="+grant, "peer1", nil); code != http.StatusLocked {
		t.Fatalf("paired device with the grant: %d", code)
	}
	if code, out := c.do("POST", "/hub/secrets/lease", "", SecretRead{Name: "svc/token", Chat: grant}); code != 200 || out["lease"].(map[string]any)["chat"] != "terminal" {
		t.Fatalf("lease with the grant: %d %v", code, out)
	}
	_, act := c.do("GET", "/hub/activity", "", nil)
	b, _ := json.Marshal(act)
	if bytes.Contains(b, []byte(grant)) || !bytes.Contains(b, []byte("for a terminal")) {
		t.Fatalf("activity: %s", b)
	}
	if code, _ := c.do("POST", "/hub/store/lock", "", map[string]string{"chat": grant}); code != 200 {
		t.Fatal("lock", code)
	}
	if code, _ := c.do("GET", "/hub/secrets/item?name=svc/token&chat="+grant, "", nil); code != http.StatusLocked {
		t.Fatalf("read after lock: %d", code)
	}
}

func TestProjectSecretsComeFromTheStore(t *testing.T) {
	m, _ := newTestManager(t)
	st := m.Secrets()
	if _, err := st.Setup("246810"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Put(hubstore.Guess("cloudflare/dns-api-token"), []byte("TOKEN")); err != nil {
		t.Fatal(err)
	}
	st.Lock()
	if _, err := m.projectSecrets([]string{"cloudflare/dns-api-token"}); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("locked store: %v", err)
	}
	if _, err := m.projectSecrets([]string{"missing/file"}); err == nil || !strings.Contains(err.Error(), "not in the Agent Hub") {
		t.Fatalf("missing credential: %v", err)
	}
	if err := st.Unlock("246810", "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	got, err := m.projectSecrets([]string{"cloudflare/dns-api-token"})
	if err != nil || string(got["cloudflare/dns-api-token"]) != "TOKEN" {
		t.Fatalf("unlocked store: %v %q", err, got)
	}
}

func TestOwnerEntersAMissingCredential(t *testing.T) {
	m, _ := newTestManager(t)
	m.OperatorNotes = func() bool { return false }
	home := envValue(m.Launcher.environ(), "HOME")
	c := &hubCall{t: t, h: m.Handler()}
	c.do("POST", "/hub/store/setup", "", map[string]string{"pin": "135790"})
	info, _ := m.Create(CreateRequest{Provider: "fake-acp", Cwd: home})
	wait := func(name string, seconds int) chan map[string]any {
		got := make(chan map[string]any, 1)
		go func() {
			_, out := c.do("POST", "/sessions/"+info.ID+"/secret-wait", "", map[string]any{"name": name, "add": true, "wait": seconds})
			got <- out
		}()
		waitFor(t, m, info.ID, "the prompt for "+name, func(i Info, _ []Item) bool {
			return i.SecretWait != nil && i.SecretWait.Add && i.SecretWait.Name == name
		})
		return got
	}
	save := func(name string) {
		t.Helper()
		if code, out := c.do("POST", "/hub/secrets/item", "", SecretWrite{Entry: entryNamed(name, "token"), Value: []byte("x")}); code != 200 {
			t.Fatal(code, out)
		}
	}
	got := wait("svc/new", 20)
	save("svc/other") // another one does not end it, nor does the PIN
	c.do("POST", "/sessions/"+info.ID+"/credentials", "", UnlockRequest{PIN: "135790"})
	if m.mustInfo(t, info.ID).SecretWait == nil {
		t.Fatal("the prompt went away before the credential was entered")
	}
	save("svc/new")
	select {
	case out := <-got:
		if out["status"] != "added" {
			t.Fatal(out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the agent still waits")
	}
	waitFor(t, m, info.ID, "the prompt to close", func(i Info, _ []Item) bool { return i.SecretWait == nil && i.Status != StatusWaiting })
	if st := m.mustInfo(t, info.ID).Status; st == StatusWorking {
		t.Fatal("an idle chat counts as working after the prompt")
	}

	// The owner needs longer: the agent hears about it once it is saved.
	if out := <-wait("svc/late", 1); out["status"] != "timed_out" || out["pending"] != true || out["code"] != "no_credential" {
		t.Fatal(out)
	}
	save("svc/late")
	waitFor(t, m, info.ID, "the chat to go on", func(i Info, items []Item) bool {
		for _, it := range items {
			if it.Kind == KindUser && strings.Contains(it.Text, "saved the credential svc/late") {
				return i.SecretWait == nil
			}
		}
		return false
	})
	if _, err := m.AwaitCredential(context.Background(), info.ID, "../x", time.Second); err == nil {
		t.Fatal("a bad name was asked for")
	}
}
