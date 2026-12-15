// Tests for the `covey chat` command's request bodies.
package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChatCommandPostBody(t *testing.T) {
	state, err := os.MkdirTemp("/tmp", "covey-chat-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(state)
	ln, err := net.Listen("unix", filepath.Join(state, "chat.sock"))
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 4)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- r.Method + " " + r.URL.Path + " " + string(b)
		_, _ = w.Write([]byte("{}"))
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	for _, c := range []struct {
		args  []string
		stdin string
		want  string
	}{
		{[]string{"chat", "post", "/v1/chat/smoke", `{"provider":"qwen"}`}, "", `POST /v1/chat/smoke {"provider":"qwen"}`},
		{[]string{"chat", "post", "/v1/chat/smoke", "-"}, `{"provider":"agy"}`, `POST /v1/chat/smoke {"provider":"agy"}`},
		{[]string{"chat", "post", "/v1/chat/smoke"}, "", `POST /v1/chat/smoke {}`},
	} {
		if err := chatCommand(state, c.args, strings.NewReader(c.stdin)); err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		if g := <-got; g != c.want {
			t.Fatalf("%v: got %q, want %q", c.args, g, c.want)
		}
	}
	if err := chatCommand(state, []string{"chat", "post", "/v1/chat/smoke", "qwen"}, strings.NewReader("")); err == nil || !strings.Contains(err.Error(), "not valid JSON") {
		t.Fatalf("bad body accepted: %v", err)
	}
}

func TestRunChatSocketHandoffPreservesNewSocket(t *testing.T) {
	state, err := os.MkdirTemp("/tmp", "covey-sock-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(state)

	ctx1, cancel1 := context.WithCancel(context.Background())
	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		runChatSocket(ctx1, state, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"gen":1}`))
		}), nil, nil, nil, nil)
	}()

	// Wait for the first listener to bind chat.sock.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := net.DialTimeout("unix", chatSocket(state), 100*time.Millisecond); err == nil {
			_ = c.Close()
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Start the replacement listener BEFORE stopping the first one (simulates Android restart overlap).
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		runChatSocket(ctx2, state, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"gen":2}`))
		}), nil, nil, nil, nil)
	}()

	time.Sleep(200 * time.Millisecond)
	cancel1()
	<-done1

	// Give the replacement listener a moment to take over and verify it answers gen=2
	// (and that the stopping predecessor did not unlink the new chat.sock).
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", chatSocket(state))
		},
	}}
	var body string
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://covey/v1/chat/ping")
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			body = string(b)
			if strings.Contains(body, `"gen":2`) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(body, `"gen":2`) {
		t.Fatalf("expected replacement chat.sock to serve gen=2, got %q", body)
	}
	cancel2()
	<-done2
}
