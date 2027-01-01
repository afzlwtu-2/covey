// Package feedback stores the Covey problems and ideas the owner or an agent wrote down on this device, with stable IDs and a done state. It is part of every Covey; the Agents add-on and the app use the same file.
package feedback

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"covey/internal/fileutil"
)

const maxReports = 500

// ErrInvalid is a report or number that cannot be used.
var ErrInvalid = errors.New("invalid feedback")

// Report describes a Covey bug, workflow hurdle, or improvement.
type Report struct {
	ID         int    `json:"id,omitempty"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Detail     string `json:"detail"`
	Project    string `json:"project,omitempty"`
	Created    int64  `json:"created"`
	Done       bool   `json:"done,omitempty"`
	DoneAt     int64  `json:"done_at,omitempty"`
	Resolution string `json:"resolution,omitempty"`
}

// Update changes a report's done state/resolution or deletes it.
type Update struct {
	Done       *bool   `json:"done,omitempty"`
	Resolution *string `json:"resolution,omitempty"`
	Remove     bool    `json:"remove,omitempty"`
}

// List is the latest reports first and the current reporting availability.
type List struct {
	ReportingEnabled bool     `json:"reporting_enabled"`
	Reports          []Report `json:"reports"`
}

// Store is the feedback of the Covey whose state folder is State.
type Store struct{ State string }

func (s Store) path() string { return filepath.Join(s.State, "agentchat", "feedback.json") }

// lock keeps the app, the agent and a terminal from overwriting each other's change.
func (s Store) lock() (func(), error) {
	if s.State == "" {
		return func() {}, nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path()), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(s.path()+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// load reads feedback.json (kept as a JSON array for forward/backward compatibility)
// and assigns stable ascending IDs to any legacy reports that lack one.
func (s Store) load() ([]Report, bool, error) {
	if s.State == "" {
		return []Report{}, false, nil
	}
	raw, err := os.ReadFile(s.path())
	var reports []Report
	switch {
	case err == nil:
		if err := json.Unmarshal(raw, &reports); err != nil {
			return nil, false, err
		}
	case errors.Is(err, os.ErrNotExist):
		return []Report{}, false, nil
	default:
		return nil, false, err
	}
	maxID := 0
	missing := false
	for _, r := range reports {
		if r.ID > maxID {
			maxID = r.ID
		}
		if r.ID <= 0 {
			missing = true
		}
	}
	if !missing {
		return reports, false, nil
	}
	// Assign oldest-first so existing items get stable #1, #2, … IDs.
	for i := len(reports) - 1; i >= 0; i-- {
		if reports[i].ID <= 0 {
			maxID++
			reports[i].ID = maxID
		}
	}
	return reports, true, nil
}

func (s Store) save(reports []Report) error {
	raw, err := json.Marshal(reports)
	if err != nil {
		return err
	}
	path := s.path()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return fileutil.WriteAtomic(path, raw, 0o600)
}

// List returns the reports, the latest first.
func (s Store) List() (List, error) {
	list := List{ReportingEnabled: true, Reports: []Report{}}
	unlock, err := s.lock()
	if err != nil {
		return list, err
	}
	defer unlock()
	reports, migrated, err := s.load()
	if err != nil {
		return list, err
	}
	if migrated {
		_ = s.save(reports)
	}
	list.Reports = reports
	return list, nil
}

// Add saves a report and returns it with its number. The same report again changes nothing.
func (s Store) Add(r Report) (Report, error) {
	r = Report{Kind: r.Kind, Title: strings.TrimSpace(r.Title), Detail: strings.TrimSpace(r.Detail), Project: clip(strings.TrimSpace(r.Project), 120)}
	switch r.Kind {
	case "bug", "workflow", "improvement":
	default:
		return r, fmt.Errorf("%w: choose bug, workflow, or improvement", ErrInvalid)
	}
	if r.Title == "" || utf8.RuneCountInString(r.Title) > 160 || r.Detail == "" || utf8.RuneCountInString(r.Detail) > 4000 {
		return r, fmt.Errorf("%w: give a title of up to 160 characters and details of up to 4000", ErrInvalid)
	}
	unlock, err := s.lock()
	if err != nil {
		return r, err
	}
	defer unlock()
	reports, _, err := s.load()
	if err != nil {
		return r, err
	}
	for _, old := range reports {
		if old.Kind == r.Kind && old.Project == r.Project && old.Title == r.Title && old.Detail == r.Detail {
			return old, nil
		}
		r.ID = max(r.ID, old.ID)
	}
	r.ID++
	r.Created = time.Now().UnixMilli()
	reports = append([]Report{r}, reports...)
	return r, s.save(reports[:min(len(reports), maxReports)])
}

// Change marks a report done or open again (with an optional note) or removes it.
func (s Store) Change(id int, upd Update) (List, error) {
	list := List{ReportingEnabled: true, Reports: []Report{}}
	unlock, err := s.lock()
	if err != nil {
		return list, err
	}
	defer unlock()
	reports, _, err := s.load()
	if err != nil {
		return list, err
	}
	idx := slices.IndexFunc(reports, func(r Report) bool { return r.ID == id })
	if id <= 0 || idx < 0 {
		return list, fmt.Errorf("%w: there is no feedback #%d", ErrInvalid, id)
	}
	if upd.Remove {
		reports = slices.Delete(reports, idx, idx+1)
	} else {
		r := &reports[idx]
		if upd.Done != nil {
			r.Done, r.DoneAt = *upd.Done, 0
			if r.Done {
				r.DoneAt = time.Now().UnixMilli()
			} else if upd.Resolution == nil {
				r.Resolution = ""
			}
		}
		if upd.Resolution != nil {
			r.Resolution = clip(strings.TrimSpace(*upd.Resolution), 400)
		}
	}
	if err := s.save(reports); err != nil {
		return list, err
	}
	list.Reports = reports
	return list, nil
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
