// Tests for the chat socket's snapshot: which reads it keeps, under which key, and what it forgets.
package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestSnapshotKeepsReadsAndServesThem(t *testing.T) {
	state := t.TempDir()
	c := newChatSnapshot(state)
	calls := 0
	api := func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch r.URL.Path {
		case "/v1/chat":
			_, _ = w.Write([]byte(`{"sessions":[{"id":"a"}]}`))
		case "/v1/chat/quota":
			_, _ = w.Write([]byte(`{"quotas":[],"seq":3}`))
		case "/v1/chat/sessions/a":
			_, _ = w.Write([]byte(`{"id":"a"}`))
		default:
			http.Error(w, `{"code":"boom"}`, http.StatusBadGateway)
		}
	}
	get := func(host, target string) {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		c.wrap(host, api)(httptest.NewRecorder(), r)
	}
	get("", "/v1/chat?active=1")
	get("peer1", "/v1/chat/quota?accounts=1&since=2&wait=60")
	get("", "/v1/chat/sessions/a")   // not a read the app opens with
	get("peer2", "/v1/chat/updates") // failed: not kept
	if calls != 4 {
		t.Fatalf("calls = %d", calls)
	}
	c.save()

	again := newChatSnapshot(state) // from disk
	rec := httptest.NewRecorder()
	again.serve(rec, func(id string) bool { return id == "peer1" })
	var got struct {
		Entries map[string]snapshotEntry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Entries) != 2 {
		t.Fatalf("entries = %v", got.Entries)
	}
	if string(got.Entries["|"].Body) != `{"sessions":[{"id":"a"}]}` {
		t.Fatalf("overview = %s", got.Entries["|"].Body)
	}
	if string(got.Entries["peer1|/quota?accounts=1"].Body) != `{"quotas":[],"seq":3}` || got.Entries["peer1|/quota?accounts=1"].At == 0 {
		t.Fatalf("quota = %+v", got.Entries["peer1|/quota?accounts=1"])
	}
}

func TestSnapshotForgetsUnpairedDevices(t *testing.T) {
	c := newChatSnapshot(t.TempDir())
	c.put("gone|", []byte(`{}`))
	c.put("|", []byte(`{}`))
	rec := httptest.NewRecorder()
	c.serve(rec, func(string) bool { return false })
	var got struct {
		Entries map[string]snapshotEntry `json:"entries"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if _, ok := got.Entries["gone|"]; ok || len(got.Entries) != 1 {
		t.Fatalf("entries = %v", got.Entries)
	}
}

func TestSnapshotKeyIgnoresPresenceAndPolling(t *testing.T) {
	a, _ := url.Parse("/v1/chat/quota?accounts=1&refresh=1&active=0")
	b, _ := url.Parse("/v1/chat/quota/?accounts=1&since=9&wait=60")
	ka, okA := snapshotKey("p", a)
	kb, okB := snapshotKey("p", b)
	if !okA || !okB || ka != kb {
		t.Fatalf("%q %v / %q %v", ka, okA, kb, okB)
	}
	if _, ok := snapshotKey("", &url.URL{Path: "/v1/chat/sessions"}); ok {
		t.Fatal("sessions list must not be kept")
	}
}
