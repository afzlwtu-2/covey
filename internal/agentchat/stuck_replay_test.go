// Replays real chat journals through the stuck check (read-only, only with COVEY_STUCK_REPLAY set to a sessions folder) to measure how often it fires.
package agentchat

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

func TestStuckReplayJournals(t *testing.T) {
	root := os.Getenv("COVEY_STUCK_REPLAY")
	if root == "" {
		t.Skip("set COVEY_STUCK_REPLAY to an agentchat/sessions folder")
	}
	old := stuckClock
	defer func() { stuckClock = old }()
	m := NewManager(t.TempDir(), nil)
	dirs, _ := filepath.Glob(filepath.Join(root, "*", "items.jsonl"))
	sort.Strings(dirs)
	var chats, fired, events, calls int
	for _, path := range dirs {
		var info Info
		b, err := os.ReadFile(filepath.Join(filepath.Dir(path), "info.json"))
		if err != nil || json.Unmarshal(b, &info) != nil {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		latest := map[string]Item{}
		var order []string
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			var it Item
			if json.Unmarshal(sc.Bytes(), &it) != nil || it.ID == "" {
				continue
			}
			if _, ok := latest[it.ID]; !ok {
				order = append(order, it.ID)
			}
			latest[it.ID] = it
		}
		f.Close()
		chats++
		s := newSession(m, Info{ID: info.ID, Provider: info.Provider, Model: info.Model, Effort: info.Effort, Title: info.Title})
		for _, id := range order {
			it := latest[id]
			if it.Kind != KindTool || it.Tool == nil || it.Parent != "" {
				continue
			}
			final := *it.Tool
			run := final
			run.Status, run.Output = "running", ""
			it.Tool = &run
			s.upsert(it)
			// The journal keeps when a call started, not when it ended: a result 1.5 s later.
			stuckClock = func() int64 { return it.Time + 1500 }
			s.modify(id, func(x *Item) { x.Tool = &final })
			calls++
		}
		if n := s.Info().StuckTimes; n > 0 {
			fired++
			events += n
		}
	}
	r := m.StuckReport()
	for _, e := range r.Recent {
		t.Logf("stuck: %s %s %s ×%d: %s", e.Chat, e.Provider+"/"+e.Model, e.Tool, e.Count, clipN(e.Error, 140))
	}
	for _, s := range r.Models {
		t.Logf("model %s/%s: calls %d failed %d stuck %d", s.Provider, s.Model, s.Calls, s.Failed, s.Stuck)
	}
	t.Logf("%d chats, %d top-level tool calls, %d chats stuck, %d stuck events", chats, calls, fired, events)
}
