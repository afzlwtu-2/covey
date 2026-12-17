// Exercises Hub handoff, encrypted recovery and shared limits and warm-up claims with separate device managers.
package agentchat

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func assignmentPeers(t *testing.T) (hub, laptop, phone *Manager) {
	t.Helper()
	hub, phone = hubPairCloud(t)
	laptop, _ = newTestManager(t)
	laptop.DeviceID = func() string { return "laptop" }
	laptop.PeerName = func(id string) string { return id }
	if _, err := laptop.SetHub(context.Background(), HubSet{Hub: "dubai", Announced: true}); err != nil {
		t.Fatal(err)
	}
	hub.PeerJSON = seatPeers("dubai", map[string]*Manager{"laptop": laptop, "poco": phone}, nil)
	laptop.PeerJSON = seatPeers("laptop", map[string]*Manager{"dubai": hub}, nil)
	return hub, laptop, phone
}

func claimSeat(t *testing.T, holder *Manager, name string) heldBorrow {
	t.Helper()
	loan, err := holder.acquireSignin(context.Background(), Borrow{Provider: "codex", Name: name, Peer: "dubai", Assign: true})
	if err != nil {
		t.Fatal(err)
	}
	b := holder.heldBorrow("codex", loan.Local)
	if b == nil || !b.Assigned || !b.Ready {
		t.Fatal("seat was not assigned")
	}
	return *b
}

func TestAssignedSeatWaitsForHolderAndMovesItsLatestCredentials(t *testing.T) {
	ctx := context.Background()
	hub, laptop, phone := assignmentPeers(t)
	const first = `{"tokens":{"access_token":"first","refresh_token":"r1"}}`
	const rotated = `{"tokens":{"access_token":"rotated","refresh_token":"r2"}}`
	writeFile(t, filepath.Join(laptop.signinDir("codex", "work"), "auth.json"), first)
	rc, loan, err := laptop.handoverToHub(ctx, "codex", "work", "dubai")
	if err != nil || rc.Name != "work" || loan.Local == "" {
		t.Fatalf("registration left the signing device without a seat: %v", err)
	}
	b := *laptop.heldBorrow("codex", loan.Local)
	cred := filepath.Join(laptop.heldBorrowDir(b), b.credential())
	writeFile(t, cred, rotated)
	laptop.tendHeld(ctx, b)
	_, parked, _ := hub.seatPaths("codex", "work")
	sealed, err := os.ReadFile(parked)
	if err != nil || bytes.Contains(sealed, []byte("rotated")) {
		t.Fatal("the Hub checkpoint is missing or readable as plaintext")
	}
	data, encrypted, err := hub.readRecovery(parked)
	if err != nil || !encrypted || string(data) != rotated {
		t.Fatal("the Hub did not checkpoint the latest complete credential")
	}

	laptop.lendMu.Lock()
	unpin := laptop.pinSigninLocked(laptop.heldBorrowDir(b))
	laptop.lendMu.Unlock()
	tryPhone := func() error {
		_, err := phone.acquireSignin(ctx, Borrow{Provider: "codex", Name: "work", Peer: "dubai", Assign: true})
		return err
	}
	if err := tryPhone(); err == nil {
		t.Fatal("a running seat was moved")
	}
	unpin()

	// Online idle handoff: phone asks Hub, laptop cleanly releases and uploads newest credentials.
	taken := claimSeat(t, phone, "work")
	if fileExists(cred) || readFile(t, filepath.Join(phone.heldBorrowDir(taken), taken.credential())) != rotated {
		t.Fatal("handoff did not deactivate the old holder and deliver the newest copy")
	}
	if meta := phone.seatMetas()[leaseKey("codex", taken.Local)]; meta.Home != "laptop" {
		t.Fatal("handoff changed the seat's preferred home")
	}
	if _, err := phone.heldByHub("dubai", hubSeatRequest{Provider: "codex", Name: "work", Lease: b.ID}); !errors.Is(err, ErrConflict) {
		t.Fatal("a request for an earlier holder could act on this assignment")
	}

	// Option 3 offline takeover: phone goes offline after syncing a newer token; laptop claims
	// ownership from dubai's synced recovery copy, and when phone comes back online it retires
	// its stale copy.
	const rotated2 = `{"tokens":{"access_token":"rotated2","refresh_token":"r3"}}`
	phoneCred := filepath.Join(phone.heldBorrowDir(taken), taken.credential())
	writeFile(t, phoneCred, rotated2)
	if !phone.syncHeldSeat(ctx, taken) {
		t.Fatal("event-driven token sync did not push updated credentials")
	}
	// A second sync with unchanged bytes must be a no-op.
	if phone.syncHeldSeat(ctx, taken) {
		t.Fatal("event-driven token sync pushed unchanged credentials")
	}
	online := hub.PeerJSON
	hub.PeerJSON = func(ctx context.Context, peer, method, path string, in, out any) error {
		if peer == "poco" {
			return errors.New("poco offline")
		}
		return online(ctx, peer, method, path, in, out)
	}
	if err := laptop.reacquireChatSeat(ctx, "codex", b.Local); err != nil {
		t.Fatalf("offline takeover failed: %v", err)
	}
	if got := laptop.heldBorrow("codex", b.Local); got == nil || got.ID == b.ID ||
		readFile(t, filepath.Join(laptop.heldBorrowDir(*got), got.credential())) != rotated2 {
		t.Fatal("offline takeover did not deliver the latest synced copy to laptop")
	}
	if hub.leases()["codex/work"].Holder != "laptop" {
		t.Fatalf("Hub lease holder = %q, want laptop", hub.leases()["codex/work"].Holder)
	}
	// Phone returns online and reconciles ownership: its stale local copy is retired.
	hub.PeerJSON = online
	phone.reconcileOwnedSeats(ctx)
	if phone.heldBorrow("codex", taken.Local) != nil || fileExists(phoneCred) {
		t.Fatal("returning device did not retire its stale seat after offline takeover")
	}
}

