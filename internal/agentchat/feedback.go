// Stores the Covey development feedback agents report from any project on this device.
package agentchat

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"covey/internal/devmode"
)

const maxFeedbackReports = 500

// FeedbackReport describes a Covey bug, workflow hurdle, or improvement.
type FeedbackReport struct {
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Detail  string `json:"detail"`
	Project string `json:"project,omitempty"`
	Created int64  `json:"created"`
}

// FeedbackList is the latest reports first and the current reporting availability.
type FeedbackList struct {
	ReportingEnabled bool             `json:"reporting_enabled"`
	Reports          []FeedbackReport `json:"reports"`
}

func (m *Manager) feedback(report *FeedbackReport) (FeedbackList, error) {
	m.feedbackMu.Lock()
	defer m.feedbackMu.Unlock()
	list := FeedbackList{ReportingEnabled: devmode.Enabled(m.State), Reports: []FeedbackReport{}}
	if report != nil && !list.ReportingEnabled {
		return list, fmt.Errorf("%w: turn on Developer Mode to report Covey feedback", ErrBadRequest)
	}
	path := filepath.Join(m.State, "agentchat", "feedback.json")
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(raw, &list.Reports); err != nil {
			return list, err
		}
	case !errors.Is(err, os.ErrNotExist):
		return list, err
	}
	if report == nil {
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
	if slices.ContainsFunc(list.Reports, func(r FeedbackReport) bool {
		return r.Kind == report.Kind && r.Project == report.Project && r.Title == report.Title && r.Detail == report.Detail
	}) {
		return list, nil
	}
	report.Created = nowMS()
	list.Reports = append([]FeedbackReport{*report}, list.Reports...)
	list.Reports = list.Reports[:min(len(list.Reports), maxFeedbackReports)]
	raw, err = json.Marshal(list.Reports)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o700)
	}
	if err == nil {
		err = writeAtomic(path, raw)
	}
	return list, err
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
			reply(w, map[string]bool{"saved": true}, err)
		}
	})
}
