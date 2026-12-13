// Verifies retryable connection retirement and approval delivery to the active operator.
package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"

	"covey/internal/agentchat"
	"covey/internal/alerts"
)

func TestChatDropsDialStartedOnOldNetwork(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	started, respond := make(chan struct{}), make(chan struct{})
	p := peerProxies{dial: func(context.Context, string) (net.Conn, string, error) {
		close(started)
		<-respond
		return client, "", nil
	}}
	result := make(chan error, 1)
	go func() {
		_, err := p.dialTracked(context.Background(), "peer")
		result <- err
	}()
	<-started
	p.dropConnections()
	close(respond)
	if err := <-result; err == nil {
		t.Fatal("dial from the previous network was adopted")
	}
	if _, err := server.Read(make([]byte, 1)); err == nil {
		t.Fatal("a rejected dial was left open")
	}
}

func TestPendingActionNotifiesWatchingOperator(t *testing.T) {
	for request, kind := range map[string]string{
		agentchat.RequestPermission: alerts.KindApproval,
		agentchat.RequestQuestion:   alerts.KindQuestion,
		"secret":                    alerts.KindAttention,
	} {
		t.Run(request, func(t *testing.T) {
			state := t.TempDir()
			chatAlert(state, agentchat.Attention{
				Info:    agentchat.Info{ID: "c1", Operator: "phone", OperatorAt: 1, Origin: "older", ProviderName: "Codex", Mode: "auto"},
				Waiting: true, Request: request, Title: "The agent needs you",
				Watched: true, Here: true,
			})
			entries, err := os.ReadDir(alerts.OutboxDir(state))
			if err != nil || len(entries) != 1 {
				t.Fatalf("action wasn't queued: %v", err)
			}
			raw, err := os.ReadFile(filepath.Join(alerts.OutboxDir(state), entries[0].Name()))
			if err != nil {
				t.Fatal(err)
			}
			var notice alerts.Alert
			if err := json.Unmarshal(raw, &notice); err != nil ||
				notice.Kind != kind || notice.Also != "phone" || !notice.OnlyAlso || notice.Chat != "c1" {
				t.Fatalf("action went to the wrong place: %+v, %v", notice, err)
			}
		})
	}
}