func TestOption3AllFourProvidersAssignableAndProfileCoordinated(t *testing.T) {
	ctx := context.Background()
	hub, laptop, phone := assignmentPeers(t)
	for _, p := range []string{"claude", "codex", "qwen", "agy"} {
		if !hub.assignsSeats(p) {
			t.Fatalf("provider %q should use Option 3 seat ownership", p)
		}
	}

	// Sync a Hub profile group across seats and linked devices.
	if _, _, err := hub.SetAccountGroup("codex", "work", "Team Pool"); err != nil {
		t.Fatal(err)
	}
	laptop.syncHubProfileGroups(ctx)
	if hp, ok := laptop.cachedHubProfile("codex", "work"); !ok || hp.Group != "Team Pool" {
		t.Fatalf("client did not sync Hub profile group: ok=%v hp=%+v", ok, hp)
	}

	// Hub-coordinated limits refresh: when all owning devices are offline, Hub returns the
	// last reported limits cleanly without error.
	writeFile(t, filepath.Join(hub.signinDir("codex", "work"), "auth.json"), `{"tokens":{"access_token":"test-seat"}}`)
	_ = hub.setSeat("codex", "work", seatMeta{Account: "work"})
	claimSeat(t, laptop, "work")
	q, err := phone.refreshSeatQuota(ctx, "codex", "work", "dubai", true)
	if err != nil || len(q.Limits) == 0 {
		t.Fatalf("online Hub refresh failed: %+v, %v", q, err)
	}
	online := hub.PeerJSON
	hub.PeerJSON = func(ctx context.Context, peer, method, path string, in, out any) error {
		if peer == "laptop" {
			return errors.New("laptop offline")
		}
		return online(ctx, peer, method, path, in, out)
	}
	offlineQ, err := phone.refreshSeatQuota(ctx, "codex", "work", "dubai", true)
	if err != nil || offlineQ.Updated != q.Updated || len(offlineQ.Limits) != len(q.Limits) {
		t.Fatalf("offline Hub refresh should return last reported limits: got %+v err=%v", offlineQ, err)
	}
}

