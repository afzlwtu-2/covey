// Checks exclusive sign-in custody, lost replies and safe verified project returns.
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHeldSigninReturnAndLostReply(t *testing.T) {
	ctx := context.Background()
	owner, _ := newTestManager(t)
	borrower, _ := newTestManager(t)
	original := "{\n\"claudeAiOauth\":{\"accessToken\":\"fake-original\",\"expiresAt\":2000000000000,\"refreshTokenExpiresAt\":2100000000000}}"
	refreshed := `{"claudeAiOauth":{"accessToken":"fake-refreshed","refreshToken":"fake-rotated"}}`
	cred := filepath.Join(owner.signinDir("claude", "work"), signinCredential("claude"))
	writeFile(t, cred, original)
	until := time.Now().Add(time.Hour).Unix()
	owner.mergeWarmup("claude", "work", map[string]int64{"5h": until})
	peer := peerJSONTo(owner, "phone")
	loseReply := false
	borrower.PeerJSON = func(ctx context.Context, peerID, method, path string, in, out any) error {
		err := peer(ctx, peerID, method, path, in, out)
		if loseReply && err == nil {
			return errors.New("reply interrupted")
		}
		return err
	}
	loan, err := borrower.acquireSignin(ctx, Borrow{Provider: "claude", Name: "work", Peer: "laptop"})
	if err != nil {
		t.Fatal(err)
	}
	b := borrower.heldBorrow("claude", loan.Local)
	if b == nil || !b.Ready || owner.lentTo("claude", "work") != "phone" {
		t.Fatal("checkout was not recorded on both devices")
	}
	if _, err := os.Stat(cred); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("owner credential was not parked")
	}
	if err := owner.TakeBack("claude", "work"); err == nil {
		t.Fatal("owner could start using the parked credential before return")
	}
	p, _ := borrower.provider("claude")
	owner.PeerJSON, borrower.PeerJSON = nil, nil
	ap, release, err := borrower.prepareAccount(ctx, p, loan.Local)
	if err != nil {
		t.Fatal(err)
	}
	release()
	borrowerCred := filepath.Join(ap.Env["CLAUDE_SECURESTORAGE_CONFIG_DIR"], signinCredential("claude"))
	if readFile(t, borrowerCred) != original || borrower.warmupReceipts("claude", loan.Local)["5h"] != until {
		t.Fatal("borrowed sign-in or warm-up receipt changed")
	}
	for _, a := range borrower.accountList(ctx) {
		if a.Account == loan.Local && (a.Access != 2000000000 || a.Refresh != 2100000000 || !a.CanWarmup) {
			t.Fatalf("borrowed token status: %+v", a)
		}
	}
	borrower.PeerJSON = peer
	if err := borrower.returnSignin(ctx, "claude", loan.Local); !errors.Is(err, ErrBusy) {
		t.Fatalf("borrower returned a profile in use: %v", err)
	}
	ap.finish()
	writeFile(t, borrowerCred, refreshed)
	borrower.PeerJSON = func(ctx context.Context, peerID, method, path string, in, out any) error {
		err := peer(ctx, peerID, method, path, in, out)
		if loseReply && err == nil {
			return errors.New("reply interrupted")
		}
		return err
	}
	loseReply = true
	if err := borrower.returnSignin(ctx, "claude", loan.Local); err == nil || readFile(t, cred) != refreshed {
		t.Fatal("interrupted acknowledgement did not restore the owner copy")
	}
	if _, _, err := borrower.prepareAccount(ctx, p, loan.Local); err == nil {
		t.Fatal("borrower could use a returning sign-in")
	}
	loseReply = false
	if err := borrower.returnSignin(ctx, "claude", loan.Local); err != nil {
		t.Fatal(err)
	}
	if borrower.heldBorrow("claude", loan.Local) != nil || borrower.localUse("claude", loan.Local) != "" {
		t.Fatal("loan remained after acknowledgement")
	}
}

