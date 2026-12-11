// Tests for the `covey chat` command's request bodies.
package main

import (
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
