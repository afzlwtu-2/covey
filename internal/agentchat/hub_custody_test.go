// Tests that a Server Agent (the Seat Hub) is custody only: it never starts an agent program or asks a provider anything, lists its seats without any program installed, and serves the limits borrowers reported (kept across restarts, marked stale), which a device can ask to refresh by borrowing.
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newCountingManager is a manager whose agents (and usage command) append a line to a file
// each time one starts, so a test can prove nothing started.
func newCountingManager(t *testing.T) (*Manager, string) {
	t.Helper()
	state := t.TempDir()
	count := filepath.Join(t.TempDir(), "count")
	sh := []string{"/bin/sh", "-c", "echo x >> " + count + "; exit 1"}
	prov := []Provider{
		{ID: "claude", Name: "Claude Code", Protocol: ProtoClaude, Command: sh, Terminal: []string{"claude", "--resume", "{id}"}},
		{ID: "codex", Name: "Codex", Protocol: ProtoCodex, Command: sh, Terminal: []string{"codex", "resume", "{id}"}},
		{ID: "meter", Name: "Meter", Protocol: ProtoACP, Command: sh, Usage: sh},
	}
	b, _ := json.Marshal(prov)
	if err := os.MkdirAll(filepath.Dir(CustomProvidersFile(state)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(CustomProvidersFile(state), b, 0o600); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	m := NewManager(state, &Launcher{Env: func() []string { return []string{"PATH=/usr/bin:/bin", "HOME=" + home} }})
	m.NoKeeper = true
	return m, count
}

func makeServerAgent(t *testing.T, m *Manager) {
	t.Helper()
	s := m.Settings()
	s.Role = RoleServer
	if err := m.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
}

func startedPrograms(t *testing.T, count string) int {
	t.Helper()
	b, _ := os.ReadFile(count)
	return strings.Count(string(b), "x")
}

// A Server Agent never starts an agent program for a chat, a limits read, a warm-up, a protocol
// check, a terminal or a sign-in, and answers with the last known limits instead.
func TestServerAgentStartsNoAgentProgram(t *testing.T) {
	ctx := context.Background()
	m, count := newCountingManager(t)
	writeFile(t, filepath.Join(m.signinDir("claude", "gymfi"), ".credentials.json"), `{"claudeAiOauth":{"accessToken":"a","refreshToken":"r"}}`)
	writeFile(t, filepath.Join(m.signinDir("codex", "work"), "auth.json"), `{"tokens":{"access_token":"x"}}`)
	claude, _ := m.provider("claude")
	home := envValue(m.Launcher.environ(), "HOME")

	// The control: on an ordinary device the same calls do start the program.
	if _, _, err := m.claudeQuota(ctx, claude, home); err == nil {
		t.Fatal("the counting program should fail its usage request")
	}
	if n := startedPrograms(t, count); n != 1 {
		t.Fatalf("control run started %d programs", n)
	}

	makeServerAgent(t, m)
	cwd := t.TempDir()
	check := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, ErrCustodyOnly) {
			t.Errorf("%s: %v, want ErrCustodyOnly", what, err)
		}
	}
	_, err := m.Create(CreateRequest{Provider: "claude", Cwd: cwd, Prompt: "hi"})
	check("chat", err)
	_, err = m.Create(CreateRequest{Provider: "codex", Cwd: cwd, Prompt: "hi"})
	check("codex chat", err)
	check("warm-up now", m.WarmupNow("claude", "gymfi"))
	p, _ := m.provider("claude")
	check("warm-up ping", m.ping(ctx, p, "gymfi", "5h", m.Settings()))
	if got := m.RunSmoke(ctx, "claude").Error; got != ErrCustodyOnly.Error() {
		t.Errorf("protocol check: %q", got)
	}
	_, err = m.TerminalCommandFor(ctx, TerminalRequest{Provider: "claude", Account: "gymfi"})
	check("terminal", err)
	_, err = m.StartSignin(ctx, "claude", "again", false)
	check("sign-in", err)
	_, err = m.StartSeat(func(string) (AgyLogin, error) { return AgyLogin{}, nil }, "claude", "gymfi")
	check("new seat", err)
	_, _, err = m.claudeQuota(ctx, claude, home) // the lowest level any caller reaches
	check("launcher", err)
	_, err = m.RefreshSeatQuota(ctx, "claude", "gymfi", "dubai")
	check("refresh by borrowing", err)

	// Limits come back from the reports, never from a program.
	m.keepTick(ctx)
	m.smokeTick(ctx)
	if got := m.Quotas(true); len(got) != 0 {
		t.Fatalf("per-agent quotas on a Server Agent: %+v", got)
	}
	for _, a := range m.Accounts(true) {
		if a.Quota == nil || a.Quota.Error != "" || !a.Quota.Stale || a.Quota.Updated != 0 {
			t.Fatalf("%s/%s served %+v", a.Provider, a.Account, a.Quota)
		}
	}
	m.AccountQuotas(true)
	m.CachedAccountQuotas(m.accountList(ctx))
	if q := m.accountQuota(ctx, "meter", "", true); q.Error != "" {
		t.Fatalf("a Server Agent's quota read failed instead of answering the last known one: %+v", q)
	}
	if n := startedPrograms(t, count); n != 1 {
		t.Fatalf("a Server Agent started %d agent programs (only the control run is allowed)", n-1)
	}
}

