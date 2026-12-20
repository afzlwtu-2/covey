// Tests for the Hub: new seats go to it, only it lends, a borrower pushes refreshed tokens at once and gives an idle seat back by the 15-minute and one-day rule, and a down Hub hands the lending to its backup.
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"covey/internal/netgw"
)

func TestScheduledHubRefreshWakesAnAsleepSeatOwner(t *testing.T) {
	ctx := context.Background()
	hub, _, phone := assignmentPeers(t)
	writeFile(t, filepath.Join(phone.signinDir("claude", "work"), ".credentials.json"),
		`{"claudeAiOauth":{"accessToken":"a","refreshToken":"r"}}`)
	if _, _, err := phone.handoverToHub(ctx, "claude", "work", "dubai"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	if err := hub.storeSeatQuota("claude", "work", "poco", "Vivo", Quota{
		Provider: "claude", Updated: now, Limits: []Limit{{Window: "5h", UsedPercent: 70, ResetsAt: now - 60}},
	}); err != nil {
		t.Fatal(err)
	}
	hub.PeerKnownOS = func(string) string { return "android" }
	var calls []string
	hub.PeerJSON = func(ctx context.Context, peer, method, path string, in, out any) error {
		switch path {
		case Prefix + "/seat-hub/read-held":
			if netgw.IsNoPushWake(ctx) {
				calls = append(calls, "try awake owner")
				return errors.New("phone asleep")
			}
			calls = append(calls, "wake and refresh")
			*out.(*hubSeatReading) = hubSeatReading{Held: true,
				Quota: Quota{Provider: "claude", Updated: now, Limits: []Limit{{Window: "5h"}}}}
		case Prefix + "/seat-hub/run-warmup":
			calls = append(calls, "warm refreshed window")
			*out.(*hubWarmupResult) = hubWarmupResult{Warmed: now, Quota: &Quota{
				Provider: "claude", Updated: now, Limits: []Limit{{Window: "5h", ResetsAt: now + 18000}},
			}}
		default:
			return errors.New("unexpected peer request")
		}
		return nil
	}
	hub.hubWarmupTick(ctx)
	if got := strings.Join(calls, ", "); got != "try awake owner, wake and refresh, warm refreshed window" {
		t.Fatalf("scheduled calls: %s", got)
	}
}

// hubPair makes a Hub ("dubai") and a device ("poco") that follows it.
func hubPair(t *testing.T, devicePath ...string) (hub, poco *Manager) {
	t.Helper()
	hub, _ = newTestManager(t)
	poco, _ = newTestManager(t, devicePath...)
	hub.DeviceID = func() string { return "dubai" }
	poco.DeviceID = func() string { return "poco" }
	hub.PeerName = func(id string) string { return map[string]string{"poco": "POCO"}[id] }
	poco.PeerName = func(id string) string { return map[string]string{"dubai": "dubai"}[id] }
	hub.PeerIDs = func() []string { return []string{"poco"} }
	poco.PeerIDs = func() []string { return []string{"dubai"} }
	if _, err := hub.SetHub(context.Background(), HubSet{Hub: "self", Announced: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := poco.SetHub(context.Background(), HubSet{Hub: "dubai", Announced: true}); err != nil {
		t.Fatal(err)
	}
	poco.PeerJSON = seatPeers("poco", map[string]*Manager{"dubai": hub}, nil)
	hub.PeerJSON = seatPeers("dubai", map[string]*Manager{"poco": poco}, nil)
	return hub, poco
}

func TestNewSeatOnADeviceGoesToTheHub(t *testing.T) {
	hub, poco := hubPair(t)
	body := `{"claudeAiOauth":{"accessToken":"a","refreshToken":"r"}}`
	writeFile(t, filepath.Join(poco.signinDir("claude", "gymfi"), ".credentials.json"), body)
	if err := poco.setSeat("claude", "gymfi", seatMeta{Account: "gymfi"}); err != nil {
		t.Fatal(err)
	}
	poco.handoverSeats(context.Background())
	if poco.isCoveySignin("claude", "gymfi") {
		t.Fatal("the device kept the seat it should have handed to the Hub")
	}
	if got := readFile(t, filepath.Join(hub.signinDir("claude", "gymfi"), ".credentials.json")); got != body {
		t.Fatalf("the Hub holds %q", got)
	}
	if !hub.canLend("claude", "gymfi") || poco.canLend("claude", "gymfi") {
		t.Fatal("only the Hub lends")
	}
}

func TestOnlyTheHubLendsAndABusySeatWaits(t *testing.T) {
	_, poco := hubPair(t)
	writeFile(t, filepath.Join(poco.signinDir("codex", "work"), "auth.json"), `{"tokens":{"access_token":"x"}}`)
	if poco.mayLend() || poco.canLend("codex", "work") {
		t.Fatal("a device that follows a Hub lent a seat")
	}
	for _, a := range poco.accountList(context.Background()) {
		if a.Lendable {
			t.Fatalf("%s/%s is offered for lending by a device that follows a Hub", a.Provider, a.Account)
		}
	}
	// Without a Hub, every device lends its own seats as before.
	solo, _ := newTestManager(t)
	writeFile(t, filepath.Join(solo.signinDir("codex", "work"), "auth.json"), `{"tokens":{"access_token":"x"}}`)
	if !solo.mayLend() || !solo.canLend("codex", "work") {
		t.Fatal("a device without a Hub must keep lending")
	}
}

func TestBorrowerPushesRefreshedTokensAndReturnsWhenIdle(t *testing.T) {
	ctx := context.Background()
	hub, poco := hubPair(t)
	fresh := time.Now().Add(6 * time.Hour).UnixMilli()
	refresh := time.Now().Add(30 * 24 * time.Hour).UnixMilli()
	first := `{"claudeAiOauth":{"accessToken":"a1","refreshToken":"r1","expiresAt":` + itoa(fresh) + `,"refreshTokenExpiresAt":` + itoa(refresh) + `}}`
	cred := filepath.Join(hub.signinDir("claude", "gymfi"), ".credentials.json")
	writeFile(t, cred, first)
	loan, err := poco.acquireSignin(ctx, Borrow{Provider: "claude", Name: "gymfi", Peer: "dubai"})
	if err != nil {
		t.Fatal(err)
	}
	b := *poco.heldBorrow("claude", loan.Local)
	held := filepath.Join(poco.heldBorrowDir(b), b.credential())

	// The CLI refreshes the token: the Hub's parked copy follows within one check.
	second := `{"claudeAiOauth":{"accessToken":"a2","refreshToken":"r2","expiresAt":` + itoa(fresh) + `,"refreshTokenExpiresAt":` + itoa(refresh) + `}}`
	writeFile(t, held, second)
	poco.tendHeld(ctx, b)
	_, parked := ownerLoanPaths("claude", hub.loanDir("claude", "gymfi"), b.credential())
	if got := readFile(t, parked); got != second {
		t.Fatalf("the Hub's parked copy is %q, not the refreshed tokens", got)
	}

	// Idle for less than 3 minutes: the seat stays; then it goes home with the newest tokens.
	poco.tendHeld(ctx, b)
	if poco.heldBorrow("claude", loan.Local) == nil {
		t.Fatal("returned before the idle time")
	}
	key := leaseKey("claude", loan.Local)
	poco.seatHub.mu.Lock()
	poco.seatHub.heldIdle[key] = time.Now().Add(-4 * time.Minute)
	poco.seatHub.mu.Unlock()
	poco.tendHeld(ctx, b)
	if poco.heldBorrow("claude", loan.Local) != nil {
		t.Fatal("an idle, healthy borrowed seat was not returned to the Hub")
	}
	if got := readFile(t, cred); got != second {
		t.Fatalf("the Hub got %q back", got)
	}
}

func TestIdleSeatWithAShortTokenWaitsAnHour(t *testing.T) {
	ctx := context.Background()
	hub, poco := hubPair(t)
	soon := time.Now().Add(10 * time.Minute).UnixMilli() // under 15 minutes left
	body := `{"claudeAiOauth":{"accessToken":"a","refreshToken":"r","expiresAt":` + itoa(soon) + `}}`
	writeFile(t, filepath.Join(hub.signinDir("claude", "gymfi"), ".credentials.json"), body)
	loan, err := poco.acquireSignin(ctx, Borrow{Provider: "claude", Name: "gymfi", Peer: "dubai"})
	if err != nil {
		t.Fatal(err)
	}
	b := *poco.heldBorrow("claude", loan.Local)
	key := leaseKey("claude", loan.Local)
	poco.tendHeld(ctx, b)
	poco.seatHub.mu.Lock()
	poco.seatHub.heldIdle[key] = time.Now().Add(-10 * time.Minute)
	poco.seatHub.mu.Unlock()
	poco.tendHeld(ctx, b)
	if poco.heldBorrow("claude", loan.Local) == nil {
		t.Fatal("a seat whose access token ends within 15 minutes went back after 10 idle minutes")
	}
	poco.seatHub.mu.Lock()
	poco.seatHub.heldIdle[key] = time.Now().Add(-2 * time.Hour)
	poco.seatHub.mu.Unlock()
	poco.tendHeld(ctx, b)
	if poco.heldBorrow("claude", loan.Local) != nil {
		t.Fatal("the seat never went back")
	}
}

func TestSeatHealthy(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		name string
		e    tokenExpiry
		ok   bool
	}{
		{"unknown lifetimes are fine", tokenExpiry{}, true},
		{"access 20 min, refresh 2 days", tokenExpiry{now.Add(20 * time.Minute).Unix(), now.Add(48 * time.Hour).Unix()}, true},
		{"access 10 min", tokenExpiry{now.Add(10 * time.Minute).Unix(), 0}, false},
		{"refresh 12 hours", tokenExpiry{now.Add(time.Hour).Unix(), now.Add(12 * time.Hour).Unix()}, false},
		{"expired access", tokenExpiry{now.Add(-time.Hour).Unix(), 0}, false},
	} {
		if got := seatHealthy(c.e, now); got != c.ok {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestDownHubHandsLendingToItsBackup(t *testing.T) {
	ctx := context.Background()
	hub, poco := hubPair(t)
	backup, _ := newTestManager(t)
	backup.DeviceID = func() string { return "probook" }
	backup.PeerName = func(string) string { return "x" }
	poco.PeerName = func(id string) string { return map[string]string{"dubai": "dubai", "probook": "probook"}[id] }
	hub.PeerName = func(id string) string { return map[string]string{"poco": "POCO", "probook": "probook"}[id] }
	if _, err := hub.SetHub(ctx, HubSet{Hub: "self", Backup: "probook", Announced: true}); err != nil {
		t.Fatal(err)
	}
	down := false
	poco.PeerJSON = seatPeers("poco", map[string]*Manager{"dubai": hub}, &down)
	poco.watchHub(ctx)
	if poco.Settings().HubBackup != "probook" || poco.hubID() != "dubai" {
		t.Fatalf("the device did not learn the backup: %+v", poco.Settings())
	}
	down = true
	for i := 0; i < hubDownAfter; i++ {
		poco.watchHub(ctx)
	}
	if poco.hubID() != "probook" || !poco.HubState().Down {
		t.Fatalf("serving %q", poco.hubID())
	}
	// The backup lends while the Hub is down; the Hub's return puts it back.
	backup.SaveSettings(Settings{Hub: "dubai", HubBackup: "probook"})
	backup.seatHub.mu.Lock()
	backup.seatHub.down = true
	backup.seatHub.mu.Unlock()
	writeFile(t, filepath.Join(backup.signinDir("codex", "work"), "auth.json"), `{"tokens":{"access_token":"x"}}`)
	if !backup.mayLend() {
		t.Fatal("the backup does not lend while the Hub is down")
	}
	down = false
	poco.watchHub(ctx)
	if poco.hubID() != "dubai" {
		t.Fatal("the Hub did not take over again")
	}
}

func TestSignedOutDefaultIsNoSeat(t *testing.T) {
	out := []Account{
		{Provider: "claude", SeatAccount: "Default", Seat: 1, SignedOut: true},
		{Provider: "claude", SeatAccount: "gymfi", Seat: 1},
	}
	signedInSeats(out)
	if out[0].Seat != 0 || out[0].Seats != 0 || out[1].Seat != 1 || out[1].Seats != 1 {
		t.Fatalf("a device that holds no sign-in showed a seat: %+v", out)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestHubMirrorsSeatsToItsBackupWhichInstallsThemWhenTheHubIsDown(t *testing.T) {
	ctx := context.Background()
	hub, _ := hubPair(t)
	backup, _ := newTestManager(t)
	backup.DeviceID = func() string { return "probook" }
	backup.PeerName = func(id string) string { return map[string]string{"dubai": "dubai"}[id] }
	backup.PeerIDs = func() []string { return []string{"dubai"} }
	hub.PeerName = func(id string) string { return map[string]string{"poco": "POCO", "probook": "probook"}[id] }
	hub.PeerIDs = func() []string { return []string{"poco", "probook"} }
	if _, err := hub.SetHub(ctx, HubSet{Hub: "self", Backup: "probook", Announced: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := backup.SetHub(ctx, HubSet{Hub: "dubai", Backup: "self", Announced: true}); err != nil {
		t.Fatal(err)
	}
	hub.PeerJSON = seatPeers("dubai", map[string]*Manager{"probook": backup}, nil)
	body := `{"claudeAiOauth":{"accessToken":"a","refreshToken":"r"}}`
	writeFile(t, filepath.Join(hub.signinDir("claude", "gymfi"), ".credentials.json"), body)
	_ = hub.setSeat("claude", "gymfi", seatMeta{Account: "gymfi"})

	hub.mirrorSeats(ctx)
	if backup.isCoveySignin("claude", "gymfi") {
		t.Fatal("the backup used a copy while the Hub is up")
	}
	// Refreshed tokens reach the copy at the next check.
	body2 := `{"claudeAiOauth":{"accessToken":"a2","refreshToken":"r2"}}`
	writeFile(t, filepath.Join(hub.signinDir("claude", "gymfi"), ".credentials.json"), body2)
	hub.mirrorSeats(ctx)

	backup.seatHub.mu.Lock()
	backup.seatHub.down = true
	backup.seatHub.mu.Unlock()
	backup.promoteWhileServing()
	if got := readFile(t, filepath.Join(backup.signinDir("claude", "gymfi"), ".credentials.json")); got != body2 {
		t.Fatalf("the backup installed %q", got)
	}
	if !backup.canLend("claude", "gymfi") {
		t.Fatal("the serving backup does not lend the Hub's seat")
	}
	// A device other than the Hub cannot fill the backup with seats.
	if err := backup.ReceiveMirror("poco", SeatMirror{}); err == nil {
		t.Fatal("a device that is not the Hub wrote the mirror")
	}
}

func TestAnAPIKeySigninIsNoSeat(t *testing.T) {
	out := []Account{{Provider: "qwen", SeatAccount: "Default", Seat: 1, Seatless: true}}
	signedInSeats(out)
	if out[0].Seat != 0 || out[0].Seats != 0 || out[0].SignedOut {
		t.Fatalf("an API-key sign-in showed a seat: %+v", out[0])
	}
}

func TestAgySeatWithExtraKeyringItemsHandsOverCleaned(t *testing.T) {
	hub, poco := hubPair(t)
	tok := `{"token":{"access_token":"a","refresh_token":"r"},"id_token_email":"gemsharing666@gmail.com"}`
	raw, _ := json.Marshal(ssFile{Items: []ssStored{
		{Label: "Chromium Safe Storage", Attributes: map[string]string{"application": "chromium"}, Value: []byte("chrome-secret")},
		{Label: "Password for 'antigravity' on 'gemini'", Attributes: map[string]string{"service": "gemini", "username": "antigravity"}, Value: []byte(tok)},
	}})
	writeFile(t, poco.agyKeyringFile("gemsharing"), string(raw))
	poco.handoverSeats(context.Background())
	if poco.isCoveySignin("agy", "gemsharing") {
		t.Fatal("the device kept the Antigravity seat instead of handing it to the Hub")
	}
	gotRaw, err := os.ReadFile(hub.agyKeyringFile("gemsharing"))
	if err != nil {
		t.Fatalf("the Hub did not receive gemsharing: %v", err)
	}
	var got ssFile
	if err := json.Unmarshal(gotRaw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 1 || got.Items[0].Attributes["service"] != "gemini" || string(got.Items[0].Value) != tok {
		t.Fatalf("the Hub received unexpected keyring items: %+v", got.Items)
	}
}

func TestAgySeatClearsIdleDesktopKeyringDuplicateOnHandover(t *testing.T) {
	bin := t.TempDir()
	deskFile := filepath.Join(bin, "desktop-secret")
	tok := `{"token":{"access_token":"a","refresh_token":"r-same"},"id_token_email":"gymfiapp@gmail.com"}`
	writeFile(t, deskFile, tok)
	script := `#!/bin/sh
case "$1" in
  lookup)
    [ -f "` + deskFile + `" ] && cat "` + deskFile + `" && exit 0
    exit 1
    ;;
  clear)
    rm -f "` + deskFile + `"
    exit 0
    ;;
esac
exit 1
`
	tool := filepath.Join(bin, "secret-tool")
	if err := os.WriteFile(tool, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	hub, laptop := hubPair(t, bin)
	raw, _ := json.Marshal(ssFile{Items: []ssStored{
		{Label: "Password for 'antigravity' on 'gemini'", Attributes: map[string]string{"service": "gemini", "username": "antigravity"}, Value: []byte(tok)},
	}})
	writeFile(t, laptop.agyKeyringFile("gymfi"), string(raw))
	if !laptop.agyLoanOnDesktop("gymfi") {
		t.Fatal("expected duplicate desktop keyring item to be detected")
	}
	laptop.handoverSeats(context.Background())
	if laptop.isCoveySignin("agy", "gymfi") {
		t.Fatal("the Antigravity seat stayed on the laptop instead of moving to the Hub")
	}
	if _, err := os.Stat(deskFile); !os.IsNotExist(err) {
		t.Fatal("stale desktop keyring copy was not cleared before handover")
	}
	if !hub.isCoveySignin("agy", "gymfi") {
		t.Fatal("the Hub did not receive gymfi")
	}
}

func TestFinishSigninUnderHubHandsOverSynchronously(t *testing.T) {
	ctx := context.Background()
	hub, poco := hubPair(t)
	bin := t.TempDir()
	fakeCodex := filepath.Join(bin, "codex")
	script := `#!/bin/sh
echo "Open https://auth.openai.com/activate and enter ABCD-1234"
mkdir -p "$CODEX_HOME"
cat > "$CODEX_HOME/auth.json" <<'EOF'
{"tokens":{"access_token":"acc","refresh_token":"ref"}}
EOF
`
	if err := os.WriteFile(fakeCodex, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	prov, _ := json.Marshal([]Provider{
		{ID: "codex", Name: "Codex", Protocol: ProtoCodex, Command: []string{fakeCodex}},
	})
	writeFile(t, CustomProvidersFile(poco.State), string(prov))
	if _, err := poco.StartSignin(ctx, "codex", "", true); err == nil || !strings.Contains(err.Error(), "Hub") {
		t.Fatalf("expected Hub policy to refuse unnamed default sign-in, got: %v", err)
	}
	l, err := poco.StartSignin(ctx, "codex", "newseat", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := poco.FinishAgyLogin(ctx, l.ID, ""); err != nil {
		t.Fatal(err)
	}
	// Immediately after FinishAgyLogin returns (without any background wait), the Hub owns it.
	if poco.isCoveySignin("codex", "newseat") {
		t.Fatal("the signing device kept ownership of the new seat instead of handing it to the Hub")
	}
	if !hub.isCoveySignin("codex", "newseat") {
		t.Fatal("the Hub does not own the newly signed-in seat")
	}
	// The signing device must borrow it from the Hub to use it.
	loan, err := poco.acquireSignin(ctx, Borrow{Provider: "codex", Name: "newseat", Peer: "dubai"})
	if err != nil {
		t.Fatalf("the signing device could not borrow the seat back from the Hub: %v", err)
	}
	if poco.heldBorrow("codex", loan.Local) == nil {
		t.Fatal("expected borrowed seat on the signing device")
	}
}
