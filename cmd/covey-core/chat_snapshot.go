//go:build !slim || agents || mcp

// The chat socket's snapshot: the last overview, usage limits and tool updates each device answered, kept in memory and in STATE/cache/chat-snapshot.json, so the app shows chats and limits the moment it opens and refreshes them behind.
package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"covey/internal/agentchat"
	"covey/internal/agentwatch"
	"covey/internal/alerts"
)

// SnapshotPath is the socket path that answers with every remembered reply at once.
const snapshotPath = agentchat.Prefix + "/snapshot"

// snapshotMaxBody bounds one remembered reply; larger ones are not kept.
const snapshotMaxBody = 2 << 20

// snapshotEntry is one remembered reply: when it was read and its JSON.
type snapshotEntry struct {
	At   int64           `json:"at"`
	Body json.RawMessage `json:"body"`
}

// chatSnapshot remembers the last successful reply to the reads the app opens with.
type chatSnapshot struct {
	state string
	mu    sync.Mutex
	m     map[string]snapshotEntry
	dirty bool
	timer *time.Timer
	now   func() time.Time
}

func newChatSnapshot(state string) *chatSnapshot {
	c := &chatSnapshot{state: state, m: map[string]snapshotEntry{}, now: time.Now}
	if raw, err := os.ReadFile(c.path()); err == nil {
		_ = json.Unmarshal(raw, &c.m)
	}
	return c
}

func (c *chatSnapshot) path() string { return filepath.Join(c.state, "cache", "chat-snapshot.json") }

// snapshotKey names a read: the device ("" for this one), the API path and the query that
// changes the answer. Presence, refresh and long-poll arguments do not.
func snapshotKey(host string, u *url.URL) (string, bool) {
	path := strings.TrimSuffix(u.Path, "/")
	switch path {
	case agentchat.Prefix, agentchat.Prefix + "/quota", agentchat.Prefix + "/updates":
	default:
		return "", false
	}
	q := u.Query()
	for _, k := range []string{"active", "refresh", "since", "wait"} {
		q.Del(k)
	}
	key := host + "|" + strings.TrimPrefix(path, agentchat.Prefix)
	if enc := q.Encode(); enc != "" {
		key += "?" + enc
	}
	return key, true
}

// wrap serves the snapshot and remembers the successful GETs of the reads it keeps, for this
// device (host "") and for paired devices through the proxy.
func (c *chatSnapshot) wrap(host string, next func(http.ResponseWriter, *http.Request)) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		key, ok := snapshotKey(host, r.URL)
		if r.Method != http.MethodGet || !ok {
			next(w, r)
			return
		}
		rec := &teeWriter{ResponseWriter: w}
		next(rec, r)
		if rec.status == http.StatusOK && !rec.over && json.Valid(rec.buf.Bytes()) {
			c.put(key, rec.buf.Bytes())
		}
	}
}

func (c *chatSnapshot) put(key string, body []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.m[key]; ok && bytes.Equal(old.Body, body) {
		old.At = c.now().UnixMilli()
		c.m[key] = old
		return
	}
	c.m[key] = snapshotEntry{At: c.now().UnixMilli(), Body: append(json.RawMessage(nil), body...)}
	c.dirty = true
	if c.timer == nil {
		// Writes are batched: the app reads several devices at once.
		c.timer = time.AfterFunc(2*time.Second, c.save)
	}
}

func (c *chatSnapshot) save() {
	c.mu.Lock()
	c.timer = nil
	if !c.dirty {
		c.mu.Unlock()
		return
	}
	c.dirty = false
	b, err := json.Marshal(c.m)
	c.mu.Unlock()
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(c.path()), 0o700)
	_ = alerts.WritePrivate(c.path(), b)
}

// forget drops what is remembered about devices that are no longer paired.
func (c *chatSnapshot) forget(paired func(string) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.m {
		host, _, _ := strings.Cut(k, "|")
		if host != "" && !paired(host) {
			delete(c.m, k)
			c.dirty = true
		}
	}
}

// serve answers GET /v1/chat/snapshot: every remembered reply by key, with this device's
// subscriptions and the devices it started chats on, which decide which chats the app lists.
func (c *chatSnapshot) serve(w http.ResponseWriter, paired func(string) bool) {
	c.forget(paired)
	c.mu.Lock()
	entries := make(map[string]snapshotEntry, len(c.m))
	for k, v := range c.m {
		entries[k] = v
	}
	c.mu.Unlock()
	following := []map[string]any{}
	for id, sub := range agentwatch.Following(c.state) {
		if paired(id) {
			following = append(following, map[string]any{"peer": id, "state": sub.State})
		}
	}
	sort.Slice(following, func(i, j int) bool { return following[i]["peer"].(string) < following[j]["peer"].(string) })
	started := []map[string]any{}
	for id, at := range agentwatch.Started(c.state) {
		if paired(id) {
			started = append(started, map[string]any{"peer": id, "at": at})
		}
	}
	sort.Slice(started, func(i, j int) bool { return started[i]["peer"].(string) < started[j]["peer"].(string) })
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"entries": entries, "following": following, "started": started, "now": c.now().UnixMilli(),
	})
}

// teeWriter copies a reply (up to snapshotMaxBody) while it goes to the app.
type teeWriter struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
	over   bool
}

func (t *teeWriter) WriteHeader(code int) {
	if t.status == 0 {
		t.status = code
	}
	t.ResponseWriter.WriteHeader(code)
}

func (t *teeWriter) Write(b []byte) (int, error) {
	if t.status == 0 {
		t.status = http.StatusOK
	}
	if !t.over {
		if t.buf.Len()+len(b) > snapshotMaxBody {
			t.over = true
			t.buf.Reset()
		} else {
			t.buf.Write(b)
		}
	}
	return t.ResponseWriter.Write(b)
}

func (t *teeWriter) Flush() {
	if f, ok := t.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
