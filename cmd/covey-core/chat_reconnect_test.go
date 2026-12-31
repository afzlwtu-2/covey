// Verifies retryable connection retirement and approval delivery to the active operator.
package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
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
			wantTo := []string{"phone"}
			if request == "secret" {
				// PIN prompts go to every subscribed device (here Origin "older") as well as the operator.
				wantTo = []string{"older", "phone"}
			}
			if err := json.Unmarshal(raw, &notice); err != nil ||
				notice.Kind != kind || !notice.OnlyTo || len(notice.To) != len(wantTo) || notice.Chat != "c1" {
				t.Fatalf("action went to the wrong place: %+v, %v", notice, err)
			}
			for i, w := range wantTo {
				if notice.To[i] != w {
					t.Fatalf("action went to the wrong place: %+v, want %v", notice.To, wantTo)
				}
			}
		})
	}
}

// A finished turn reaches only the chat's subscribers: by default the device that started it.
// Other devices stay silent until they subscribe, and a removed device hears nothing.
func TestChatAlertsGoOnlyToTheChatsSubscribers(t *testing.T) {
	queued := func(state string) []alerts.Alert {
		entries, _ := os.ReadDir(alerts.OutboxDir(state))
		var out []alerts.Alert
		for _, e := range entries {
			raw, _ := os.ReadFile(filepath.Join(alerts.OutboxDir(state), e.Name()))
			var a alerts.Alert
			_ = json.Unmarshal(raw, &a)
			out = append(out, a)
		}
		return out
	}
	// Started on the phone: only the phone.
	state := t.TempDir()
	chatAlert(state, agentchat.Attention{Info: agentchat.Info{ID: "c1", Origin: "phone", ProviderName: "Codex"}, Title: "done"})
	if q := queued(state); len(q) != 1 || !q[0].OnlyTo || len(q[0].To) != 1 || q[0].To[0] != "phone" {
		t.Fatalf("phone chat: %+v", q)
	}
	// Started here, nobody else subscribed: nothing leaves this device.
	state = t.TempDir()
	chatAlert(state, agentchat.Attention{Info: agentchat.Info{ID: "c2", ProviderName: "Codex"}, Title: "done"})
	if q := queued(state); len(q) != 0 {
		t.Fatalf("local chat went out: %+v", q)
	}
	// The tablet subscribed and this device was removed: only the tablet.
	state = t.TempDir()
	chatAlert(state, agentchat.Attention{Info: agentchat.Info{ID: "c3", ProviderName: "Codex", AlertsSet: true, AlertsTo: []string{"tablet"}}, Title: "done"})
	if q := queued(state); len(q) != 1 || q[0].To[0] != "tablet" {
		t.Fatalf("subscribed tablet: %+v", q)
	}
}

// A question or approval in a chat the owner has in front here still chimes once (they may be
// typing or reading another window), with no notification; a finished turn stays quiet.
func TestWatchedChatQuestionChimesOnce(t *testing.T) {
	var chimes int
	prev := watchedChatChime
	watchedChatChime = func(string) { chimes++ }
	defer func() { watchedChatChime = prev }()
	info := agentchat.Info{ID: "c1", ProviderName: "Claude Code"}
	for _, tc := range []struct {
		name string
		a    agentchat.Attention
		want int
	}{
		{"question in front", agentchat.Attention{Info: info, Waiting: true, Request: agentchat.RequestQuestion, Watched: true, Here: true}, 1},
		{"approval in front", agentchat.Attention{Info: info, Waiting: true, Request: agentchat.RequestPermission, Watched: true, Here: true}, 1},
		{"credential PIN in front", agentchat.Attention{Info: info, Waiting: true, Request: "secret", Watched: true, Here: true}, 1},
		{"credential PIN in front with remote operator", agentchat.Attention{Info: agentchat.Info{ID: "c1", ProviderName: "Claude Code", Operator: "phone", OperatorAt: 1}, Waiting: true, Request: "secret", Watched: true, Here: true}, 1},
		{"finished in front", agentchat.Attention{Info: info, Watched: true, Here: true}, 0},
		{"watched from another device", agentchat.Attention{Info: info, Waiting: true, Request: agentchat.RequestQuestion, Watched: true}, 0},
	} {
		chimes = 0
		state := t.TempDir()
		chatAlert(state, tc.a)
		if chimes != tc.want {
			t.Errorf("%s: %d chimes, want %d", tc.name, chimes, tc.want)
		}
		if tc.a.Request != "secret" || tc.a.Info.Operator == "" {
			if entries, _ := os.ReadDir(alerts.OutboxDir(state)); len(entries) != 0 {
				t.Errorf("%s: a watched chat sent an alert", tc.name)
			}
		}
	}
	// A PIN prompt when Watched is true but Here is false (e.g. local window went idle or another
	// client polled) must still alert locally on desktop so the owner hears the beep.
	a := agentchat.Attention{Info: info, Waiting: true, Request: "secret", Watched: true, Here: false}
	if here, _ := chatAlertDestinations(a, "", false); !here {
		t.Fatalf("PIN prompt with Watched=true, Here=false dropped local alert")
	}
}

