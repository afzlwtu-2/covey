// Checks the feedback list: numbers, repeats, done and delete, several writers, and that older files still read.
package feedback

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestFeedback(t *testing.T) {
	s := Store{State: t.TempDir()}
	if l, err := s.List(); err != nil || len(l.Reports) != 0 || !l.ReportingEnabled {
		t.Fatal(l, err)
	}
	for _, bad := range []Report{{Kind: "x", Title: "a", Detail: "b"}, {Kind: "bug", Detail: "b"}, {Kind: "bug", Title: strings.Repeat("a", 161), Detail: "b"}} {
		if _, err := s.Add(bad); !errors.Is(err, ErrInvalid) {
			t.Fatal(bad, err)
		}
	}
	// 160 characters are 320 bytes here.
	first, err := s.Add(Report{Kind: "bug", Title: strings.Repeat("ہ", 160), Detail: " b ", ID: 99, Done: true})
	if err != nil || first.ID != 1 || first.Done || first.Detail != "b" || first.Created == 0 {
		t.Fatal(first, err)
	}
	// The app, the agent and a terminal write at the same time; the same report counts once.
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if _, err := (Store{State: s.State}).Add(Report{Kind: "improvement", Title: string(rune('a' + i%10)), Detail: "d"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	l, err := s.List()
	if err != nil || len(l.Reports) != 11 || l.Reports[10].ID != 1 {
		t.Fatal(l, err)
	}
	seen := map[int]bool{}
	for _, r := range l.Reports {
		seen[r.ID] = true
	}
	if len(seen) != 11 {
		t.Fatal("numbers used twice", seen)
	}
	yes, no, note := true, false, "fixed"
	if l, err = s.Change(1, Update{Done: &yes, Resolution: &note}); err != nil || !l.Reports[10].Done || l.Reports[10].Resolution != note || l.Reports[10].DoneAt == 0 {
		t.Fatal(l, err)
	}
	if l, err = s.Change(1, Update{Done: &no}); err != nil || l.Reports[10].Done || l.Reports[10].Resolution != "" {
		t.Fatal(l, err)
	}
	if l, err = s.Change(1, Update{Remove: true}); err != nil || len(l.Reports) != 10 {
		t.Fatal(l, err)
	}
	if _, err = s.Change(1, Update{Done: &yes}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestReportsWithoutNumbers(t *testing.T) {
	s := Store{State: t.TempDir()}
	path := filepath.Join(s.State, "agentchat", "feedback.json")
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, []byte(`[{"kind":"bug","title":"new","detail":"x"},{"kind":"bug","title":"old","detail":"x"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if l, err := s.List(); err != nil || l.Reports[0].ID != 2 || l.Reports[1].ID != 1 {
		t.Fatal(l, err)
	}
}
