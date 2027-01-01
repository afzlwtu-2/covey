// `covey feedback`: the problems and ideas about Covey noted on this device, in every Covey without an add-on; the app's feedback screen uses it.
package main

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"covey/internal/feedback"
)

const feedbackUsage = `feedback                       the list (JSON), the latest first
feedback add bug|workflow|improvement TITLE < DETAILS
feedback done N [HOW IT WAS FIXED]
feedback reopen N
feedback delete N`

func feedbackCommand(state string, a []string, stdin io.Reader) error {
	store := feedback.Store{State: state}
	if len(a) == 0 || len(a) == 1 && a[0] == "list" {
		list, err := store.List()
		if err != nil {
			return err
		}
		return output(list)
	}
	if a[0] == "add" && len(a) >= 3 {
		detail, err := io.ReadAll(io.LimitReader(stdin, 64<<10))
		if err != nil {
			return err
		}
		title := strings.Join(a[2:], " ")
		r := feedback.Report{Kind: a[1], Title: title, Detail: string(detail)}
		if strings.TrimSpace(r.Detail) == "" {
			r.Detail = title
		}
		if r, err = store.Add(r); err != nil {
			return err
		}
		return output(r)
	}
	if len(a) < 2 {
		return errors.New(feedbackUsage)
	}
	id, err := strconv.Atoi(strings.TrimPrefix(a[1], "#"))
	if err != nil {
		return fmt.Errorf("%q is no feedback number\n%s", a[1], feedbackUsage)
	}
	done := a[0] == "done"
	upd := feedback.Update{Done: &done}
	switch {
	case done:
		if note := strings.Join(a[2:], " "); note != "" {
			upd.Resolution = &note
		}
	case a[0] == "reopen" && len(a) == 2:
	case a[0] == "delete" && len(a) == 2:
		upd = feedback.Update{Remove: true}
	default:
		return errors.New(feedbackUsage)
	}
	list, err := store.Change(id, upd)
	if err != nil {
		return err
	}
	return output(list)
}