// A Server Agent lists its seats as seats (number, lendable) with no agent program installed,
// and never calls one signed out because no program could read it.
func TestServerAgentListsSeatsWithoutProgram(t *testing.T) {
	state, home := t.TempDir(), t.TempDir()
	m := NewManager(state, &Launcher{Env: func() []string { return []string{"PATH=/nonexistent", "HOME=" + home} }})
	m.NoKeeper = true
	makeServerAgent(t, m)
	writeFile(t, filepath.Join(m.signinDir("claude", "gymfi"), ".credentials.json"), `{"claudeAiOauth":{"accessToken":"a","refreshToken":"r"}}`)
	writeFile(t, filepath.Join(m.signinDir("claude", "gymfi-2"), ".credentials.json"), `{"claudeAiOauth":{"accessToken":"b","refreshToken":"s"}}`)
	_ = m.setSeat("claude", "gymfi-2", seatMeta{Account: "gymfi"})
	writeFile(t, filepath.Join(m.signinDir("codex", "work"), "auth.json"), `{"tokens":{"access_token":"x"}}`)
	for _, ps := range m.Providers() {
		if ps.Available {
			t.Fatalf("%s is installed in this test", ps.ID)
		}
	}

	seen := map[string]Account{}
	for _, a := range m.Accounts(true) {
		seen[a.Provider+"/"+a.Account] = a
		if a.Account == "" {
			t.Fatalf("a Server Agent listed a default sign-in of its own: %+v", a)
		}
		if a.SignedOut || a.Seat == 0 || !a.Lendable || a.Quota == nil || a.Quota.Error != "" || signInError(a.Quota.Error) {
			t.Fatalf("seat shown wrongly: %+v quota %+v", a, a.Quota)
		}
		if a.CanWarmup || a.Warmup || a.CanTerminal {
			t.Fatalf("a Server Agent offers to run a program: %+v", a)
		}
	}
	if len(seen) != 3 || seen["claude/gymfi"].Seats != 2 || seen["claude/gymfi-2"].Seat != 2 || seen["codex/work"].Seats != 1 {
		t.Fatalf("seats: %+v", seen)
	}
	if st := m.HubState(); !st.CustodyOnly {
		t.Fatal("the Hub state does not say this device keeps custody only")
	}
}

