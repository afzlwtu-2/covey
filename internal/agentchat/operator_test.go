// Tests for the device operating a chat: the note the agent gets when it changes, `covey operator open` and ring, and that only this device may ask.
package agentchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"covey/internal/ring"
)

const testOperatorPeer = "893eac7a49f845daf3a6fe829632f10d31d8174efb75a05b241d7a4874a306e9"

func operatorCall(t *testing.T, h http.Handler, method, path, peer string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var b bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&b).Encode(body)
	}
	r := httptest.NewRequest(method, path, &b)
	if peer != "" {
		r.Header.Set(PeerHeader, peer)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func lastAgentText(items []Item) string {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == KindText {
			return items[i].Text
		}
	}
	return ""
}

func TestOperatorNoteFollowsTheOperatingDevice(t *testing.T) {
	m, _ := newTestManager(t)
	m.OperatorNotes = func() bool { return true }
	m.DeviceName = func() string { return "probook" }
	m.PeerName = func(string) string { return "POCO" }
	m.PeerOS = func(string) string { return "android" }
	h := m.Handler()

	w := operatorCall(t, h, http.MethodPost, Prefix+"/sessions", testOperatorPeer, CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "hi"})
	if w.Code != http.StatusOK {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var info Info
	_ = json.Unmarshal(w.Body.Bytes(), &info)
	waitFor(t, m, info.ID, "note naming the phone", func(i Info, items []Item) bool {
		return strings.Contains(lastAgentText(items), "OPERATOR Covey on POCO (android), a paired device")
	})
	// The user's own message shows without the note.
	s, _ := m.Get(info.ID)
	for _, it := range s.Events(context.Background(), 0, 0).Items {
		if it.Kind == KindUser && strings.Contains(it.Text, "Covey:") {
			t.Fatalf("note shown in the owner's message: %q", it.Text)
		}
	}

	// Same operator again: no note.
	operatorCall(t, h, http.MethodPost, Prefix+"/sessions/"+info.ID+"/prompt", testOperatorPeer, map[string]string{"text": "again"})
	waitFor(t, m, info.ID, "plain answer", func(i Info, items []Item) bool {
		return i.Status == StatusIdle && lastAgentText(items) == "Hello world"
	})

	// The owner moves to this device: the agent hears about it once.
	operatorCall(t, h, http.MethodPost, Prefix+"/sessions/"+info.ID+"/prompt", "", map[string]string{"text": "from the laptop"})
	waitFor(t, m, info.ID, "note naming this device", func(i Info, items []Item) bool {
		return strings.Contains(lastAgentText(items), "OPERATOR Covey on this device (probook)")
	})
	w = operatorCall(t, h, http.MethodGet, Prefix+"/sessions/"+info.ID+"/operator", "", nil)
	var op Operator
	_ = json.Unmarshal(w.Body.Bytes(), &op)
	if !op.Here || op.Name != "probook" || !op.Known {
		t.Fatalf("operator = %+v", op)
	}
}

func TestOperatorNotesWaitForTheHub(t *testing.T) {
	m, _ := newTestManager(t)
	m.OperatorNotes = func() bool { return false }
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "answer without a note", func(i Info, items []Item) bool {
		return i.Status == StatusIdle && lastAgentText(items) == "Hello world"
	})
}

func TestOperatorOpenAndRing(t *testing.T) {
	m, _ := newTestManager(t)
	m.OperatorNotes = func() bool { return false }
	var rang []string
	m.PeerJSON = func(_ context.Context, peer, method, path string, in, out any) error {
		req := in.(ring.Request)
		rang = append(rang, peer+" "+method+" "+path+" "+req.Mode+" "+req.Message)
		return nil
	}
	h := m.Handler()
	w := operatorCall(t, h, http.MethodPost, Prefix+"/sessions", testOperatorPeer, CreateRequest{Provider: "fake-acp", Cwd: t.TempDir()})
	var info Info
	_ = json.Unmarshal(w.Body.Bytes(), &info)
	base := Prefix + "/sessions/" + info.ID + "/operator"

	// A paired device cannot make this device's agent open pages or ring.
	if w := operatorCall(t, h, http.MethodPost, base+"/open", testOperatorPeer, map[string]string{"url": "http://localhost:3000"}); w.Code == http.StatusOK {
		t.Fatal("a paired device used the operator API")
	}
	if w := operatorCall(t, h, http.MethodPost, base+"/open", "", map[string]string{"url": "file:///etc/passwd"}); w.Code != http.StatusBadRequest {
		t.Fatalf("non-web address: %d", w.Code)
	}
	if w := operatorCall(t, h, http.MethodPost, base+"/open", "", map[string]string{"url": "http://localhost:3000/app"}); w.Code != http.StatusOK {
		t.Fatalf("open: %d %s", w.Code, w.Body)
	}
	s, _ := m.Get(info.ID)
	var open *Item
	for _, it := range s.Events(context.Background(), 0, 0).Items {
		if it.Kind == KindOpen {
			open = &it
		}
	}
	if open == nil || open.Text != "http://localhost:3000/app" || open.Target != testOperatorPeer {
		t.Fatalf("open item = %+v", open)
	}

	if w := operatorCall(t, h, http.MethodPost, base+"/ring", "", map[string]string{"message": "tests pass"}); w.Code != http.StatusOK {
		t.Fatalf("ring: %d %s", w.Code, w.Body)
	}
	if len(rang) != 1 || rang[0] != testOperatorPeer+" POST "+ring.Path+" notify tests pass" {
		t.Fatalf("rang %q", rang)
	}
	if w := operatorCall(t, h, http.MethodPost, base+"/ring", "", map[string]string{"mode": "siren"}); w.Code != http.StatusBadRequest {
		t.Fatalf("bad mode: %d", w.Code)
	}
}

