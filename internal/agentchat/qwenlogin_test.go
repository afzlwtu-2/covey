// Checks the Qwen Code sign-in with a stand-in for `qwen serve`: page and code, a finished, declined and cancelled sign-in, and that an unfinished one never touches the account.
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestQwenServeStandIn is the stand-in: this test binary run as `qwen serve` by the tests below.
func TestQwenServeStandIn(t *testing.T) {
	answer := os.Getenv("FAKE_QWEN")
	if answer == "" {
		t.Skip("only as qwen serve")
	}
	home, token := os.Getenv("QWEN_HOME"), os.Getenv("QWEN_SERVER_TOKEN")
	file := filepath.Join(home, qwenSubscriptionFile)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, f map[string]string) { _ = json.NewEncoder(w).Encode(f) }
	mux.HandleFunc("POST /auth/subscription/flows", func(w http.ResponseWriter, r *http.Request) {
		_ = os.WriteFile(file, []byte(`{"revision":"r","signInAttempt":"r"}`), 0o600) // as the real one does
		w.WriteHeader(http.StatusCreated)
		reply(w, map[string]string{"id": "f1", "status": "waiting"})
	})
	mux.HandleFunc("GET /auth/subscription/flows/f1", func(w http.ResponseWriter, r *http.Request) {
		asked++
		f := map[string]string{"id": "f1", "status": "waiting"}
		if asked > 1 {
			f["authorizationUrl"] = "https://chat.qwen.ai/authorize?user_code=ABCD-1234&client=cli"
		}
		done, _ := os.ReadFile(os.Getenv("FAKE_QWEN_DONE"))
		if asked > 2 && len(done) > 0 {
			switch answer {
			case "ready":
				_ = os.WriteFile(file, []byte(`{"revision":"r","tokens":{"access_token":"new","refresh_token":"r","token_type":"Bearer","expiresAt":2010000000000}}`), 0o600)
				f["status"] = "ready"
			case "declined":
				f["status"], f["errorCode"] = "error", "access_denied"
			default:
				f["status"] = answer
			}
		}
		reply(w, f)
	})
	fmt.Printf("qwen serve listening on http://%s (mode=http-bridge)\n", ln.Addr())
	_ = http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token == "" || r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

func TestQwenSignin(t *testing.T) {
	was := qwenSigninPoll
	qwenSigninPoll = 20 * time.Millisecond
	t.Cleanup(func() { qwenSigninPoll = was })
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin, state, home := t.TempDir(), t.TempDir(), t.TempDir()
	done := filepath.Join(t.TempDir(), "done")
	qwen := filepath.Join(bin, "qwen")
	script := func(answer string) {
		_ = os.Remove(done)
		writeFile(t, qwen, "#!/bin/sh\n[ \"$1 $6\" = 'serve --require-auth' ] || exit 9\nexport FAKE_QWEN="+answer+" FAKE_QWEN_DONE="+done+"\nexec "+self+" -test.run '^TestQwenServeStandIn$'\n")
		_ = os.Chmod(qwen, 0o755)
	}
	b, _ := json.Marshal([]Provider{{ID: "qwen", Name: "Qwen Code", Protocol: ProtoACP, Command: []string{qwen}}})
	writeFile(t, CustomProvidersFile(state), string(b))
	m := NewManager(state, &Launcher{Env: func() []string { return []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + home} }})
	ctx := context.Background()
	leftovers := func() {
		t.Helper()
		if left, _ := filepath.Glob(filepath.Join(state, "agentchat", "qwen-signin-*")); len(left) != 0 {
			t.Fatal("left behind:", left)
		}
	}
	token := func(dir string) string {
		raw, _ := os.ReadFile(filepath.Join(dir, qwenSubscriptionFile))
		return loanNativeToken("qwen", qwenSubscriptionFile, raw).Access
	}

	script("ready")
	l, err := m.StartSignin(ctx, "qwen", "work", false)
	if err != nil {
		t.Fatal(err)
	}
	if l.Code != "ABCD-1234" || l.NeedsCode || !strings.HasPrefix(l.URL, "https://chat.qwen.ai/authorize?") {
		t.Fatalf("%+v", l)
	}
	if m.isCoveySignin("qwen", "work") {
		t.Fatal("signed in before the owner did")
	}
	writeFile(t, done, "1")
	if _, err = m.FinishAgyLogin(ctx, l.ID, ""); err != nil {
		t.Fatal(err)
	}
	dir := m.signinDir("qwen", "work")
	if token(dir) != "new" || qwenAuthSetting(dir) != "qwen-subscription" || qwenLoanFile(dir) == "" {
		t.Fatal("sign-in not kept")
	}
	if st, _ := os.Stat(filepath.Join(dir, qwenSubscriptionFile)); st.Mode().Perm() != 0o600 {
		t.Fatal(st.Mode())
	}
	leftovers()

	// Signing in again: declined, without a plan or cancelled keeps the old sign-in.
	for answer, want := range map[string]string{"declined": "declined", "purchase-required": "no plan"} {
		script(answer)
		if l, err = m.StartSignin(ctx, "qwen", "work", true); err != nil {
			t.Fatal(err)
		}
		writeFile(t, done, "1")
		if _, err = m.FinishAgyLogin(ctx, l.ID, ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatal(answer, err)
		}
	}
	script("ready")
	if l, err = m.StartSignin(ctx, "qwen", "work", true); err != nil {
		t.Fatal(err)
	}
	m.CancelAgyLogin(l.ID)
	if token(dir) != "new" || !m.isCoveySignin("qwen", "work") {
		t.Fatal("an unfinished sign-in changed the old one")
	}
	leftovers()
	// A cancelled new one leaves nothing.
	if l, err = m.StartSignin(ctx, "qwen", "gone", false); err != nil {
		t.Fatal(err)
	}
	m.CancelAgyLogin(l.ID)
	if _, err = os.Stat(m.signinDir("qwen", "gone")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a cancelled sign-in left its folder")
	}

	// The device's own sign-in, in ~/.qwen; never when that one runs on an API key.
	if l, err = m.StartSignin(ctx, "qwen", "", true); err != nil {
		t.Fatal(err)
	}
	writeFile(t, done, "1")
	if _, err = m.FinishAgyLogin(ctx, l.ID, ""); err != nil || !m.signedIn("qwen", "") || token(filepath.Join(home, ".qwen")) != "new" {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, ".qwen", "settings.json"), `{"security":{"auth":{"selectedType":"openai"}}}`)
	if _, err = m.StartSignin(ctx, "qwen", "", true); err == nil || !strings.Contains(err.Error(), "API key") {
		t.Fatal(err)
	}

	// An old Qwen Code without the server says so itself.
	writeFile(t, qwen, "#!/bin/sh\necho 'Unknown command: serve' >&2\nexit 1\n")
	if _, err = m.StartSignin(ctx, "qwen", "old", false); err == nil || !strings.Contains(err.Error(), "Unknown command: serve") {
		t.Fatal(err)
	}
	leftovers()
}