func TestEventDrivenTokenWatcherSyncsOnCredentialWrite(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub, laptop, _ := assignmentPeers(t)
	const initial = `{"tokens":{"access_token":"v1","refresh_token":"r1"}}`
	const updated = `{"tokens":{"access_token":"v2","refresh_token":"r2"}}`
	writeFile(t, filepath.Join(laptop.signinDir("codex", "watch"), "auth.json"), initial)
	_, loan, err := laptop.handoverToHub(ctx, "codex", "watch", "dubai")
	if err != nil || loan.Local == "" {
		t.Fatalf("handover failed: %v", err)
	}
	go laptop.runTokenWatch(ctx)
	// Wait briefly for inotify watch registration.
	time.Sleep(80 * time.Millisecond)
	b := *laptop.heldBorrow("codex", loan.Local)
	writeFile(t, filepath.Join(laptop.heldBorrowDir(b), b.credential()), updated)

	_, parked, _ := hub.seatPaths("codex", "watch")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if data, ok, err := hub.readRecovery(parked); err == nil && ok && string(data) == updated {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("inotify token watcher did not sync updated token file to Hub within 3s")
}

func TestHubRankHoldersPrefersComputerOverPhone(t *testing.T) {
	hub, laptop, phone := assignmentPeers(t)
	hub.PeerKnownOS = func(id string) string {
		if id == "poco" {
			return "android"
		}
		return "linux"
	}
	for _, name := range []string{"work", "work-2"} {
		writeFile(t, filepath.Join(hub.signinDir("codex", name), "auth.json"), `{"tokens":{"access_token":"test"}}`)
		_ = hub.setSeat("codex", name, seatMeta{Account: "work"})
	}
	claimSeat(t, phone, "work")
	claimSeat(t, laptop, "work-2")
	_, seats := hub.hubProfileSeats("codex", "work", "work")
	held, _ := hub.rankProfileHolders("codex", seats, "")
	if len(held) != 2 || held[0].holder != "laptop" || held[1].holder != "poco" {
		t.Fatalf("rankProfileHolders = %+v, want laptop before poco", held)
	}
	// When phone itself is the requester for a limits refresh, prefer phone if it owns a seat.
	heldReq, _ := hub.rankProfileHolders("codex", seats, "poco")
	if len(heldReq) != 2 || heldReq[0].holder != "poco" {
		t.Fatalf("rankProfileHolders(preferred=poco) = %+v, want poco first", heldReq)
	}
}

func TestAssignedSeatsShareOneWarmupAndRefreshOnTheirHolder(t *testing.T) {
	ctx := context.Background()
	hub, laptop, phone := assignmentPeers(t)
	for _, name := range []string{"work", "work-2"} {
		writeFile(t, filepath.Join(hub.signinDir("codex", name), "auth.json"), `{"tokens":{"access_token":"test-seat"}}`)
		if err := hub.setSeat("codex", name, seatMeta{Account: "work"}); err != nil {
			t.Fatal(err)
		}
	}
	a := claimSeat(t, laptop, "work")
	b := claimSeat(t, phone, "work-2")
	window := func(holder *Manager, seat heldBorrow, name string) LendReply {
		t.Helper()
		var rep LendReply
		err := holder.PeerJSON(ctx, "dubai", http.MethodPost, Prefix+"/signins/codex/"+seat.Name+"/lend",
			LendRequest{Action: "warmup-claim", Lease: seat.ID, Window: name}, &rep)
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	if !window(laptop, a, "5h").WarmupGranted || window(phone, b, "5h").WarmupGranted {
		t.Fatal("two seats of one account could warm the same window")
	}
	q, err := phone.refreshSeatQuota(ctx, "codex", "work", "dubai", true)
	if err != nil || q.Error != "" || len(q.Limits) == 0 || hub.leases()["codex/work"].Holder != "laptop" {
		t.Fatalf("the current holder did not refresh limits while keeping the seat: %+v, %v", q, err)
	}
	if got := hub.custodyQuota("codex", "work-2"); got.Updated != q.Updated || len(got.Limits) != len(q.Limits) {
		t.Fatalf("other seat of the same account showed different limits: %+v", got)
	}
}