func TestWatchedAndroidChatGetsLocalQuestionAlert(t *testing.T) {
	a := agentchat.Attention{
		Info:    agentchat.Info{AlertsSet: true, AlertsTo: []string{agentchat.SelfDevice, "other"}},
		Waiting: true, Watched: true, Here: true,
	}
	if here, away := chatAlertDestinations(a, "", true); !here || len(away) != 0 {
		t.Fatalf("foreground Android chat alert went to here=%t, away=%v", here, away)
	}
	if here, away := chatAlertDestinations(a, "other", true); here || len(away) != 1 || away[0] != "other" {
		t.Fatalf("remote operator alert went to here=%t, away=%v", here, away)
	}
}

func TestChatAlertWhileUsingAnotherChatHere(t *testing.T) {
	phone := agentchat.Info{AlertsSet: true, AlertsTo: []string{"phone"}}
	for _, tc := range []struct {
		name  string
		a     agentchat.Attention
		local bool
		peer  string
	}{
		{"done", agentchat.Attention{Info: phone, Here: true}, true, ""},
		{"failed", agentchat.Attention{Info: phone, Failed: true, Here: true}, true, ""},
		{"idle", agentchat.Attention{Info: phone}, false, "phone"},
		{"watched", agentchat.Attention{Info: phone, Here: true, Watched: true}, false, ""},
		{"muted", agentchat.Attention{Info: agentchat.Info{AlertsSet: true}, Here: true}, false, ""},
		{"question", agentchat.Attention{Info: agentchat.Info{Origin: "tablet"}, Waiting: true, Here: true}, false, "tablet"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local, peers := chatAlertDestinations(tc.a, tc.a.OperatorTarget(), false)
			if local != tc.local || tc.peer == "" && len(peers) != 0 || tc.peer != "" && (len(peers) != 1 || peers[0] != tc.peer) {
				t.Fatalf("got local=%t peers=%v, want local=%t peer=%q", local, peers, tc.local, tc.peer)
			}
		})
	}
}

// A question's notification carries the whole question: its title is one short line.
func TestQuestionAlertShowsTheQuestion(t *testing.T) {
	state := t.TempDir()
	long := "Should I read the failed log once " + strings.Repeat("and then fix it ", 8) + "or wait?"
	chatAlert(state, agentchat.Attention{Info: agentchat.Info{ID: "c1", Operator: "phone", OperatorAt: 1, ProviderName: "Codex"}, Waiting: true,
		Request: agentchat.RequestQuestion, RequestID: "ask-1", Title: "Logs", Questions: []agentchat.Question{{ID: "q1", Header: "Logs", Question: long}}})
	entries, err := os.ReadDir(alerts.OutboxDir(state))
	if err != nil || len(entries) != 1 {
		t.Fatalf("not queued: %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(alerts.OutboxDir(state), entries[0].Name()))
	var a alerts.Alert
	if err := json.Unmarshal(raw, &a); err != nil || a.Title != "Codex asks: Logs" || a.Body != long {
		t.Fatalf("%q %q %v", a.Title, a.Body, err)
	}
}

// A credential PIN prompt reaches every device subscribed to the chat, even while Covey is open here.
func TestSecretPromptReachesAllSubscribedDevices(t *testing.T) {
	var chimes int
	prev := watchedChatChime
	watchedChatChime = func(string) { chimes++ }
	defer func() { watchedChatChime = prev }()
	state := t.TempDir()
	chatAlert(state, agentchat.Attention{
		Info: agentchat.Info{
			ID: "c1", ProviderName: "Antigravity",
			AlertsSet: true, AlertsTo: []string{agentchat.SelfDevice, "poco", "vivo"},
		},
		Waiting: true, Request: "secret", Title: "Needs a credential",
		Body: "Enter your PIN so it can read rok/key", Watched: true, Here: true,
	})
	if chimes != 1 {
		t.Fatalf("local watched chime: got %d, want 1", chimes)
	}
	entries, err := os.ReadDir(alerts.OutboxDir(state))
	if err != nil || len(entries) != 1 {
		t.Fatalf("PIN prompt not queued to subscribed devices: %v (%d)", err, len(entries))
	}
	raw, err := os.ReadFile(filepath.Join(alerts.OutboxDir(state), entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	var a alerts.Alert
	if err := json.Unmarshal(raw, &a); err != nil || !a.OnlyTo || len(a.To) != 2 || a.To[0] != "poco" || a.To[1] != "vivo" {
		t.Fatalf("wrong subscribed PIN targets: %+v %v", a, err)
	}
}
