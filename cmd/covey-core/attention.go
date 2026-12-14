// The chats waiting for the owner on this desktop (STATE/alerts/attention.json): the agent adds a chat when its alert needs an answer and removes it when the chat was answered anywhere; the Linux tray shows the list and blinks while it is not empty.
package main

import (
	"covey/internal/fileutil"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// attentionEntry is one chat waiting for the owner.
type attentionEntry struct {
	Key   string `json:"key"`   // sending device|chat
	Title string `json:"title"` // the alert's title
	Page  string `json:"page"`  // the Covey page that opens it
	At    int64  `json:"at"`    // Unix ms
}

// attentionMaxAge drops entries whose chat never sent its "answered" alert.
const attentionMaxAge = 6 * time.Hour

var attentionMu sync.Mutex

func attentionPath(state string) string { return filepath.Join(state, "alerts", "attention.json") }

// attentionList returns the waiting chats, newest first.
func attentionList(state string) []attentionEntry {
	raw, err := os.ReadFile(attentionPath(state))
	if err != nil {
		return nil
	}
	var list []attentionEntry
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	cut := time.Now().Add(-attentionMaxAge).UnixMilli()
	out := list[:0]
	for _, e := range list {
		if e.At >= cut {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At > out[j].At })
	return out
}

func attentionChange(state string, fn func([]attentionEntry) []attentionEntry) error {
	attentionMu.Lock()
	defer attentionMu.Unlock()
	before := attentionList(state)
	after := fn(append([]attentionEntry(nil), before...))
	if len(after) == len(before) {
		same := true
		for i := range before {
			if before[i] != after[i] {
				same = false
				break
			}
		}
		if same {
			return nil
		}
	}
	path := attentionPath(state)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, _ := json.Marshal(after)
	return fileutil.WriteAtomic(path, raw, 0o600)
}

func attentionAdd(state, key string, e attentionEntry) error {
	e.Key = key
	return attentionChange(state, func(l []attentionEntry) []attentionEntry {
		out := []attentionEntry{e}
		for _, x := range l {
			if x.Key != key {
				out = append(out, x)
			}
		}
		if len(out) > 50 {
			out = out[:50]
		}
		return out
	})
}

func attentionRemove(state, key string) error {
	return attentionChange(state, func(l []attentionEntry) []attentionEntry {
		out := l[:0]
		for _, x := range l {
			if x.Key != key {
				out = append(out, x)
			}
		}
		return out
	})
}
