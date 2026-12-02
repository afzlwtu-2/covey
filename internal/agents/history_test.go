package agents

import (
	"encoding/json"
	"testing"
	"time"
)

// A long conversation opens with its last items; older ones arrive in pages that join up
// with it exactly.
func TestHistoryOpensWithTailAndPagesBackwards(t *testing.T) {
	h := newHarness(t, "")
	id := h.create("hello", "")
	h.waitSnap(id, "first turn", idle)
	for i := 0; i < 4; i++ {
		before := len(h.snapshot(id, 0).Items)
		h.do("POST", "/sessions/"+id+"/prompt", map[string]string{"text": "plain"})
		h.waitSnap(id, "next turn", func(s snap) bool { return idle(s) && len(s.Items) > before })
	}
	full := h.snapshot(id, 0)
	if len(full.Items) < 8 {
		t.Fatalf("only %d items", len(full.Items))
	}
	s := h.m.session(id)
	raw, sub := s.subscribe(0, 3)
	s.unsubscribe(sub)
	var tail struct {
		Items  []storedItemOut `json:"items"`
		Total  int             `json:"total"`
		Offset int             `json:"offset"`
	}
	if err := json.Unmarshal(raw, &tail); err != nil {
		t.Fatal(err)
	}
	if len(tail.Items) != 3 || tail.Total != len(full.Items) || tail.Offset != len(full.Items)-3 {
		t.Fatalf("tail: %d items, total %d, offset %d (of %d)", len(tail.Items), tail.Total, tail.Offset, len(full.Items))
	}
	if tail.Items[0].ID != full.Items[tail.Offset].ID {
		t.Fatal("the tail does not end the conversation")
	}
	// Walk back to the start two items at a time and rebuild the whole conversation.
	got := append([]storedItemOut(nil), tail.Items...)
	offset := tail.Offset
	for offset > 0 {
		code, page := h.do("GET", "/sessions/"+id+"/items?before="+itoa(offset)+"&limit=2", nil)
		if code != 200 {
			t.Fatalf("page: %d %v", code, page)
		}
		var items []storedItemOut
		b, _ := json.Marshal(page["items"])
		_ = json.Unmarshal(b, &items)
		next := int(page["offset"].(float64))
		if len(items) == 0 || len(items) > 2 || next != offset-len(items) {
			t.Fatalf("page at %d: %d items, offset %d", offset, len(items), next)
		}
		got = append(items, got...)
		offset = next
	}
	if len(got) != len(full.Items) {
		t.Fatalf("rebuilt %d of %d items", len(got), len(full.Items))
	}
	for i := range got {
		if got[i].ID != full.Items[i].ID {
			t.Fatalf("item %d differs", i)
		}
	}
	if code, _ := h.do("GET", "/sessions/"+id+"/items?before=x", nil); code != 400 {
		t.Fatalf("bad cursor: %d", code)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// A muted session raises no alerts, shows as muted in its summary, and stays muted after a restart.
func TestMutedSessionRaisesNoAlerts(t *testing.T) {
	state := t.TempDir()
	h := newHarness(t, state)
	id := h.create("hello", "")
	h.waitAlert("done")
	h.waitSnap(id, "first turn", idle)
	if code, _ := h.do("POST", "/sessions/"+id+"/mute", map[string]bool{"muted": true}); code != 200 {
		t.Fatal("mute")
	}
	if s := h.snapshot(id, 0); !s.Summary.Muted {
		t.Fatal("the summary does not say muted")
	}
	h.do("POST", "/sessions/"+id+"/prompt", map[string]string{"text": "plain"})
	h.waitSnap(id, "second turn", func(s snap) bool { return idle(s) && len(s.Items) > 3 })
	select {
	case a := <-h.alerts:
		t.Fatalf("a muted session alerted: %+v", a)
	case <-time.After(300 * time.Millisecond):
	}
	h.srv.Close()
	h.m.Close()
	h2 := newHarness(t, state)
	if s := h2.snapshot(id, 0); !s.Summary.Muted {
		t.Fatal("mute was lost on restart")
	}
	h2.do("POST", "/sessions/"+id+"/mute", map[string]bool{"muted": false})
	h2.do("POST", "/sessions/"+id+"/prompt", map[string]string{"text": "plain"})
	h2.waitAlert("done")
}

// Only agents the Agents tab has started or opened are tracked; a mute persists.
func TestTrackedAgents(t *testing.T) {
	state := t.TempDir()
	h := newHarness(t, state)
	if h.m.Registry().Allows("t3:thread-1") {
		t.Fatal("an agent nobody opened is allowed")
	}
	if code, _ := h.do("POST", "/tracked", map[string]any{"key": "t3:thread-1"}); code != 200 {
		t.Fatal("track")
	}
	if !h.m.Registry().Allows("t3:thread-1") {
		t.Fatal("an opened agent is not allowed")
	}
	h.do("POST", "/tracked", map[string]any{"key": "t3:thread-1", "muted": true})
	if h.m.Registry().Allows("t3:thread-1") {
		t.Fatal("a muted agent is allowed")
	}
	for _, bad := range []string{"", "nocolon", "t3:", ":x", "t3:has space"} {
		if code, _ := h.do("POST", "/tracked", map[string]any{"key": bad}); code != 400 {
			t.Fatalf("key %q accepted (%d)", bad, code)
		}
	}
	reg := OpenRegistry(state)
	if reg.Allows("t3:thread-1") || !reg.Snapshot()["t3:thread-1"].Muted {
		t.Fatalf("saved list: %+v", reg.Snapshot())
	}
}
