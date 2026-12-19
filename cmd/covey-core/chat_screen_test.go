// Tests the terminal chat screen end to end against a fake chat API on a unix socket: it opens another device's chat through /peer/<id>/, sends a message, streams the reply's deltas, shows a permission request in the dock, answers it, and goes back.
package main

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"covey/internal/agentchat"
)

// fakeChat serves one chat's events from a log, as the agent does: a reset at first, then
// what changed after the client's sequence number, waking long polls on news.
type fakeChat struct {
	mu      sync.Mutex
	log     []agentchat.Events
	items   []agentchat.Item
	info    agentchat.Info
	changed chan struct{}
	paths   []string
	prompts []string
	answers []agentchat.Answer
}

func (f *fakeChat) push(ev agentchat.Events) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ev.Seq = int64(len(f.log) + 1)
	if ev.Info != nil {
		f.info = *ev.Info
	}
	for _, it := range ev.Items {
		found := false
		for i := range f.items {
			if f.items[i].ID == it.ID {
				f.items[i], found = it, true
			}
		}
		if !found {
			f.items = append(f.items, it)
		}
	}
	for _, d := range ev.Deltas {
		for i := range f.items {
			if f.items[i].ID == d.ID {
				f.items[i].Text += d.Text
			}
		}
	}
	f.log = append(f.log, ev)
	close(f.changed)
	f.changed = make(chan struct{})
}

func (f *fakeChat) events(after int64) agentchat.Events {
	f.mu.Lock()
	defer f.mu.Unlock()
	seq := int64(len(f.log))
	if after <= 0 {
		info := f.info
		return agentchat.Events{Seq: seq, Reset: true, Info: &info, Items: append([]agentchat.Item(nil), f.items...)}
	}
	out := agentchat.Events{Seq: seq}
	for _, ev := range f.log[min(after, seq):] {
		if ev.Info != nil {
			out.Info = ev.Info
		}
		out.Items = append(out.Items, ev.Items...)
		out.Deltas = append(out.Deltas, ev.Deltas...)
	}
	return out
}

