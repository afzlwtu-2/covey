// Checks that the agent's chat proxy records the route it reaches a paired device by as its own "chat" link.
package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"covey/internal/peerlink"
	"covey/internal/transport"
	"covey/internal/transport/relay"
)

func TestChatProxyRecordsItsOwnLink(t *testing.T) {
	state := t.TempDir()
	peer := strings.Repeat("ab", 32)
	rec := &peerlink.Recorder{StateDir: state, Service: peerlink.ServiceChat, PID: 1}
	defer rec.Release()
	use := linkUse{cand: transport.Candidate{DeviceID: peer, Endpoint: relay.EndpointHost, Transport: relay.ID, PathKind: "relay"}}
	use.record(withLinkRecorder(context.Background(), rec), peer)
	links, err := peerlink.Read(state, peer, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	chat, ok := links[peerlink.ServiceChat]
	if !ok || chat.Label != "Relay" || !chat.Open {
		t.Fatalf("chat link: %+v (all %+v)", chat, links)
	}
	if _, ssh := links[peerlink.ServiceSSH]; ssh {
		t.Fatal("the chat proxy's route was recorded as Terminal's")
	}
}
