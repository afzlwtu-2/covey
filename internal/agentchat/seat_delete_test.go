// Tests deleting one seat everywhere: the profile's other seat stays on every device, a Hub that is down or too old hears later and never deletes the whole profile, a seat a chat uses elsewhere is refused, and a device without the seat can delete it.
package agentchat

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// twoSeats gives the laptop two seats of codex/hrm, both owned through the Hub.
func twoSeats(t *testing.T) (hub, laptop, phone *Manager, bad, good profileSeat) {
	t.Helper()
	hub, laptop, phone = assignmentPeers(t)
	hub.PeerIDs = nil // announce is a goroutine; the test syncs each device itself
	for _, name := range []string{"hrm", "hrm-2"} {
		writeFile(t, filepath.Join(laptop.signinDir("codex", name), "auth.json"), `{"tokens":{"access_token":"`+name+`","refresh_token":"r"}}`)
		_ = laptop.setSeat("codex", name, seatMeta{Account: "hrm"})
		if _, _, err := laptop.handoverToHub(context.Background(), "codex", name, "dubai"); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range laptop.seatsOfProfile("codex", "hrm") {
		if s.Held.Name == "hrm" {
			bad = s
		} else {
			good = s
		}
	}
	if bad.ID == "" || good.ID == "" || bad.ID == good.ID {
		t.Fatalf("setup: %+v %+v", bad, good)
	}
	return hub, laptop, phone, bad, good
}

func onlyGoodLeft(t *testing.T, where string, m *Manager, good profileSeat) {
	t.Helper()
	left := m.seatsOfProfile("codex", "hrm")
	if len(left) != 1 || left[0].ID != good.ID {
		t.Fatalf("%s: want only the other seat, have %+v", where, left)
	}
}

func TestDeleteSeatKeepsTheProfilesOtherSeat(t *testing.T) {
	ctx := context.Background()
	hub, laptop, phone, bad, good := twoSeats(t)
	// The phone was away with an old copy of the deleted seat.
	writeFile(t, filepath.Join(phone.signinDir("codex", "hrm"), "auth.json"), `{"tokens":{"access_token":"old"}}`)
	_ = phone.setSeat("codex", "hrm", seatMeta{Account: "hrm", ID: bad.ID})

	res, err := laptop.DeleteSeat(ctx, SeatDelete{Provider: "codex", Name: bad.Name, SeatID: bad.ID})
	if err != nil || res.Removed != 1 || res.HubPending {
		t.Fatalf("delete: %+v %v", res, err)
	}
	onlyGoodLeft(t, "laptop", laptop, good)
	onlyGoodLeft(t, "hub", hub, good)
	phone.resyncHubProfiles(ctx)
	if phone.isCoveySignin("codex", "hrm") {
		t.Fatal("a device that was away kept the deleted seat")
	}
	laptop.resyncHubProfiles(ctx)
	onlyGoodLeft(t, "laptop after a sync", laptop, good)
}

func TestDeleteSeatWhileHubIsDownOrTooOld(t *testing.T) {
	ctx := context.Background()
	hub, laptop, _, bad, good := twoSeats(t)
	reach := laptop.PeerJSON
	var paths []string
	laptop.PeerJSON = func(ctx context.Context, peer, method, path string, in, out any) error {
		paths = append(paths, path)
		if strings.HasSuffix(path, "/seat-delete") {
			return statusErr{code: http.StatusNotFound, apiCode: "not_found", msg: "404"}
		}
		return reach(ctx, peer, method, path, in, out)
	}
	res, err := laptop.DeleteSeat(ctx, SeatDelete{Provider: "codex", SeatID: bad.ID})
	if err != nil || !res.HubPending || res.Removed != 1 {
		t.Fatalf("delete: %+v %v", res, err)
	}
	laptop.flushProfileDeletes(ctx)
	laptop.flushSeatDeletes(ctx)
	for _, p := range paths {
		if strings.HasSuffix(p, "/profile-delete") {
			t.Fatal("a seat delete was sent as a profile delete")
		}
	}
	if d := laptop.localTombstones()[bad.ID]; !d.PendingSeat || d.Pending {
		t.Fatalf("the seat must wait for the Hub as a seat: %+v", d)
	}
	onlyGoodLeft(t, "laptop", laptop, good)
	if len(hub.seatsOfProfile("codex", "hrm")) != 2 {
		t.Fatal("setup: the Hub could not have heard")
	}
	laptop.PeerJSON = reach
	laptop.flushSeatDeletes(ctx)
	onlyGoodLeft(t, "hub once told", hub, good)
	if laptop.localTombstones()[bad.ID].PendingSeat {
		t.Fatal("the seat still waits for the Hub")
	}
}

func TestDeleteSeatHeldByAnotherDevice(t *testing.T) {
	ctx := context.Background()
	hub, laptop, phone, bad, good := twoSeats(t)
	// A chat on the laptop uses it: the phone may not delete it.
	busy := map[string]seatChatsEntry{"laptop": {At: time.Now().Unix(), Seats: []string{leaseKey("codex", "hrm")}}}
	if err := storeBorrowRecord(hub.seatChatsFile(), busy); err != nil {
		t.Fatal(err)
	}
	req := SeatDelete{Provider: "codex", SeatID: bad.ID, Account: "hrm"}
	if _, err := phone.DeleteSeat(ctx, req); !errors.Is(err, ErrBusy) || !strings.Contains(err.Error(), "laptop") {
		t.Fatalf("a seat in a chat elsewhere: %v", err)
	}
	if len(hub.seatsOfProfile("codex", "hrm")) != 2 || len(phone.localTombstones()) != 0 {
		t.Fatal("a refused delete changed something")
	}
	if err := storeBorrowRecord(hub.seatChatsFile(), map[string]seatChatsEntry{}); err != nil {
		t.Fatal(err)
	}
	if _, err := phone.DeleteSeat(ctx, req); err != nil {
		t.Fatal(err)
	}
	onlyGoodLeft(t, "hub", hub, good)
	laptop.resyncHubProfiles(ctx)
	onlyGoodLeft(t, "laptop", laptop, good)
}

func TestDeleteSeatWithoutHub(t *testing.T) {
	m, _ := newTestManager(t)
	for _, n := range []string{"gymfi", "gymfi-2"} {
		writeFile(t, filepath.Join(m.signinDir("claude", n), ".credentials.json"), `{"claudeAiOauth":{"accessToken":"a","refreshToken":"r"}}`)
	}
	_ = m.setSeat("claude", "gymfi-2", seatMeta{Account: "gymfi"})
	// One with a seat ID, one that never got one.
	for _, n := range []string{"gymfi-2", "gymfi"} {
		if res, err := m.DeleteSeat(context.Background(), SeatDelete{Provider: "claude", Name: n}); err != nil || res.Removed != 1 {
			t.Fatalf("%s: %+v %v", n, res, err)
		}
		if m.isCoveySignin("claude", n) {
			t.Fatalf("%s stayed", n)
		}
		if n == "gymfi-2" && !m.isCoveySignin("claude", "gymfi") {
			t.Fatal("the other seat was removed")
		}
	}
	for _, bad := range []SeatDelete{{Provider: "claude"}, {Provider: "claude", Name: "nobody"}, {Provider: "opencode", Name: "x"}} {
		if _, err := m.DeleteSeat(context.Background(), bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}
