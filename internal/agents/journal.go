package agents

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
)

// Journal: append-only JSON lines under STATE/agents/sessions/<id>/journal.jsonl. Each line is
// an item version with its sequence number, or a bare {"seq":N} marker for a streaming version
// that was sent but not stored (so sequence numbers never go backwards after a restart).

const (
	maxJournalBytes = 32 << 20
	trimTargetBytes = 24 << 20
)

type journalRecord struct {
	Seq  int64       `json:"seq"`
	Item *storedItem `json:"item,omitempty"`
}

type journal struct {
	path string
	f    *os.File
	size int64
}

func openJournal(dir string) (*journal, error) {
	p := filepath.Join(dir, "journal.jsonl")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &journal{path: p, f: f, size: st.Size()}, nil
}

func (j *journal) write(rec journalRecord) {
	if j == nil || j.f == nil {
		return
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return
	}
	b = append(b, '\n')
	if n, err := j.f.Write(b); err == nil {
		j.size += int64(n)
	}
}

// rewrite replaces the journal with the current items (one record each) and a seq marker.
func (j *journal) rewrite(items []Item, seqs map[string]int64, seq int64) error {
	tmp := j.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	var size int64
	for i := range items {
		si := storedItem(items[i])
		b, _ := json.Marshal(journalRecord{Seq: seqs[items[i].ID], Item: &si})
		n, _ := w.Write(append(b, '\n'))
		size += int64(n)
	}
	b, _ := json.Marshal(journalRecord{Seq: seq})
	n, _ := w.Write(append(b, '\n'))
	size += int64(n)
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, j.path); err != nil {
		return err
	}
	if j.f != nil {
		j.f.Close()
	}
	j.f, err = os.OpenFile(j.path, os.O_WRONLY|os.O_APPEND, 0o600)
	j.size = size
	return err
}

func (j *journal) close() {
	if j != nil && j.f != nil {
		j.f.Close()
		j.f = nil
	}
}

// loadJournal returns the latest version of each item in first-seen order.
func loadJournal(dir string) (items []Item, seqs map[string]int64, maxSeq int64) {
	seqs = map[string]int64{}
	f, err := os.Open(filepath.Join(dir, "journal.jsonl"))
	if err != nil {
		return nil, seqs, 0
	}
	defer f.Close()
	index := map[string]int{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), maxJournalBytes)
	for sc.Scan() {
		var rec journalRecord
		if json.Unmarshal(sc.Bytes(), &rec) != nil {
			continue
		}
		maxSeq = max(maxSeq, rec.Seq)
		if rec.Item == nil || rec.Item.ID == "" {
			continue
		}
		it := Item(*rec.Item)
		if i, ok := index[it.ID]; ok {
			items[i] = it
		} else {
			index[it.ID] = len(items)
			items = append(items, it)
		}
		seqs[it.ID] = rec.Seq
	}
	return items, seqs, maxSeq
}

func writeJSONAtomic(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
