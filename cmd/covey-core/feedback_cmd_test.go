// Checks `covey feedback` without any add-on or agent running.
package main

import (
	"strings"
	"testing"

	"covey/internal/feedback"
)

func TestFeedbackCommand(t *testing.T) {
	state := t.TempDir()
	if err := feedbackCommand(state, []string{"add", "bug", "Window", "is", "blank"}, strings.NewReader("")); err != nil {
		t.Fatal(err)
	}
	if err := feedbackCommand(state, []string{"done", "#1", "fixed in", "0.3.34"}, nil); err != nil {
		t.Fatal(err)
	}
	l, err := feedback.Store{State: state}.List()
	if err != nil || len(l.Reports) != 1 || l.Reports[0].Title != "Window is blank" || l.Reports[0].Detail != "Window is blank" || l.Reports[0].Resolution != "fixed in 0.3.34" {
		t.Fatal(l, err)
	}
	for _, bad := range [][]string{{"done"}, {"done", "x"}, {"delete", "9"}, {"nothing", "1"}, {"add", "bug"}} {
		if err := feedbackCommand(state, bad, strings.NewReader("")); err == nil {
			t.Error("accepted", bad)
		}
	}
}
