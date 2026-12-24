// Tests for the chat API served to paired devices: the grant (borrowing a seat included), and the body limits for long messages and attached files.
package server

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
)

func TestPeerChatTakesLongMessagesAndFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	open := func(name string) (*storage.Store, *auth.Identity) {
		t.Helper()
		store, err := storage.Open(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		id, err := auth.Load(store, name)
		if err != nil {
			t.Fatal(err)
		}
		return store, id
	}
	laptop, laptopID := open("laptop")
	phone, phoneID := open("phone")
	if err := phone.TrustOutbound(laptopID.ID, "laptop", "paired"); err != nil {
		t.Fatal(err)
	}
	if err := laptop.TrustOutbound(phoneID.ID, "phone", "paired"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	srv := New(laptop, laptopID, &filesproviders.Registry{})
	srv.Chat = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
			return
		}
		w.Header().Set("X-Covey-Version", "1")
		_, _ = io.WriteString(w, `{"bytes":`+itoa(n)+`}`)
	})
	go func() { _ = srv.Serve(ctx, listener) }()
	provider, err := direct.NewCIDR("lo", "127.0.0.1/8")
	if err != nil {
		t.Fatal(err)
	}
	c := client.New(phoneID, phone, provider, transport.Candidate{DeviceID: laptopID.ID, Endpoint: listener.Addr().String()})
	defer c.Close()

	var res map[string]int64
	long := map[string]string{"text": strings.Repeat("log line\n", 4000)} // about 36 KiB
	if err := c.PostJSON(ctx, chatPrefix+"/sessions/x/prompt", long, &res); err == nil || !strings.Contains(err.Error(), "ssh_approval_required") {
		t.Fatalf("without the grant: %v", err)
	}
	if _, err := laptop.SetAgentSSHAccess(ctx, phoneID.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := c.PostJSON(ctx, chatPrefix+"/sessions/x/prompt", long, &res); err != nil || res["bytes"] < 36000 {
		t.Fatalf("long message: %v %v", err, res)
	}
	file := bytes.Repeat([]byte{7}, 2<<20)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+listener.Addr().String()+chatPrefix+"/sessions/x/attachments?name=a.bin", bytes.NewReader(file))
	req.Header.Set("X-Covey-Version", "1")
	got, err := c.StreamHTTP.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(got.Body)
	_ = got.Body.Close()
	if got.StatusCode != http.StatusOK || string(body) != `{"bytes":`+itoa(int64(len(file)))+`}` {
		t.Fatalf("attachment: %d %s", got.StatusCode, body)
	}
	if chatBodyLimit(chatPrefix+"/sessions/x/attachments") <= chatMaxAttachment || chatBodyLimit(chatPrefix+"/sessions/x/prompt") != 1<<20 {
		t.Fatal("limits")
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// The Agent Hub has its own grant: off by default (even with the terminal allowed), names
// only lists, read opens files, manage changes; the level reaches the chat API.
func TestPeerHubGrantLevels(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	open := func(name string) (*storage.Store, *auth.Identity) {
		t.Helper()
		store, err := storage.Open(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		id, err := auth.Load(store, name)
		if err != nil {
			t.Fatal(err)
		}
		return store, id
	}
	laptop, laptopID := open("laptop")
	phone, phoneID := open("phone")
	if err := phone.TrustOutbound(laptopID.ID, "laptop", "paired"); err != nil {
		t.Fatal(err)
	}
	if err := laptop.TrustOutbound(phoneID.ID, "phone", "paired"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	srv := New(laptop, laptopID, &filesproviders.Registry{})
	srv.Chat = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Covey-Version", "1")
		_, _ = io.WriteString(w, `{"level":"`+r.Header.Get(chatHubHeader)+`"}`)
	})
	go func() { _ = srv.Serve(ctx, listener) }()
	provider, err := direct.NewCIDR("lo", "127.0.0.1/8")
	if err != nil {
		t.Fatal(err)
	}
	c := client.New(phoneID, phone, provider, transport.Candidate{DeviceID: laptopID.ID, Endpoint: listener.Addr().String()})
	defer c.Close()
	call := func(method, path string) (string, error) {
		req, _ := http.NewRequestWithContext(ctx, method, "https://"+listener.Addr().String()+path, strings.NewReader("{}"))
		req.Header.Set("X-Covey-Version", "1")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(chatHubHeader, "manage") // a peer cannot claim a level
		res, err := c.StreamHTTP.Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK {
			return string(b), io.ErrUnexpectedEOF
		}
		return string(b), nil
	}
	// The terminal grant does not open the hub, but it does allow entering a chat's credential PIN.
	if _, err := laptop.SetAgentSSHAccess(ctx, phoneID.ID, true); err != nil {
		t.Fatal(err)
	}
	if body, err := call(http.MethodGet, chatPrefix+"/hub"); err == nil || !strings.Contains(body, "hub_access_required") {
		t.Fatalf("hub without its grant: %s %v", body, err)
	}
	for _, tc := range [][2]string{
		{http.MethodGet, chatPrefix + "/sessions/credentials"},
		{http.MethodGet, chatPrefix + "/sessions/c1/credentials"},
		{http.MethodPost, chatPrefix + "/sessions/c1/credentials"},
		{http.MethodDelete, chatPrefix + "/sessions/c1/credentials"},
		{http.MethodPost, chatPrefix + "/hub/store/unlock"},
	} {
		if body, err := call(tc[0], tc[1]); err != nil {
			t.Fatalf("chat PIN route %s %s without Agent Hub grant: %s %v", tc[0], tc[1], body, err)
		}
	}
	if _, err := laptop.SetPeerAccess(ctx, phoneID.ID, []string{"ssh", "hub:names"}); err != nil {
		t.Fatal(err)
	}
	if body, err := call(http.MethodGet, chatPrefix+"/hub"); err != nil || body != `{"level":"names"}` {
		t.Fatalf("names: %s %v", body, err)
	}
	if body, err := call(http.MethodGet, chatPrefix+"/hub/file?path=x"); err == nil || !strings.Contains(body, "Agent Hub (read)") {
		t.Fatalf("file with names only: %s %v", body, err)
	}
	if _, err := laptop.SetPeerAccess(ctx, phoneID.ID, []string{"ssh", "hub:read"}); err != nil {
		t.Fatal(err)
	}
	if body, err := call(http.MethodGet, chatPrefix+"/hub/file?path=x"); err != nil || body != `{"level":"read"}` {
		t.Fatalf("read: %s %v", body, err)
	}
	if body, err := call(http.MethodDelete, chatPrefix+"/hub/secrets/item?name=x"); err == nil || !strings.Contains(body, "Agent Hub (manage)") {
		t.Fatalf("delete with read: %s %v", body, err)
	}
	if _, err := laptop.SetPeerAccess(ctx, phoneID.ID, []string{"hub:manage"}); err != nil {
		t.Fatal(err)
	}
	if body, err := call(http.MethodDelete, chatPrefix+"/hub/secrets/item?name=x"); err != nil || body != `{"level":"manage"}` {
		t.Fatalf("manage: %s %v", body, err)
	}
	// Manage includes read and names; chats still need the terminal.
	if lvl, _ := laptop.HubAccess(ctx, phoneID.ID); lvl != storage.HubManage {
		t.Fatalf("level %s", lvl)
	}
	if body, err := call(http.MethodGet, chatPrefix+"/sessions"); err == nil || !strings.Contains(body, "ssh_approval_required") {
		t.Fatalf("chats without the terminal: %s %v", body, err)
	}
}

// Borrowing a seat goes through the chat API, so it needs the same grant as running agents
// ("Terminal and commands"): a paired device without it never reaches the lender, and one
// with it arrives with its own device ID as the borrower.
func TestPeerBorrowNeedsAgentGrant(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	open := func(name string) (*storage.Store, *auth.Identity) {
		t.Helper()
		store, err := storage.Open(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		id, err := auth.Load(store, name)
		if err != nil {
			t.Fatal(err)
		}
		return store, id
	}
	laptop, laptopID := open("laptop")
	phone, phoneID := open("phone")
	if err := phone.TrustOutbound(laptopID.ID, "laptop", "paired"); err != nil {
		t.Fatal(err)
	}
	if err := laptop.TrustOutbound(phoneID.ID, "phone", "paired"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	srv := New(laptop, laptopID, &filesproviders.Registry{})
	reached := make(chan string, 4)
	srv.Chat = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached <- r.URL.Path + " " + r.Header.Get(chatPeerHeader)
		w.Header().Set("X-Covey-Version", "1")
		_, _ = io.WriteString(w, `{}`)
	})
	go func() { _ = srv.Serve(ctx, listener) }()
	provider, err := direct.NewCIDR("lo", "127.0.0.1/8")
	if err != nil {
		t.Fatal(err)
	}
	c := client.New(phoneID, phone, provider, transport.Candidate{DeviceID: laptopID.ID, Endpoint: listener.Addr().String()})
	defer c.Close()
	lend := chatPrefix + "/signins/claude/work/lend"
	var out map[string]any
	if err := c.PostJSON(ctx, lend, map[string]string{"action": "hold", "lease": "0123456789abcdef"}, &out); err == nil || !strings.Contains(err.Error(), "ssh_approval_required") {
		t.Fatalf("borrow without the grant: %v", err)
	}
	if err := c.JSON(ctx, chatPrefix+"/signins/lendable", nil, &out); err == nil || !strings.Contains(err.Error(), "ssh_approval_required") {
		t.Fatalf("offers without the grant: %v", err)
	}
	select {
	case got := <-reached:
		t.Fatalf("the lender was reached without the grant: %s", got)
	default:
	}
	if _, err := laptop.SetAgentSSHAccess(ctx, phoneID.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := c.PostJSON(ctx, lend, map[string]string{"action": "hold", "lease": "0123456789abcdef"}, &out); err != nil {
		t.Fatalf("borrow with the grant: %v", err)
	}
	if got := <-reached; got != lend+" "+phoneID.ID {
		t.Fatalf("the lender saw %q", got)
	}
}
