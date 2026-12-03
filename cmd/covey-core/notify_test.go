package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"covey/internal/filesproviders"
	"covey/internal/server"
	"covey/internal/storage"
)

func TestT3TrackerAlertsFromRecordedStream(t *testing.T) {
	f, err := os.Open(filepath.Join("..", "..", "app", "test", "fixtures", "t3", "shell_stream.jsonl"))
	if err != nil {
		t.Skip("fixture missing:", err)
	}
	defer f.Close()
	tr := &t3Tracker{}
	var got []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		for _, n := range tr.apply(json.RawMessage(sc.Bytes())) {
			got = append(got, n.Kind+":"+n.Title)
		}
	}
	want := []string{"done:Codex finished", "approval:Codex wants to change files",
		"approval:Codex wants to run a command", "done:Codex finished"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("alerts\n got %q\nwant %q", got, want)
	}
	// A fresh snapshot (reconnect) only sets the baseline.
	if n := tr.apply(json.RawMessage(`{"kind":"snapshot","snapshot":{"threads":[{"id":"x","status":"running","pendingRuntimeRequest":{"id":"r1","kind":"command"}}]}}`)); len(n) != 0 {
		t.Fatalf("snapshot raised alerts: %v", n)
	}
}

func TestNotificationReachesPairedDevice(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ls, laptop, laptopDir := openTestDevice(t, "laptop")
	ps, phone, phoneDir := openTestDevice(t, "phone")
	for _, r := range []struct {
		s  *storage.Store
		id string
	}{{ls, phone.ID}, {ps, laptop.ID}} {
		if _, err := r.s.DB.Exec("INSERT INTO peers(id,name,status,expires) VALUES(?,?,?,0)", r.id, "fixture-"+r.id[:6], "paired"); err != nil {
			t.Fatal(err)
		}
	}
	on := true
	if err := saveNotifySettings(ctx, ps, notifySettings{Receive: &on}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(ps, phone, &filesproviders.Registry{})
	srv.Notify = deliverNotification(phoneDir, ps)
	go func() { _ = srv.Serve(ctx, ln) }()
	dial := func(ctx context.Context, peer string) (net.Conn, error) {
		raw, err := (&net.Dialer{}).DialContext(ctx, "tcp4", ln.Addr().String())
		if err != nil {
			return nil, err
		}
		c := tls.Client(raw, laptop.ClientTLS(peer))
		return c, c.HandshakeContext(ctx)
	}
	nt := &notifier{s: ls, dial: dial, stateDir: laptopDir}
	inbox := func() []server.Notification {
		entries, _ := os.ReadDir(notifyInbox(phoneDir))
		var out []server.Notification
		for _, e := range entries {
			b, _ := os.ReadFile(filepath.Join(notifyInbox(phoneDir), e.Name()))
			var n server.Notification
			if json.Unmarshal(b, &n) == nil {
				out = append(out, n)
			}
		}
		return out
	}

	// A bell followed at once by the specific alert: only the specific one is delivered.
	nt.submit(server.Notification{Kind: "bell", Source: "terminal", Title: "An agent needs attention"})
	claude, err := parseClaudeHook([]byte(`{"hook_event_name":"Notification","message":"Claude needs your permission to use Bash","cwd":"/home/u/covey"}`))
	if err != nil {
		t.Fatal(err)
	}
	nt.submit(claude)
	waitFor(t, "alert in the phone's inbox", 10*time.Second, func() bool { return len(inbox()) == 1 })
	time.Sleep(2 * bellHold)
	got := inbox()
	if len(got) != 1 || got[0].Title != "Claude needs your approval · covey" || got[0].Kind != "approval" ||
		got[0].FromID != laptop.ID || !strings.HasPrefix(got[0].From, "fixture-") {
		t.Fatalf("inbox: %+v", got)
	}
	// A lone bell is delivered after the hold.
	nt.submit(server.Notification{Kind: "bell", Source: "terminal", Title: "An agent needs attention"})
	waitFor(t, "lone bell", 10*time.Second, func() bool { return len(inbox()) == 2 })

	// The same finish reported by Codex's hook and by the T3 watcher arrives once.
	before := len(inbox())
	nt.submit(server.Notification{Source: "codex", Kind: "done", Title: "Codex finished · app", Body: "Done."})
	nt.submit(server.Notification{Source: "t3", Kind: "done", Title: "Codex finished", Body: "Fix the tests"})
	waitFor(t, "hook alert", 10*time.Second, func() bool { return len(inbox()) == before+1 })
	time.Sleep(time.Second)
	if len(inbox()) != before+1 {
		t.Fatalf("duplicate finish delivered: %d", len(inbox())-before)
	}

	// Receiving switched off: the phone refuses and nothing new appears.
	off := false
	if err := saveNotifySettings(ctx, ps, notifySettings{Receive: &off}); err != nil {
		t.Fatal(err)
	}
	codex, err := parseCodexEvent(`{"type":"agent-turn-complete","last-assistant-message":"All tests pass.","cwd":"/w/app"}`)
	if err != nil || codex.Title != "Codex finished · app" || codex.Body != "All tests pass." {
		t.Fatalf("codex event: %+v %v", codex, err)
	}
	if _, err := parseCodexEvent(`{"type":"agent-turn-complete","last-assistant-message":"{\"title\":\"Create File\",\"needsRefinement\":false}"}`); !errors.Is(err, errSilentEvent) {
		t.Fatalf("structured title-generation turn not ignored: %v", err)
	}
	nt.fanout(codex.Sanitize())
	if len(inbox()) != before+1 {
		t.Fatal("alert delivered while receiving is off")
	}
	raw, _ := os.ReadFile(filepath.Join(laptopDir, "notify", "last-sent.json"))
	if !strings.Contains(string(raw), "refused (HTTP 503)") {
		t.Fatalf("sender did not record the refusal: %s", raw)
	}
}

// The test binary must not be able to post to the real desktop (see TestMain).
func TestTestsCannotReachTheSessionBus(t *testing.T) {
	if _, err := dbus.ConnectSessionBus(); err == nil {
		t.Fatal("tests can reach the real session bus and would fill the desktop notification centre")
	}
}
