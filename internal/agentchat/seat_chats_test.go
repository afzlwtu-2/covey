// Checks that a seat in an open chat's sign-ins stays on its owner, online and offline, and moves once the chat is done.
package agentchat

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeatInAChatsSigninsStaysWithItsOwner(t *testing.T) {
	ctx := context.Background()
	hub, laptop, phone := assignmentPeers(t)
	writeFile(t, filepath.Join(laptop.signinDir("codex", "work"), "auth.json"),
		`{"tokens":{"access_token":"a","refresh_token":"r"}}`)
	_, loan, err := laptop.handoverToHub(ctx, "codex", "work", "dubai")
	if err != nil || loan.Local == "" {
		t.Fatalf("registration: %v", err)
	}
	b := *laptop.heldBorrow("codex", loan.Local)
	take := func() error {
		_, err := phone.acquireSignin(ctx, Borrow{Provider: "codex", Name: "work", Peer: "dubai", Assign: true})
		return err
	}

	// An active chat lists the seat in its Sign-ins rotation only.
	laptop.mu.Lock()
	laptop.sessions["c1"] = &Session{m: laptop, info: Info{ID: "c1", Title: "Fix login", Status: StatusWorking,
		Provider: "claude", Plan: &Plan{Targets: []Target{{Provider: "claude"}, {Provider: "codex", Account: b.Local}}}}}
	laptop.mu.Unlock()

	// Online: the owner refuses and says why.
	err = take()
	if err == nil || !strings.Contains(err.Error(), "a chat on") {
		t.Fatalf("a seat in a chat's sign-ins moved or the reason was lost: %v", err)
	}
	if hub.leases()["codex/work"].Holder != "laptop" {
		t.Fatal("the refusal changed the owner")
	}

	// Offline: the Hub refuses from the owner's last report and lists the seat as in a chat.
	laptop.reportSeatChats(ctx)
	if !hub.seatInChat("codex", "work") {
		t.Fatal("the Hub did not keep the owner's report")
	}
	online := hub.PeerJSON
	hub.PeerJSON = func(ctx context.Context, peer, method, path string, in, out any) error {
		if peer == "laptop" {
			return errors.New("laptop offline")
		}
		return online(ctx, peer, method, path, in, out)
	}
	if err := take(); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("an offline owner's chat seat was taken: %v", err)
	}
	listed := false
	for _, a := range hub.accountList(ctx) {
		if a.Provider == "codex" && a.Account == "work" {
			listed = a.InChat
		}
	}
	if !listed {
		t.Fatal("the Hub does not show the seat as in a chat")
	}

	// A device cannot pin a seat it does not own.
	if err := phone.PeerJSON(ctx, "dubai", "POST", Prefix+"/seat-hub/seat-chats",
		seatChatsReport{Seats: []string{"codex/work"}}, &struct{}{}); err != nil {
		t.Fatal(err)
	}

	// The chat finishes but stays open: the report clears and the seat can move.
	hub.PeerJSON = online
	laptop.mu.Lock()
	laptop.sessions["c1"].info.Status = StatusIdle
	laptop.mu.Unlock()
	laptop.reportSeatChats(ctx)
	if hub.seatInChat("codex", "work") {
		t.Fatal("an idle chat still pins the seat")
	}
	if err := take(); err != nil {
		t.Fatalf("an unused seat did not move: %v", err)
	}
	if hub.leases()["codex/work"].Holder != "poco" {
		t.Fatal("the phone does not own the seat")
	}
}

func TestChatHoldsSignins(t *testing.T) {
	for _, c := range []struct {
		info Info
		want bool
	}{
		{Info{Status: StatusWorking}, true},
		{Info{Status: StatusIdle, Live: true}, false},
		{Info{Status: StatusIdle, Background: 1}, true},
		{Info{Status: StatusSleeping}, false},
		{Info{Status: StatusSleeping, Loop: true}, true},
		{Info{Status: StatusSleeping, QuotaWait: 1}, true},
		{Info{Status: StatusError}, false},
		{Info{Status: StatusError, Retrying: 1}, true},
	} {
		if got := chatHoldsSignins(c.info); got != c.want {
			t.Errorf("%+v: got %v", c.info.Status, got)
		}
	}
}

func TestAssignedSeatMovesWithAnIdleAgentStillOpen(t *testing.T) {
	ctx := context.Background()
	hub, laptop, phone := assignmentPeers(t)
	writeFile(t, filepath.Join(laptop.signinDir("codex", "work"), "auth.json"),
		`{"tokens":{"access_token":"a","refresh_token":"r"}}`)
	_, loan, err := laptop.handoverToHub(ctx, "codex", "work", "dubai")
	if err != nil {
		t.Fatal(err)
	}
	chat, err := laptop.Create(CreateRequest{Provider: "codex", Account: loan.Local, Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, laptop, chat.ID, "an idle running agent", func(i Info, _ []Item) bool {
		return i.Status == StatusIdle && i.Live
	})
	if _, err := phone.acquireSignin(ctx, Borrow{Provider: "codex", Name: "work", Peer: "dubai", Assign: true}); err != nil {
		t.Fatalf("idle seat did not move: %v", err)
	}
	if got := laptop.mustInfo(t, chat.ID); got.Live || got.Status != StatusSleeping {
		t.Fatalf("the old idle chat did not become resumable: %+v", got)
	}
	if hub.leases()["codex/work"].Holder != "poco" {
		t.Fatal("the requesting phone does not own the seat")
	}
}
