// The Covey feedback list for chats and paired devices (the list itself is internal/feedback): its routes and the mentions `feedback #N` that hand an agent the whole report.
package agentchat

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"covey/internal/feedback"
)

type (
	// FeedbackReport describes a Covey bug, workflow hurdle, or improvement.
	FeedbackReport = feedback.Report
	// FeedbackUpdate changes a report's done state/resolution or deletes it.
	FeedbackUpdate = feedback.Update
	// FeedbackList is the latest reports first.
	FeedbackList = feedback.List
)

func (m *Manager) feedbackStore() feedback.Store { return feedback.Store{State: m.State} }

// badFeedback makes a report that cannot be used the caller's error.
func badFeedback(err error) error {
	if errors.Is(err, feedback.ErrInvalid) {
		return fmt.Errorf("%w: %w", ErrBadRequest, err)
	}
	return err
}

// UpdateFeedback marks a feedback item done/reopened (with optional resolution note) or removes it.
func (m *Manager) UpdateFeedback(id int, upd FeedbackUpdate) (FeedbackList, error) {
	list, err := m.feedbackStore().Change(id, upd)
	return list, badFeedback(err)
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
	list, err := m.feedbackStore().List()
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
		list, err := m.feedbackStore().List()
		reply(w, list, err)
	})
	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		var report FeedbackReport
		if decode(w, r, &report) {
			report, err := m.feedbackStore().Add(report)
			reply(w, map[string]any{"saved": true, "report": report}, badFeedback(err))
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
