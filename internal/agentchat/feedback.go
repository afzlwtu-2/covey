// Stores the Covey development feedback agents report from any project on this device, with stable IDs, done/reopen state, deletion, and chat mention expansion (`feedback #N`).
package agentchat

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"covey/internal/devmode"
)

const maxFeedbackReports = 500

// FeedbackReport describes a Covey bug, workflow hurdle, or improvement.
type FeedbackReport struct {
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

// FeedbackUpdate changes a report's done state/resolution or deletes it.
type FeedbackUpdate struct {
	Done       *bool   `json:"done,omitempty"`
	Resolution *string `json:"resolution,omitempty"`
	Remove     bool    `json:"remove,omitempty"`
}

// FeedbackList is the latest reports first and the current reporting availability.
type FeedbackList struct {
	ReportingEnabled bool             `json:"reporting_enabled"`
	Reports          []FeedbackReport `json:"reports"`
}

func (m *Manager) feedbackPath() string {
	return filepath.Join(m.State, "agentchat", "feedback.json")
}

// loadFeedbackLocked reads feedback.json (kept as a JSON array for forward/backward compatibility)
// and assigns stable ascending IDs to any legacy reports that lack one.
func (m *Manager) loadFeedbackLocked() ([]FeedbackReport, bool, error) {
	if m.State == "" {
		return []FeedbackReport{}, false, nil
	}
	raw, err := os.ReadFile(m.feedbackPath())
	var reports []FeedbackReport
	switch {
	case err == nil:
		if err := json.Unmarshal(raw, &reports); err != nil {
			return nil, false, err
		}
	case errors.Is(err, os.ErrNotExist):
		return []FeedbackReport{}, false, nil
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

func (m *Manager) saveFeedbackLocked(reports []FeedbackReport) error {
	raw, err := json.Marshal(reports)
	if err != nil {
		return err
	}
	path := m.feedbackPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeAtomic(path, raw)
}

func (m *Manager) feedback(report *FeedbackReport) (FeedbackList, error) {
	m.feedbackMu.Lock()
	defer m.feedbackMu.Unlock()
	list := FeedbackList{ReportingEnabled: devmode.Enabled(m.State), Reports: []FeedbackReport{}}
	if report != nil && !list.ReportingEnabled {
		return list, fmt.Errorf("%w: turn on Developer Mode to report Covey feedback", ErrBadRequest)
	}
	reports, migrated, err := m.loadFeedbackLocked()
	if err != nil {
		return list, err
	}
	if report == nil {
		if migrated {
			_ = m.saveFeedbackLocked(reports)
		}
		list.Reports = reports
		return list, nil
	}
	report.Title = strings.TrimSpace(report.Title)
	report.Detail = strings.TrimSpace(report.Detail)
	report.Project = clipN(strings.TrimSpace(report.Project), 120)
	switch report.Kind {
	case "bug", "workflow", "improvement":
	default:
		return list, fmt.Errorf("%w: choose bug, workflow, or improvement", ErrBadRequest)
	}
	if report.Title == "" || len(report.Title) > 160 || report.Detail == "" || len(report.Detail) > 4000 {
		return list, fmt.Errorf("%w: give a title up to 160 bytes and details up to 4000 bytes", ErrBadRequest)
	}
	if idx := slices.IndexFunc(reports, func(r FeedbackReport) bool {
		return r.Kind == report.Kind && r.Project == report.Project && r.Title == report.Title && r.Detail == report.Detail
	}); idx >= 0 {
		*report = reports[idx]
		list.Reports = reports
		return list, nil
	}
	nextID := 1
	for _, r := range reports {
		if r.ID >= nextID {
			nextID = r.ID + 1
		}
	}
	report.ID = nextID
	report.Created = nowMS()
	reports = append([]FeedbackReport{*report}, reports...)
	reports = reports[:min(len(reports), maxFeedbackReports)]
	if err := m.saveFeedbackLocked(reports); err != nil {
		return list, err
	}
	list.Reports = reports
	return list, nil
}

// UpdateFeedback marks a feedback item done/reopened (with optional resolution note) or removes it.
func (m *Manager) UpdateFeedback(id int, upd FeedbackUpdate) (FeedbackList, error) {
	if id <= 0 {
		return FeedbackList{}, fmt.Errorf("%w: feedback id must be positive", ErrBadRequest)
	}
	m.feedbackMu.Lock()
	defer m.feedbackMu.Unlock()
	list := FeedbackList{ReportingEnabled: devmode.Enabled(m.State), Reports: []FeedbackReport{}}
	reports, _, err := m.loadFeedbackLocked()
	if err != nil {
		return list, err
	}
	idx := slices.IndexFunc(reports, func(r FeedbackReport) bool { return r.ID == id })
	if idx < 0 {
		return list, fmt.Errorf("%w: there is no feedback #%d", ErrBadRequest, id)
	}
	if upd.Remove {
		reports = slices.Delete(reports, idx, idx+1)
	} else {
		r := &reports[idx]
		if upd.Done != nil {
			r.Done = *upd.Done
			if r.Done {
				r.DoneAt = nowMS()
			} else {
				r.DoneAt = 0
				if upd.Resolution == nil {
					r.Resolution = ""
				}
			}
		}
		if upd.Resolution != nil {
			r.Resolution = clipN(strings.TrimSpace(*upd.Resolution), 400)
		}
	}
	if err := m.saveFeedbackLocked(reports); err != nil {
		return list, err
	}
	list.Reports = reports
	return list, nil
}

// mentionedFeedback finds "feedback #3" in an owner's chat message.
var mentionedFeedback = regexp.MustCompile(`(?i)\bfeedback\s+#(\d{1,6})\b`)

// feedbackNote expands any "feedback #N" references in text into the agent's copy of the
// message so opening a Covey chat and referencing a feedback bug delivers the full report.
func (m *Manager) feedbackNote(text string) string {
	hits := mentionedFeedback.FindAllStringSubmatch(text, 6)
	if len(hits) == 0 || m.State == "" {
		return ""
	}
	list, err := m.feedback(nil)
	if err != nil || len(list.Reports) == 0 {
		return ""
	}
	seen := map[int]bool{}
	var b strings.Builder
	for _, hit := range hits {
		id, _ := strconv.Atoi(hit[1])
		if id <= 0 || seen[id] {
			continue
		}
		idx := slices.IndexFunc(list.Reports, func(r FeedbackReport) bool { return r.ID == id })
		if idx < 0 {
			continue
		}
		seen[id] = true
		r := list.Reports[idx]
		state := "open"
		if r.Done {
			state = "done"
		}
		meta := []string{r.Kind}
		if r.Project != "" {
			meta = append(meta, "from "+r.Project)
		}
		meta = append(meta, state)
		fmt.Fprintf(&b, " Feedback #%d (%s): %q.", r.ID, strings.Join(meta, ", "), r.Title)
		if r.Detail != "" {
			fmt.Fprintf(&b, " Details: %s", clipN(r.Detail, 1500))
		}
		if r.Resolution != "" {
			fmt.Fprintf(&b, " Resolution: %s", clipN(r.Resolution, 400))
		}
		if !r.Done {
			fmt.Fprintf(&b, ` When fixed, mark it done with covey_feedback (action="done", id=%d, resolution="...").`, r.ID)
		}
	}
	return b.String()
}

func (m *Manager) feedbackRoutes(mux *http.ServeMux) {
	const path = Prefix + "/feedback"
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		list, err := m.feedback(nil)
		reply(w, list, err)
	})
	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		var report FeedbackReport
		if decode(w, r, &report) {
			_, err := m.feedback(&report)
			reply(w, map[string]any{"saved": true, "report": report}, err)
		}
	})
	mux.HandleFunc("POST "+path+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.Atoi(r.PathValue("id"))
		if err != nil || id <= 0 {
			fail(w, fmt.Errorf("%w: invalid feedback id", ErrBadRequest))
			return
		}
		var upd FeedbackUpdate
		if decode(w, r, &upd) {
			list, err := m.UpdateFeedback(id, upd)
			reply(w, list, err)
		}
	})
	mux.HandleFunc("DELETE "+path+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.Atoi(r.PathValue("id"))
		if err != nil || id <= 0 {
			fail(w, fmt.Errorf("%w: invalid feedback id", ErrBadRequest))
			return
		}
		list, err := m.UpdateFeedback(id, FeedbackUpdate{Remove: true})
		reply(w, list, err)
	})
}