func TestOperatorOpenHereSaysWhetherItWorked(t *testing.T) {
	m, _ := newTestManager(t)
	m.OperatorNotes = func() bool { return false }
	fail := false
	var opened []string
	m.LocalOpen = func(_ context.Context, url string) error {
		opened = append(opened, url)
		if fail {
			return errors.New("no browser")
		}
		return nil
	}
	h := m.Handler()
	w := operatorCall(t, h, http.MethodPost, Prefix+"/sessions", "", CreateRequest{Provider: "fake-acp", Cwd: t.TempDir()})
	var info Info
	_ = json.Unmarshal(w.Body.Bytes(), &info)
	open := Prefix + "/sessions/" + info.ID + "/operator/open"
	if w = operatorCall(t, h, http.MethodPost, open, "", map[string]string{"url": "http://localhost:1/a"}); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"opened"`) {
		t.Fatal(w.Code, w.Body)
	}
	fail = true
	if w = operatorCall(t, h, http.MethodPost, open, "", map[string]string{"url": "http://localhost:1/b"}); w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "no browser") {
		t.Fatal(w.Code, w.Body)
	}
	s, _ := m.Get(info.ID)
	var marks []string
	for _, it := range s.Events(context.Background(), 0, 0).Items {
		if it.Kind == KindOpen {
			marks = append(marks, it.Opened)
		}
	}
	if len(opened) != 2 || strings.Join(marks, " ") != OpenDone+" "+OpenFailed {
		t.Fatal(opened, marks)
	}
	// The owner moves to another device: this desktop opens nothing.
	m.NoteOperator(info.ID, testOperatorPeer)
	if w = operatorCall(t, h, http.MethodPost, open, "", map[string]string{"url": "http://localhost:1/c"}); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"sent`) || len(opened) != 2 {
		t.Fatal(w.Code, w.Body, opened)
	}
}

func TestNewChatFolderPickerCreatesFolders(t *testing.T) {
	m, _ := newTestManager(t)
	h := m.Handler()
	root := t.TempDir()
	w := operatorCall(t, h, http.MethodPost, Prefix+"/dirs", "", map[string]string{"path": root, "name": "apps/new-game"})
	if w.Code != http.StatusOK {
		t.Fatalf("mkdir: %d %s", w.Code, w.Body)
	}
	var d struct{ Path string }
	_ = json.Unmarshal(w.Body.Bytes(), &d)
	if d.Path != root+"/apps/new-game" {
		t.Fatalf("listing of %q", d.Path)
	}
	for _, bad := range []string{"", "..", "a/../b", "./x"} {
		if w := operatorCall(t, h, http.MethodPost, Prefix+"/dirs", "", map[string]string{"path": root, "name": bad}); w.Code != http.StatusBadRequest {
			t.Errorf("name %q: %d", bad, w.Code)
		}
	}
	if w := operatorCall(t, h, http.MethodPost, Prefix+"/dirs", "", map[string]string{"path": "relative", "name": "x"}); w.Code != http.StatusBadRequest {
		t.Errorf("relative parent: %d", w.Code)
	}
}

func TestAccountLabelNamesTheSignIn(t *testing.T) {
	m, _ := newTestManager(t)
	if got := m.accountLabel(Info{Provider: "codex", Account: "gem"}); got != "gem" {
		t.Errorf("named sign-in: %q", got)
	}
	if got := m.accountLabel(Info{Provider: "qwen"}); got != "" {
		t.Errorf("agent without sign-ins: %q", got)
	}
	if got := m.accountLabel(Info{Provider: "claude-acp"}); got == "" {
		t.Error("Claude Code's own login is not named")
	}
}
