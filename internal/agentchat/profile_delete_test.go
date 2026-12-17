// Tests deleting a profile everywhere: the asking device, the Hub (also a seat it has lent), devices that were offline (on their next sync), a Hub that was down (told later), no resurrection from old copies, and a new sign-in of the same account working again.
package agentchat

import (
	"context"
	"path/filepath"
	"testing"
)

func hubSeatIDs(m *Manager, provider, account string) []string {
	var out []string
	for _, s := range m.seatsOfProfile(provider, account) {
		out = append(out, s.ID)
	}
	return out
}

func TestDeleteProfileEverywhere(t *testing.T) {
	ctx := context.Background()
	hub, laptop, phone := assignmentPeers(t)
	hub.PeerIDs = nil // announce is a goroutine; the test syncs each device itself
	writeFile(t, filepath.Join(laptop.signinDir("codex", "work"), "auth.json"), `{"tokens":{"access_token":"a","refresh_token":"r"}}`)
	if _, _, err := laptop.handoverToHub(ctx, "codex", "work", "dubai"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(hub.signinDir("codex", "keep"), "auth.json"), `{"tokens":{"access_token":"k"}}`)
	_ = hub.setSeat("codex", "keep", seatMeta{Account: "keep"})
	ids := hubSeatIDs(hub, "codex", "work")
	if len(ids) != 1 || ids[0] == "" || len(laptop.seatsOfProfile("codex", "work")) != 1 {
		t.Fatalf("setup: hub %v laptop %+v", ids, laptop.seatsOfProfile("codex", "work"))
	}
	// The phone was away with an old copy of the same seat.
	writeFile(t, filepath.Join(phone.signinDir("codex", "work"), "auth.json"), `{"tokens":{"access_token":"old"}}`)
	_ = phone.setSeat("codex", "work", seatMeta{Account: "work", ID: ids[0]})

	res, err := laptop.DeleteProfile(ctx, ProfileDelete{Provider: "codex", Account: "work"})
	if err != nil || res.Removed != 1 || res.HubPending || res.Seats != 1 {
		t.Fatalf("delete: %+v %v", res, err)
	}
	if len(laptop.seatsOfProfile("codex", "work")) != 0 {
		t.Fatal("the asking device kept its copy")
	}
	if hub.isCoveySignin("codex", "work") || hub.leases()[leaseKey("codex", "work")].ID != "" {
		t.Fatal("the Hub kept the lent seat")
	}
	if !hub.isCoveySignin("codex", "keep") {
		t.Fatal("another profile was removed")
	}
	if _, ok := hub.loadHubProfiles().Deleted[ids[0]]; !ok {
		t.Fatal("no tombstone on the Hub")
	}

	// The phone comes back: its next sync removes its copy, so it never hands it to the Hub.
	phone.resyncHubProfiles(ctx)
	if phone.isCoveySignin("codex", "work") {
		t.Fatal("the device that was away kept the deleted seat")
	}
	// An old copy sent anyway is refused.
	if _, err := hub.ReceiveSeat("poco", SeatTransfer{Transfer: newID(), Provider: "codex", Name: "work", Account: "work",
		SeatID: ids[0], Credential: "auth.json", Credentials: []byte(`{"tokens":{"access_token":"old"}}`)}); err == nil {
		t.Fatal("the Hub took back a deleted seat")
	}

	// Signing the same account in again is a new seat and works.
	writeFile(t, filepath.Join(laptop.signinDir("codex", "work"), "auth.json"), `{"tokens":{"access_token":"b","refresh_token":"s"}}`)
	if _, _, err := laptop.handoverToHub(ctx, "codex", "work", "dubai"); err != nil {
		t.Fatalf("a new sign-in after delete: %v", err)
	}
	if !hub.isCoveySignin("codex", "work") {
		t.Fatal("the new sign-in did not reach the Hub")
	}
}

func TestDeleteProfileWhileHubIsDown(t *testing.T) {
	ctx := context.Background()
	hub, laptop, _ := assignmentPeers(t)
	hub.PeerIDs = nil
	writeFile(t, filepath.Join(laptop.signinDir("codex", "work"), "auth.json"), `{"tokens":{"access_token":"a","refresh_token":"r"}}`)
	if _, _, err := laptop.handoverToHub(ctx, "codex", "work", "dubai"); err != nil {
		t.Fatal(err)
	}
	down := true
	laptop.PeerJSON = seatPeers("laptop", map[string]*Manager{"dubai": hub}, &down)
	res, err := laptop.DeleteProfile(ctx, ProfileDelete{Provider: "codex", Account: "work"})
	if err != nil || !res.HubPending || res.Removed != 1 {
		t.Fatalf("delete with the Hub down: %+v %v", res, err)
	}
	if !hub.isCoveySignin("codex", "work") {
		t.Fatal("setup: the Hub could not have heard")
	}
	down = false
	laptop.flushProfileDeletes(ctx)
	if hub.isCoveySignin("codex", "work") {
		t.Fatal("the Hub was not told once it answered")
	}
	for id, d := range laptop.localTombstones() {
		if d.Pending {
			t.Fatalf("tombstone %s still waits for the Hub", id)
		}
	}
}

func TestDeleteProfileWithoutHub(t *testing.T) {
	m, _ := newTestManager(t)
	writeFile(t, filepath.Join(m.signinDir("claude", "gymfi"), ".credentials.json"), `{"claudeAiOauth":{"accessToken":"a","refreshToken":"r"}}`)
	writeFile(t, filepath.Join(m.signinDir("claude", "gymfi-2"), ".credentials.json"), `{"claudeAiOauth":{"accessToken":"b","refreshToken":"s"}}`)
	_ = m.setSeat("claude", "gymfi", seatMeta{Account: "gymfi"})
	_ = m.setSeat("claude", "gymfi-2", seatMeta{Account: "gymfi"})
	res, err := m.DeleteProfile(context.Background(), ProfileDelete{Provider: "claude", Account: "gymfi"})
	if err != nil || res.Removed != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	if m.isCoveySignin("claude", "gymfi") || m.isCoveySignin("claude", "gymfi-2") {
		t.Fatal("a seat of the profile stayed")
	}
	if _, err := m.DeleteProfile(context.Background(), ProfileDelete{Provider: "claude", Account: ""}); err == nil {
		t.Fatal("an empty profile name was accepted")
	}
}