// A Hub keeps listing (and lending) an Antigravity seat while it is lent: its keyring is then
// parked as an encrypted recovery copy, which must still count as a seat the Hub holds, as a
// parked Claude Code or Codex sign-in does (owner report 2026-12-17: probook's agy seats were
// missing from the POCO's list because the Hub dropped them while probook held them).
func TestServerAgentListsLentAgySeats(t *testing.T) {
	state, home := t.TempDir(), t.TempDir()
	m := NewManager(state, &Launcher{Env: func() []string { return []string{"PATH=/nonexistent", "HOME=" + home} }})
	m.NoKeeper = true
	makeServerAgent(t, m)
	keyring := `{"items":[{"label":"x","attributes":{"service":"gemini","username":"antigravity"},"value":"c2VjcmV0"}]}`
	writeFile(t, m.agyKeyringFile("idle"), keyring)
	if err := os.MkdirAll(filepath.Dir(m.agyKeyringFile("gymfi")), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.writeRecovery(m.agyKeyringFile("gymfi")+"."+parkedSignin, []byte(keyring)); err != nil {
		t.Fatal(err)
	}
	if !m.isCoveyAgy("gymfi") {
		t.Fatal("a lent (parked, sealed) agy seat is not held by the Hub")
	}
	seen := map[string]bool{}
	for _, a := range m.Accounts(false) {
		if a.Provider == "agy" {
			seen[a.Account] = true
		}
	}
	if !seen["gymfi"] || !seen["idle"] {
		t.Fatalf("agy seats listed by the Hub: %v", seen)
	}
}

// hubPairCloud is hubPair with the Hub as a Server Agent whose own launcher fails the test if
// it is ever used, and a device ("poco") whose fake agent program can read limits.
func hubPairCloud(t *testing.T) (hub, poco *Manager) {
	t.Helper()
	hub, poco = hubPair(t)
	makeServerAgent(t, hub)
	return hub, poco
}

func seatCred(hub *Manager, name string) (string, string) {
	fresh := time.Now().Add(6 * time.Hour).UnixMilli()
	refresh := time.Now().Add(30 * 24 * time.Hour).UnixMilli()
	body := `{"claudeAiOauth":{"accessToken":"a1","refreshToken":"r1","expiresAt":` + itoa(fresh) + `,"refreshTokenExpiresAt":` + itoa(refresh) + `}}`
	return filepath.Join(hub.signinDir("claude", name), ".credentials.json"), body
}

func hubQuotaFor(t *testing.T, hub *Manager, name string) Quota {
	t.Helper()
	for _, a := range hub.Accounts(false) {
		if a.Provider == "claude" && a.Account == name {
			if a.Quota == nil {
				t.Fatal("no quota served")
			}
			return *a.Quota
		}
	}
	t.Fatalf("claude/%s is not listed", name)
	return Quota{}
}

// What a borrower reads it reports to the Hub; the Hub keeps it per seat, serves it with its
// read time, keeps it across a restart and never lets an older or failed reading replace it.
func TestBorrowerReportsLimitsAndHubServesThem(t *testing.T) {
	ctx := context.Background()
	hub, poco := hubPairCloud(t)
	cred, body := seatCred(hub, "gymfi")
	writeFile(t, cred, body)
	_ = hub.setSeat("claude", "gymfi", seatMeta{Account: "gymfi"})

	if q := hubQuotaFor(t, hub, "gymfi"); !q.Stale || q.Updated != 0 || q.Error != "" || len(q.Limits) != 0 {
		t.Fatalf("before any report: %+v", q)
	}
	loan, err := poco.acquireSignin(ctx, Borrow{Provider: "claude", Name: "gymfi", Peer: "dubai"})
	if err != nil {
		t.Fatal(err)
	}
	b := *poco.heldBorrow("claude", loan.Local)
	// The borrower's agent program reported these windows (chat or limits read).
	p, _ := poco.provider("claude")
	poco.noteLimits(p, loan.Local, []Limit{{Window: "5h", UsedPercent: 40, ResetsAt: time.Now().Add(2 * time.Hour).Unix()}})
	poco.tendHeld(ctx, b)

	q := hubQuotaFor(t, hub, "gymfi")
	if len(q.Limits) != 1 || q.Limits[0].UsedPercent != 40 || q.Stale || q.Updated == 0 || q.Error != "" ||
		q.ReportedBy != "poco" || q.ReportedByName != "POCO" {
		t.Fatalf("served %+v", q)
	}
	if !hub.canLend("claude", "gymfi") || hub.signedOut("claude", "gymfi") {
		t.Fatal("a reported reading made the seat unlendable")
	}
	if cached := hub.CachedAccountQuotas(hub.accountList(ctx)); len(cached) != 1 || len(cached[0].Limits) != 1 {
		t.Fatalf("cached quotas: %+v", cached)
	}
	if aq := hub.AccountQuotas(false); len(aq) != 1 || aq[0].Seat != 1 || aq[0].Stale {
		t.Fatalf("account quotas: %+v", aq)
	}

	// A restart keeps it; staleness follows the read time.
	hub2 := NewManager(hub.State, &Launcher{Env: hub.Launcher.Env})
	hub2.NoKeeper = true
	hub2.DeviceID = hub.DeviceID
	if got := hubQuotaFor(t, hub2, "gymfi"); len(got.Limits) != 1 || got.Updated != q.Updated || got.ReportedBy != "poco" {
		t.Fatalf("after a restart: %+v", got)
	}
	old := hubQuotaFresh
	hubQuotaFresh = time.Nanosecond
	time.Sleep(2 * time.Millisecond)
	if got := hubQuotaFor(t, hub2, "gymfi"); !got.Stale || len(got.Limits) != 1 || got.Error != "" {
		t.Fatalf("an old reading must stay, marked stale: %+v", got)
	}
	hubQuotaFresh = old

	// An older or empty reading never replaces a newer one; a newer one does, keeping the plan.
	older := Quota{Limits: []Limit{{Window: "5h", UsedPercent: 99}}, Updated: q.Updated - 100, Plan: "x"}
	if err := hub.storeSeatQuota("claude", "gymfi", "poco", "POCO", older); err != nil {
		t.Fatal(err)
	}
	if err := hub.storeSeatQuota("claude", "gymfi", "poco", "POCO", Quota{Error: "not signed in", Updated: q.Updated + 5}); err != nil {
		t.Fatal(err)
	}
	if got := hubQuotaFor(t, hub, "gymfi"); got.Limits[0].UsedPercent != 40 || got.Error != "" {
		t.Fatalf("replaced by an older or failed reading: %+v", got)
	}
	if err := hub.storeSeatQuota("claude", "gymfi", "poco", "POCO", Quota{Plan: "max", Limits: []Limit{{Window: "5h", UsedPercent: 50}}, Updated: q.Updated + 10}); err != nil {
		t.Fatal(err)
	}
	if got := hubQuotaFor(t, hub, "gymfi"); got.Plan != "max" || got.Limits[0].UsedPercent != 50 {
		t.Fatalf("newer reading: %+v", got)
	}
	// A reading with no plan (a chat's window report) keeps the known plan.
	if err := hub.storeSeatQuota("claude", "gymfi", "poco", "POCO", Quota{Limits: []Limit{{Window: "5h", UsedPercent: 60}}, Updated: q.Updated + 20}); err != nil {
		t.Fatal(err)
	}
	if got := hubQuotaFor(t, hub, "gymfi"); got.Plan != "max" || got.Limits[0].UsedPercent != 60 {
		t.Fatalf("plan lost: %+v", got)
	}

	// Giving the seat back sends the newest reading along with the tokens.
	poco.quotaMu.Lock()
	poco.quotas[accountKey("claude", loan.Local)] = Quota{Plan: "max", Updated: time.Now().Unix() + 30, Limits: []Limit{{Window: "5h", UsedPercent: 71}}}
	poco.quotaMu.Unlock()
	if err := poco.returnSignin(ctx, "claude", loan.Local); err != nil {
		t.Fatal(err)
	}
	if got := hubQuotaFor(t, hub, "gymfi"); got.Limits[0].UsedPercent != 71 {
		t.Fatalf("the return did not carry the reading: %+v", got)
	}
	if _, err := os.Stat(hub.hubQuotasFile()); err != nil {
		t.Fatal(err)
	}
}

// A report for a seat nobody holds, or from a device that does not hold it, is refused.
func TestOnlyTheBorrowerReportsASeatsLimits(t *testing.T) {
	hub, _ := hubPairCloud(t)
	cred, body := seatCred(hub, "gymfi")
	writeFile(t, cred, body)
	q := Quota{Limits: []Limit{{Window: "5h", UsedPercent: 1}}}
	if _, err := hub.Lend("claude", "gymfi", "poco", "POCO", LendRequest{Action: "report-quota", Lease: newID(), Quota: &q}); !errors.Is(err, ErrConflict) {
		t.Fatalf("a report without a loan: %v", err)
	}
	if len(hub.seatQuotas()) != 0 {
		t.Fatal("an unheld seat took a report")
	}
}

// A device asks for a fresh reading of a Hub seat: it borrows the seat, reads the limits with
// its own agent program, reports them and gives the seat back.
func TestRefreshHubSeatLimitsByBorrowing(t *testing.T) {
	ctx := context.Background()
	hub, poco := hubPairCloud(t)
	cred, body := seatCred(hub, "gymfi")
	writeFile(t, cred, body)
	_ = hub.setSeat("claude", "gymfi", seatMeta{Account: "gymfi"})

	q, err := poco.RefreshSeatQuota(ctx, "claude", "gymfi", "")
	if err != nil {
		t.Fatal(err)
	}
	if q.Error != "" || q.Plan != "max" || len(q.Limits) != 2 {
		t.Fatalf("the borrower's read: %+v", q)
	}
	got := hubQuotaFor(t, hub, "gymfi")
	if got.Plan != "max" || len(got.Limits) != 2 || got.Stale || got.ReportedBy != "poco" {
		t.Fatalf("the Hub serves %+v", got)
	}
	if len(poco.heldBorrows("claude")) != 0 || hub.leases()["claude/gymfi"].active() {
		t.Fatal("the seat was not given back after the reading")
	}
	if !hub.canLend("claude", "gymfi") {
		t.Fatal("the seat is not lendable again")
	}

	// Through the API, local only.
	req := httptest.NewRequest(http.MethodPost, Prefix+"/seat-hub/quota", strings.NewReader(`{"provider":"claude","name":"gymfi"}`))
	rec := httptest.NewRecorder()
	poco.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"plan":"max"`) {
		t.Fatalf("api: %d %s", rec.Code, rec.Body)
	}
	req = httptest.NewRequest(http.MethodPost, Prefix+"/seat-hub/quota", strings.NewReader(`{"provider":"claude","name":"gymfi"}`))
	req.Header.Set(PeerHeader, "dubai")
	rec = httptest.NewRecorder()
	poco.Handler().ServeHTTP(rec, req)
	if rec.Code < 400 {
		t.Fatalf("a paired device asked this device to borrow: %d", rec.Code)
	}
	// The Hub itself refuses to read, over the API too.
	rec = httptest.NewRecorder()
	hub.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, Prefix+"/seat-hub/quota", strings.NewReader(`{"provider":"claude","name":"gymfi"}`)))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "custody_only") {
		t.Fatalf("hub api: %d %s", rec.Code, rec.Body)
	}
}

// A seat handed to the Hub keeps its last reading, and the Hub's backup receives it with the
// copies of the seats.
func TestSeatHandoverCarriesItsReading(t *testing.T) {
	ctx := context.Background()
	hub, poco := hubPairCloud(t)
	cred, body := seatCred(poco, "gymfi")
	writeFile(t, cred, body)
	_ = poco.setSeat("claude", "gymfi", seatMeta{Account: "gymfi"})
	poco.quotaMu.Lock()
	poco.quotas[accountKey("claude", "gymfi")] = Quota{Plan: "pro", Updated: time.Now().Unix(), Limits: []Limit{{Window: "5h", UsedPercent: 33}}}
	poco.quotaMu.Unlock()
	poco.handoverSeats(ctx)
	if poco.isCoveySignin("claude", "gymfi") {
		t.Fatal("the seat stayed on the device")
	}
	if got := hubQuotaFor(t, hub, "gymfi"); got.Plan != "pro" || got.Limits[0].UsedPercent != 33 || got.ReportedBy != "poco" {
		t.Fatalf("the Hub lost the reading: %+v", got)
	}
}

// The add-ons that name agent CLIs are off on a server; the sign-ins it keeps for the owner's
// devices must stay usable all the same, while an ordinary device follows its choices.
func TestServerAgentKeepsSignInsOfEveryAgent(t *testing.T) {
	m, _ := newCountingManager(t)
	m.ProviderEnabled = func(string) bool { return false }
	if _, err := m.provider("claude"); !errors.Is(err, ErrNoProvider) || len(m.Providers()) != 0 {
		t.Fatalf("an agent that is off here was offered: %v", err)
	}
	makeServerAgent(t, m)
	if _, err := m.provider("claude"); err != nil || len(m.Providers()) == 0 {
		t.Fatalf("the server lost its sign-ins: %v", err)
	}
	if err := m.denyProviderRun(); !errors.Is(err, ErrCustodyOnly) {
		t.Fatalf("a server may never run one: %v", err)
	}
}