func TestProjectBorrowFiltersAndReturnsChanges(t *testing.T) {
	lender, _ := newTestManager(t)
	borrower, _ := newTestManager(t)
	remote := lender.Handler()
	borrower.ProjectRequest = func(ctx context.Context, peer, method, path string, input io.Reader) (*http.Response, error) {
		if peer != "owner" {
			return nil, errors.New("unknown peer")
		}
		req := httptest.NewRequest(method, path, input).WithContext(ctx)
		req.Header.Set(PeerHeader, "borrower")
		out := httptest.NewRecorder()
		remote.ServeHTTP(out, req)
		return out.Result(), nil
	}
	root := filepath.Join(lender.home(), "@Projects", "mine", "thing")
	files := map[string]string{
		"go.mod":                     "module example.test",
		".env":                       "FAKE_VALUE=local",
		"bin/run":                    "echo hello",
		".git/config":                "original repository",
		"node_modules/pkg/generated": "generated",
		"sub/target/output":          "generated",
		"old.txt":                    "remove on return",
		"edit.txt":                   "owner baseline",
	}
	for name, value := range files {
		writeFile(t, filepath.Join(root, name), value)
	}
	if err := os.Chmod(filepath.Join(root, "bin/run"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(lender.home(), ".config", "agent-secrets", "test", "file"), "fake-secret")
	ctx := context.Background()
	got, err := borrower.checkoutProject(ctx, projectCheckout{
		projectItem: projectItem{Relative: "mine/thing", Peer: "owner"},
		SecretFiles: []string{"test/file"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".git", "node_modules", "sub/target"} {
		if _, err := os.Stat(filepath.Join(got.Path, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s was transferred", name)
		}
	}
	st, err := os.Stat(filepath.Join(got.Path, "bin/run"))
	if err != nil || st.Mode()&0o100 == 0 || readFile(t, filepath.Join(got.Path, ".env")) != files[".env"] {
		t.Fatal("checkout lost executable permission or project environment")
	}
	if readFile(t, filepath.Join(got.Secrets, "test/file")) != "fake-secret" || borrower.projectSecretsEnv(got.Path) != got.Secrets {
		t.Fatal("selected secret did not stay available in the checkout")
	}
	writeFile(t, filepath.Join(got.Path, "edit.txt"), "borrower edit")
	writeFile(t, filepath.Join(root, "edit.txt"), "owner edit")
	if _, err := borrower.returnProject(ctx, got.ID); err == nil || readFile(t, filepath.Join(root, "edit.txt")) != "owner edit" {
		t.Fatal("return overwrote an owner edit")
	}
	writeFile(t, filepath.Join(root, "edit.txt"), files["edit.txt"])
	if err := os.Remove(filepath.Join(got.Path, "old.txt")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(got.Path, "add.txt"), "added")
	returned, err := borrower.returnProject(ctx, got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if returned.Status != "returned" || readFile(t, filepath.Join(root, "edit.txt")) != "borrower edit" ||
		readFile(t, filepath.Join(root, ".git/config")) != files[".git/config"] ||
		readFile(t, filepath.Join(root, "add.txt")) != "added" {
		t.Fatal("return lost working files or repository metadata")
	}
	if _, err := os.Stat(filepath.Join(root, "old.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("deleted working file was left on owner")
	}
	if _, err := os.Stat(got.Secrets); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("borrowed agent-secrets were left after return")
	}
}

func TestHostedChatCredentialsUseTheHostGrant(t *testing.T) {
	m, _ := newTestManager(t)
	const pin = "485729"
	if _, err := m.Secrets().Setup(pin); err != nil {
		t.Fatal(err)
	}
	info, err := m.Create(CreateRequest{Provider: "codex", Cwd: t.TempDir(), Mode: "yolo", origin: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode != "yolo" {
		t.Fatal("the requested mode was dropped before startup")
	}
	h := m.Handler()
	req := httptest.NewRequest(http.MethodPost, Prefix+"/sessions/"+info.ID+"/credentials", strings.NewReader(`{"pin":"485729"}`))
	req.Header.Set(PeerHeader, "phone")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !m.Secrets().Granted(grantKey("", info.ID)) ||
		m.Secrets().Granted(grantKey("phone", info.ID)) {
		t.Fatalf("unlock used the wrong device's chat grant: %d", rec.Code)
	}
	var rep UnlockReply
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil || !rep.Status.Exists {
		t.Fatal("hosted credential response is invalid")
	}
}

func TestDefaultSigninIsUnavailableUntilUnchangedReturn(t *testing.T) {
	owner, _ := newTestManager(t)
	borrower, _ := newTestManager(t)
	const original = `{  "tokens": { "access_token": "fake-token" } }`
	cred := filepath.Join(owner.defaultLoanDir("codex"), "auth.json")
	writeFile(t, cred, original)
	borrower.PeerJSON = peerJSONTo(owner, "phone")
	ctx := context.Background()
	b, err := borrower.acquireSignin(ctx, Borrow{Provider: "codex", Name: defaultLoanProfile, Peer: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	if err := borrower.UseInTerminal("codex", b.Local); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(borrower.terminalEnv(borrower.terminalChoice()), "\n"), b.Local) {
		t.Fatal("new terminals do not use the borrowed sign-in")
	}
	p, _ := owner.provider("codex")
	if _, _, err := owner.prepareAccount(ctx, p, ""); !errors.Is(err, ErrBusy) {
		t.Fatalf("lender could start its default agent: %v", err)
	}
	if err := borrower.returnSignin(ctx, "codex", b.Local); err != nil {
		t.Fatal(err)
	}
	if borrower.terminalChoice()["codex"] != "" {
		t.Fatal("terminal still points to the returned sign-in")
	}
	if readFile(t, cred) != original {
		t.Fatal("unchanged return rewrote the lender's file")
	}
	if _, err := os.Stat(filepath.Join(borrower.heldBorrowRoot(), "codex", b.Local, "auth.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("borrowed credential is still present")
	}
}

func TestBorrowedSigninSeedsKnownModelsAndEfforts(t *testing.T) {
	ctx := context.Background()
	owner, _ := newTestManager(t)
	borrower, _ := newTestManager(t)

	cred := filepath.Join(owner.defaultLoanDir("codex"), "auth.json")
	writeFile(t, cred, `{"tokens":{"access_token":"fake-token"}}`)
	owner.rememberModels(Info{
		Provider: "codex",
		Model:    "gpt-5.4",
		Effort:   "high",
		Models: []Option{
			{ID: "gpt-5.4", Name: "gpt-5.4", Efforts: []string{"low", "medium", "high", "xhigh"}},
			{ID: "gpt-5.3-codex", Name: "gpt-5.3-codex", Efforts: []string{"medium", "high"}},
		},
	})

	borrower.PeerJSON = peerJSONTo(owner, "phone")
	loan, err := borrower.acquireSignin(ctx, Borrow{Provider: "codex", Name: defaultLoanProfile, Peer: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := borrower.Known()[knownKey("codex", loan.Local)]
	if !ok || len(got.Models) != 2 || got.Models[0].ID != "gpt-5.4" || len(got.Models[0].Efforts) != 4 ||
		got.Model != "gpt-5.4" || got.Effort != "high" {
		t.Fatalf("borrowed sign-in did not inherit lender known models: %+v", got)
	}

	// Lending a named account when the lender only ran a sibling provider in the same login family
	// (claude-acp -> claude/work) still transfers the model list with choice cleared.
	claudeCred := filepath.Join(owner.signinDir("claude", "work"), signinCredential("claude"))
	writeFile(t, claudeCred, `{"claudeAiOauth":{"accessToken":"fake-claude"}}`)
	owner.rememberModels(Info{
		Provider: "claude-acp",
		Model:    "sonnet",
		Effort:   "medium",
		Models: []Option{
			{ID: "sonnet", Name: "Sonnet", Efforts: []string{"low", "medium", "high"}},
		},
	})
	claudeLoan, err := borrower.acquireSignin(ctx, Borrow{Provider: "claude", Name: "work", Peer: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	cGot, ok := borrower.Known()[knownKey("claude", claudeLoan.Local)]
	if !ok || len(cGot.Models) != 1 || cGot.Models[0].ID != "sonnet" || cGot.Model != "" || cGot.Effort != "" {
		t.Fatalf("borrowed claude sign-in did not inherit family models with cleared choice: %+v", cGot)
	}
}

func TestBorrowedSigninOverviewIdentifiesItsHubSeat(t *testing.T) {
	hub, _ := newTestManager(t)
	borrower, _ := newTestManager(t)
	writeFile(t, filepath.Join(hub.signinDir("codex", "hrm"), signinCredential("codex")),
		`{"tokens":{"access_token":"fake-token"}}`)
	borrower.PeerJSON = peerJSONTo(hub, "laptop")
	loan, err := borrower.acquireSignin(context.Background(), Borrow{Provider: "codex", Name: "hrm", Peer: "hub"})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	borrower.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, Prefix, nil))
	var overview struct{ Accounts []Account }
	if err := json.Unmarshal(rec.Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	for _, a := range overview.Accounts {
		if a.Provider == "codex" && a.Account == loan.Local {
			if a.HoldState != "borrowed" || a.Peer != "hub" || a.SourceAccount != "hrm" {
				t.Fatalf("overview cannot match the local sign-in to its Hub seat: %+v", a)
			}
			return
		}
	}
	t.Fatal("the borrowed sign-in was missing from the chat overview")
}

func TestNewChatKeepsOpeningMessageWhenBorrowedSigninCannotStart(t *testing.T) {
	m, _ := newTestManager(t)
	// An interrupted loan can leave a known borrower without a usable credential.
	borrow := heldBorrow{
		Borrow: Borrow{Provider: "codex", Name: "hrm", Local: "borrower-0123456789abcdef", Peer: "hub"},
		ID:     "0123456789abcdef",
	}
	if err := storeBorrowRecord(filepath.Join(m.heldBorrowDir(borrow), "borrow.json"), borrow); err != nil {
		t.Fatal(err)
	}
	const prompt = "Review the current design.\n\n1. Keep this complete message.\n2. Show it even if the seat is unavailable."
	info, err := m.Create(CreateRequest{Provider: "codex", Account: borrow.Local, Cwd: t.TempDir(), Prompt: prompt})
	if err != nil {
		t.Fatal(err)
	}
	s, err := loadSession(m, filepath.Join(m.sessionsDir(), info.ID))
	if err != nil {
		t.Fatal(err)
	}
	items := s.Events(context.Background(), 0, 0).Items
	if len(items) == 0 || items[0].Kind != KindUser || items[0].Text != prompt {
		t.Fatalf("full prompt was not journaled before Create returned: %+v", items)
	}
	_, items = waitFor(t, m, info.ID, "unavailable borrowed sign-in", func(i Info, items []Item) bool {
		return i.Status == StatusError && strings.Contains(i.Error, "complete or return this borrowed sign-in")
	})
	if len(items) != 2 || items[0].Kind != KindUser || items[0].Text != prompt || items[1].Kind != KindError {
		t.Fatalf("expected the opening message followed by the startup error: %+v", items)
	}
}

func TestSeatAWorkingChatUsesStaysEvenForcedAndRefusesLentCreate(t *testing.T) {
	ctx := context.Background()
	owner, _ := newTestManager(t)
	borrower, _ := newTestManager(t)

	cred := filepath.Join(owner.signinDir("codex", "hrm"), signinCredential("codex"))
	writeFile(t, cred, `{"tokens":{"access_token":"fake-hrm-token"}}`)

	// Simulate a live chat actively using codex/hrm on the lender.
	info, err := owner.Create(CreateRequest{Provider: "codex", Account: "hrm", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := owner.Get(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Its own start ends in a status too, which must not replace the simulated one below.
	waitFor(t, owner, info.ID, "started", func(i Info, _ []Item) bool { return i.Live && i.Status == StatusIdle })
	sess.update(func(i *Info) {
		i.Live = true
		i.Status = StatusWorking
	})
	if !owner.HasWorking() {
		t.Fatal("expected owner.HasWorking() to be true while chat is live and working")
	}

	borrower.PeerJSON = peerJSONTo(owner, "poco")

	// A seat in an open chat's sign-ins stays with its owner, with or without Force
	// (owner rule 2026-12-17): the chat keeps working.
	for _, force := range []bool{false, true} {
		_, err := borrower.acquireSignin(ctx, Borrow{Provider: "codex", Name: "hrm", Peer: "owner", Force: force})
		if err == nil || !strings.Contains(err.Error(), "a chat on") {
			t.Fatalf("force=%v: a seat a working chat uses moved: %v", force, err)
		}
	}
	if !chatHoldsSignins(sess.Info()) || owner.lentTo("codex", "hrm") != "" {
		t.Fatalf("a refused move stopped the chat or changed the owner: %s, lent to %q",
			sess.Info().Status, owner.lentTo("codex", "hrm"))
	}

	// Once the chat is done (no agent, nothing scheduled) the seat moves.
	dir := owner.signinDir("codex", "hrm")
	owner.forceStopSignin("codex", "hrm", dir) // the owner stops the chat
	sess.update(func(i *Info) { i.Live, i.Status = false, StatusSleeping })
	if owner.signinBusy("codex", "hrm", dir) {
		t.Fatal("the chat did not stop")
	}
	loan, err := borrower.acquireSignin(ctx, Borrow{Provider: "codex", Name: "hrm", Peer: "owner"})
	if err != nil {
		t.Fatalf("an unused seat did not move: %v", err)
	}
	if borrower.heldBorrow("codex", loan.Local) == nil || owner.lentTo("codex", "hrm") != "poco" {
		t.Fatal("the move did not complete cleanly on both sides")
	}

	// Lender must refuse starting a new chat with the lent-out sign-in.
	if _, err := owner.Create(CreateRequest{Provider: "codex", Account: "hrm", Cwd: t.TempDir()}); err == nil {
		t.Fatal("lender allowed creating a chat on a lent-out sign-in")
	}

	// Lender's /v1/chat overview must expose lent_to and hold_state="lent" for codex/hrm.
	rec := httptest.NewRecorder()
	owner.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, Prefix, nil))
	var ov struct {
		Accounts []struct {
			Provider  string `json:"provider"`
			Account   string `json:"account"`
			LentTo    string `json:"lent_to"`
			HoldState string `json:"hold_state"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range ov.Accounts {
		if a.Provider == "codex" && a.Account == "hrm" {
			found = true
			if a.LentTo != "poco" || a.HoldState != "lent" {
				t.Fatalf("expected lent_to=poco hold_state=lent, got %+v", a)
			}
		}
	}
	if !found {
		t.Fatalf("codex/hrm missing from overview accounts: %+v", ov.Accounts)
	}
}

func TestSessionRecordsLastTurnMSAndLastWorked(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "codex", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := m.Get(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	sess.setStatus(StatusWorking, "Working")
	time.Sleep(25 * time.Millisecond)
	sess.setStatus(StatusIdle, "")

	got := sess.Info()
	if got.WorkedMS < 20 || got.LastTurnMS < 20 || got.LastWorked == 0 {
		t.Fatalf("expected WorkedMS/LastTurnMS >= 20 and LastWorked > 0, got %+v", got)
	}
}

func TestRemoteOperatorCanUnlockTheCredentialRequestedByAHostedChat(t *testing.T) {
	host, _ := newTestManager(t)
	store, _ := newTestManager(t)
	pin := "485729"
	if _, err := store.Secrets().Setup(pin); err != nil {
		t.Fatal(err)
	}
	s := newSession(host, Info{ID: "requested", Cwd: t.TempDir(), SecretWait: &SecretWait{
		Device: "credential-device", Until: time.Now().Add(time.Minute).UnixMilli(),
	}})
	host.registerChat(s)
	host.PeerJSON = peerJSONTo(store, "chat-host")
	post := func(body string) int {
		r := httptest.NewRequest(http.MethodPost, Prefix+"/sessions/requested/credentials", strings.NewReader(body))
		r.Header.Set(PeerHeader, "operator-device")
		w := httptest.NewRecorder()
		host.Handler().ServeHTTP(w, r)
		return w.Code
	}
	if status := post(`{"device":"other-device","pin":"485729"}`); status < 400 {
		t.Fatalf("an unrelated device was accepted: %d", status)
	}
	if status := post(`{"recovery":"test-recovery","new_pin":"685733"}`); status < 400 {
		t.Fatalf("remote PIN reset was accepted: %d", status)
	}
	if status := post(`{"device":"credential-device","pin":"485729"}`); status != http.StatusOK {
		t.Fatalf("remote PIN submission: %d", status)
	}
	if !store.Secrets().Granted(grantKey("chat-host", "requested")) ||
		store.Secrets().Granted(grantKey("operator-device", "requested")) ||
		!host.remoteUnlocked("requested", "credential-device", false) {
		t.Fatal("the requested credential was not unlocked for the hosted chat")
	}
}
