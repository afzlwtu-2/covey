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
	online := hub.PeerJSON
	hub.PeerJSON = func(ctx context.Context, peer, method, path string, in, out any) error {
		if peer == "laptop" {
			return errors.New("laptop unavailable")
		}
		return online(ctx, peer, method, path, in, out)
	}
	if err := tryPhone(); err == nil || hub.leases()["codex/work"].Holder != "laptop" {
		t.Fatal("an unreachable holder lost its seat")
	}
	hub.PeerJSON = online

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
	phone.parkAssignedSeats()
	if err := laptop.reacquireChatSeat(ctx, "codex", b.Local); err != nil {
		t.Fatal(err)
	}
	if got := laptop.heldBorrow("codex", b.Local); got == nil || got.ID == b.ID ||
		readFile(t, filepath.Join(laptop.heldBorrowDir(*got), got.credential())) != rotated {
		t.Fatal("the home device did not reacquire the parked copy after shutdown")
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