func (f *fakeChat) handler(t *testing.T) http.Handler {
	base := "/peer/phone1" + agentchat.Prefix
	reply := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.paths = append(f.paths, r.Method+" "+r.URL.RequestURI())
		f.mu.Unlock()
		if !strings.HasPrefix(r.URL.Path, base) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch path := strings.TrimPrefix(r.URL.Path, base); {
		case path == "/mode":
			reply(w, map[string]string{"mode": agentchat.ModeAttended})
		case path == "/sessions/c1/events":
			after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
			wait, _ := strconv.Atoi(r.URL.Query().Get("wait"))
			f.mu.Lock()
			ch, seq := f.changed, int64(len(f.log))
			f.mu.Unlock()
			if after > 0 && after >= seq && wait > 0 {
				select {
				case <-ch:
					time.Sleep(20 * time.Millisecond) // a burst arrives together
				case <-time.After(time.Duration(wait) * time.Second):
				case <-r.Context().Done():
					return
				}
			}
			reply(w, f.events(after))
		case path == "/sessions/c1/items":
			reply(w, map[string]any{"items": []agentchat.Item{}, "more": false})
		case path == "/sessions/c1/read":
			reply(w, map[string]string{"status": "ok"})
		case path == "/sessions/c1/prompt":
			var req struct{ Text string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.mu.Lock()
			f.prompts = append(f.prompts, req.Text)
			f.mu.Unlock()
			reply(w, map[string]string{"status": "sent"})
			go f.turn(req.Text)
		case path == "/sessions/c1/answer":
			var a agentchat.Answer
			_ = json.NewDecoder(r.Body).Decode(&a)
			f.mu.Lock()
			f.answers = append(f.answers, a)
			info := f.info
			f.mu.Unlock()
			reply(w, map[string]string{"status": "answered"})
			info.Status = agentchat.StatusIdle
			f.push(agentchat.Events{Info: &info, Items: []agentchat.Item{
				{ID: "rq1", Kind: agentchat.KindRequest, Request: &agentchat.Request{Kind: agentchat.RequestPermission, Title: "Run go test", State: "answered", Answer: "Allow"}},
				{ID: "a2", Kind: agentchat.KindText, Text: "Done. **All tests pass.**"}}})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

// turn is the agent working on a message: it echoes it, streams a reply and asks to run a
// command.
func (f *fakeChat) turn(text string) {
	f.mu.Lock()
	info := f.info
	f.mu.Unlock()
	info.Status, info.TurnStarted, info.TurnTokens = agentchat.StatusWorking, time.Now().UnixMilli(), 1200
	f.push(agentchat.Events{Info: &info, Items: []agentchat.Item{{ID: "u2", Kind: agentchat.KindUser, Text: text}, {ID: "a1", Kind: agentchat.KindText, Text: "Sure", Streaming: true}}})
	time.Sleep(50 * time.Millisecond)
	f.push(agentchat.Events{Deltas: []agentchat.Delta{{ID: "a1", Text: ", working"}}})
	time.Sleep(50 * time.Millisecond)
	f.push(agentchat.Events{Deltas: []agentchat.Delta{{ID: "a1", Text: " on it."}}})
	time.Sleep(50 * time.Millisecond)
	info.Status = agentchat.StatusWaiting
	f.push(agentchat.Events{Info: &info, Items: []agentchat.Item{{ID: "rq1", Kind: agentchat.KindRequest, Request: &agentchat.Request{
		Kind: agentchat.RequestPermission, Title: "Run go test", Detail: "go test ./...", State: "open",
		Choices: []agentchat.Choice{{ID: "allow", Label: "Allow", Kind: "allow"}, {ID: "deny", Label: "Deny", Kind: "deny"}}}}}})
}

func TestChatScreenAgainstFakeAgent(t *testing.T) {
	state, err := os.MkdirTemp("/tmp", "covey-chat-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	t.Setenv("COVEY_CHAT_ID", "")
	t.Setenv("COVEY_SECRET_GRANT", "")
	f := &fakeChat{changed: make(chan struct{})}
	f.push(agentchat.Events{Info: &agentchat.Info{ID: "c1", Provider: "claude", Title: "Tests on the phone", Cwd: "/data/data/com.termux/files/home/covey",
		Status: agentchat.StatusIdle, Model: "sonnet", Mode: "bypassPermissions", Commands: []agentchat.Command{{Name: "compact"}}},
		Items: []agentchat.Item{{ID: "u1", Kind: agentchat.KindUser, Text: "Hello from before"}, {ID: "a0", Kind: agentchat.KindText, Text: "Hi."}}})
	ln, err := net.Listen("unix", chatSocket(state))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: f.handler(t)}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Close() })

	pr, pw := io.Pipe()
	defer pw.Close()
	shown := &syncBuffer{}
	ui := &aiUI{c: newChatClient(state, 30), in: bufio.NewReader(pr), out: shown, width: 40, height: 24, home: "/data/data/com.termux/files/home", color: true}
	sio := screenIO{enter: func() error { return nil }, leave: func() {}, size: func() (int, int) { return 40, 24 }}
	waitFor := func(mark int, want string) int {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			// Frames from mark on; the one that shows want is where the next wait starts.
			raw := shown.String()
			for at := mark; at < len(raw); {
				next := strings.Index(raw[at+1:], "\x1b[H")
				end := len(raw)
				if next >= 0 {
					end = at + 1 + next
				}
				if strings.Contains(stripANSI(raw[at:end]), want) {
					return at
				}
				at = end
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("the screen never showed %q:\n%s", want, lastFrame(shown.String()))
		return 0
	}
	keys := func(k string) {
		if _, err := pw.Write([]byte(k)); err != nil {
			t.Fatal(err)
		}
	}
	type result struct {
		run func() error
		err error
	}
	done := make(chan result, 1)
	go func() {
		run, err := ui.chatScreen(sio, chatOpen{device: "phone1", info: agentchat.Info{ID: "c1"}}, nil)
		done <- result{run, err}
	}()
	mark := waitFor(0, "Hello from before")
	waitFor(0, "YOLO")
	keys("Run the tests")
	keys("\r")
	mark = waitFor(mark, "Sure, working on it.")
	mark = waitFor(mark, "Run go test")
	mark = waitFor(mark, " 1 Allow")
	keys("1")
	mark = waitFor(mark, "All tests pass.")
	waitFor(mark, "↵ send")
	keys("\x1b") // idle: back
	select {
	case r := <-done:
		if r.run != nil || r.err != nil {
			t.Fatalf("leaving: run %v, err %v", r.run != nil, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Esc did not leave the chat")
	}
	for _, frame := range strings.Split(shown.String(), "\x1b[H") {
		for _, line := range strings.Split(frame, "\r\n") {
			if n := textWidth(stripANSI(line)); n > 40 {
				t.Errorf("line wider than 40 columns (%d): %q", n, stripANSI(line))
			}
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.prompts) != 1 || f.prompts[0] != "Run the tests" {
		t.Errorf("prompts %q", f.prompts)
	}
	if len(f.answers) != 1 || f.answers[0].Request != "rq1" || f.answers[0].Choice != "allow" {
		t.Errorf("answers %+v", f.answers)
	}
	polled := false
	for _, p := range f.paths {
		if strings.Contains(p, "/events?") && strings.Contains(p, "keep=60") && strings.Contains(p, "active=1") {
			polled = true
		}
	}
	if !polled {
		t.Errorf("no long poll for another device's chat with keep and active: %q", f.paths)
	}
}

// lastFrame is the last screen drawn, without its codes.
func lastFrame(s string) string {
	frames := strings.Split(s, "\x1b[H")
	return strings.ReplaceAll(stripANSI(frames[len(frames)-1]), "\r\n", "\n")
}

func TestChatScreenFollowsHandoff(t *testing.T) {
	state, err := os.MkdirTemp("/tmp", "covey-chat-handoff-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	t.Setenv("COVEY_CHAT_ID", "")
	t.Setenv("COVEY_SECRET_GRANT", "")
	f1 := &fakeChat{changed: make(chan struct{})}
	f1.push(agentchat.Events{
		Info:  &agentchat.Info{ID: "c1", Provider: "codex", Title: "Old chat", Cwd: "/home/u/proj", Status: agentchat.StatusIdle},
		Items: []agentchat.Item{{ID: "u1", Kind: agentchat.KindUser, Text: "Original message"}},
	})
	f2 := &fakeChat{changed: make(chan struct{})}
	f2.push(agentchat.Events{
		Info:  &agentchat.Info{ID: "c2", Provider: "agy", Title: "Continued chat", Cwd: "/home/u/proj", Status: agentchat.StatusIdle},
		Items: []agentchat.Item{{ID: "a2", Kind: agentchat.KindText, Text: "Continued on replacement agent."}},
	})
	serveEvents := func(w http.ResponseWriter, r *http.Request, fc *fakeChat) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		wait, _ := strconv.Atoi(r.URL.Query().Get("wait"))
		fc.mu.Lock()
		ch, seq := fc.changed, int64(len(fc.log))
		fc.mu.Unlock()
		if after > 0 && after >= seq && wait > 0 {
			select {
			case <-ch:
				time.Sleep(20 * time.Millisecond)
			case <-time.After(time.Duration(wait) * time.Second):
			case <-r.Context().Done():
				return
			}
		}
		_ = json.NewEncoder(w).Encode(fc.events(after))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, agentchat.Prefix)
		switch {
		case path == "/mode":
			_ = json.NewEncoder(w).Encode(map[string]string{"mode": "attended"})
		case path == "/sessions/c1/events":
			serveEvents(w, r, f1)
		case path == "/sessions/c2/events":
			serveEvents(w, r, f2)
		case strings.HasSuffix(path, "/read"):
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	ln, err := net.Listen("unix", chatSocket(state))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Close() })

	pr, pw := io.Pipe()
	defer pw.Close()
	shown := &syncBuffer{}
	ui := &aiUI{c: newChatClient(state, 30), in: bufio.NewReader(pr), out: shown, width: 60, height: 24, home: "/home/u", color: true}
	sio := screenIO{enter: func() error { return nil }, leave: func() {}, size: func() (int, int) { return 60, 24 }}
	waitFor := func(want string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(lastFrame(shown.String()), want) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("the screen never showed %q:\n%s", want, lastFrame(shown.String()))
	}
	done := make(chan error, 1)
	go func() {
		_, err := ui.chatScreen(sio, chatOpen{info: agentchat.Info{ID: "c1"}}, nil)
		done <- err
	}()
	waitFor("Original message")
	f1.push(agentchat.Events{Info: &agentchat.Info{ID: "c1", Provider: "codex", Title: "Old chat", Cwd: "/home/u/proj", Status: agentchat.StatusSleeping, Next: "c2"}})
	waitFor("Continued on replacement agent.")
	_, _ = pw.Write([]byte("\x1b"))
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("leaving: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Esc did not leave the chat")
	}
}
