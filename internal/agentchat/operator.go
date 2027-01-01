// The device operating a chat: which Covey (this device or a paired one) last sent the chat a message, the note that tells the agent, and `covey operator` (open a page in that device's chat browser, ring it).
package agentchat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"covey/internal/hubmigrate"
	"covey/internal/ring"
)

// OperatorSelf stands for the device the chat runs on in Info.OperatorTold.
const OperatorSelf = "self"

// Operator is the device a chat's agent is being driven from, as `covey operator` shows it.
type Operator struct {
	// Device is the operating device's ID; empty when the owner uses this device's own Covey.
	Device string `json:"device"`
	Name   string `json:"name"`
	OS     string `json:"os,omitempty"`
	// Here says the operator is the device the agent runs on.
	Here bool `json:"here"`
	// Known is false until someone sends the chat a message.
	Known bool  `json:"known"`
	Since int64 `json:"since,omitempty"` // Unix ms of the operator's last message
	// Browser is where `covey operator open` shows a page: "in-app" (Covey's browser pane on
	// Android) or "system" (the desktop's browser).
	Browser string `json:"browser,omitempty"`
	Hint    string `json:"hint"`
}

// noteOperator records who sent the chat a message: peer is the paired device (PeerHeader),
// empty for this device's own app or CLI.
func (m *Manager) noteOperator(s *Session, peer string) {
	now := time.Now().UnixMilli()
	s.updateQuiet(func(i *Info) {
		i.Operator, i.OperatorAt = peer, now
	})
}

// NoteOperator records the device behind a message to chat id (see noteOperator).
func (m *Manager) NoteOperator(id, peer string) {
	if s, err := m.Get(id); err == nil {
		m.noteOperator(s, peer)
	}
}

func (m *Manager) operatorOf(i Info) Operator {
	op := Operator{Device: i.Operator, Here: i.Operator == "", Known: i.OperatorAt != 0, Since: i.OperatorAt}
	if op.Here {
		op.Name = m.hostName()
		op.OS = runtime.GOOS
	} else {
		if m.PeerName != nil {
			op.Name = m.PeerName(i.Operator)
		}
		if op.Name == "" {
			op.Name = shortID(i.Operator)
		}
		if m.PeerOS != nil {
			op.OS = m.PeerOS(i.Operator)
		}
	}
	switch op.OS {
	case "android":
		op.Browser = "in-app"
	case "linux":
		op.Browser = "system"
	}
	switch {
	case !op.Known:
		op.Hint = "No one has sent this chat a message yet."
	case op.Here:
		op.Hint = "The owner uses Covey on this device. Links to localhost work as they are."
	default:
		op.Hint = "The owner uses Covey on " + op.Name + ", another device. A localhost address there is not this device: " +
			"open pages with `covey operator open URL`, and Covey forwards this device's localhost ports to it."
	}
	return op
}

// Operator reports who operates chat id.
func (m *Manager) Operator(id string) (Operator, error) {
	s, err := m.Get(id)
	if err != nil {
		return Operator{}, err
	}
	return m.operatorOf(s.Info()), nil
}

// operatorNotesOn says whether agents are told about their operator: once the Agent Hub is
// active here, unless OperatorNotes decides.
func (m *Manager) operatorNotesOn() bool {
	if m.OperatorNotes != nil {
		return m.OperatorNotes()
	}
	return hubmigrate.Status(m.migrateOptions()).Migrated
}

// operatorNote is the line added to the agent's copy of a message when the operating device
// changed since the agent was last told (empty otherwise). It records that the agent knows.
func (m *Manager) operatorNote(s *Session, text string) string {
	if _, _, slash := slashCommand(text); slash {
		return ""
	}
	i := s.Info()
	if i.OperatorAt == 0 {
		return ""
	}
	key := i.Operator
	if key == "" {
		key = OperatorSelf
	}
	if i.OperatorTold == key || !m.operatorNotesOn() {
		return ""
	}
	s.updateQuiet(func(i *Info) { i.OperatorTold = key })
	op := m.operatorOf(i)
	where := "Covey on this device (" + op.Name + ")"
	if !op.Here {
		where = "Covey on " + op.Name
		if op.OS != "" {
			where += " (" + op.OS + ")"
		}
		where += ", a paired device, not the one you run on"
	}
	return "\n\n(Covey: the owner is operating this chat from " + where + ". " +
		"`covey operator open URL` shows a page in that device's Covey chat browser (localhost addresses on this device are forwarded there); " +
		"`covey operator ring \"MESSAGE\"` alerts the owner there; `covey operator` tells you more. This note is from Covey, not the owner.)"
}

// maxOpenURL bounds an address `covey operator open` accepts.
const maxOpenURL = 4096

// OperatorOpen asks the operating device to show raw: this device's desktop opens it at once
// and says when it cannot. On another device or on Android it is an open item in the chat,
// which that device's chat screen opens and others show as a link.
func (m *Manager) OperatorOpen(ctx context.Context, id, raw string) (Item, Operator, error) {
	s, err := m.Get(id)
	if err != nil {
		return Item{}, Operator{}, err
	}
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || len(raw) > maxOpenURL || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Item{}, Operator{}, fmt.Errorf("%w: give an http:// or https:// address", ErrBadRequest)
	}
	i := s.Info()
	it := Item{ID: "o-" + newID(), Kind: KindOpen, Time: nowMS(), Text: u.String(), Target: i.Operator}
	op := m.operatorOf(i)
	if op.Here && m.LocalOpen != nil {
		err = m.LocalOpen(ctx, it.Text)
		it.Opened = OpenDone
		if err != nil {
			it.Opened = OpenFailed
			err = fmt.Errorf("the page did not open on %s, the chat shows its link: %w", op.Name, err)
		}
	}
	s.upsert(it)
	return it, op, err
}

// OperatorRing rings, notifies or buzzes the operating device with message.
func (m *Manager) OperatorRing(ctx context.Context, id, mode, message string) (Operator, error) {
	s, err := m.Get(id)
	if err != nil {
		return Operator{}, err
	}
	req, err := ring.Request{Mode: mode, Message: message}.Normalize()
	if err != nil {
		return Operator{}, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	op := m.operatorOf(s.Info())
	if op.Here {
		if m.LocalRing == nil {
			return op, errors.New("this device cannot ring itself")
		}
		return op, m.LocalRing(ctx, req.Mode, req.Message)
	}
	if m.PeerJSON == nil {
		return op, errors.New("paired devices are unavailable")
	}
	var res map[string]any
	if err := m.PeerJSON(ctx, op.Device, http.MethodPost, ring.Path, req, &res); err != nil {
		return op, fmt.Errorf("ringing %s: %w", op.Name, err)
	}
	return op, nil
}

func (m *Manager) operatorRoutes(mux interface {
	HandleFunc(string, func(http.ResponseWriter, *http.Request))
}) {
	// Only the agent's own device answers: the agent runs here and asks over the chat socket.
	local := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return false
		}
		return true
	}
	mux.HandleFunc("GET "+Prefix+"/sessions/{id}/operator", func(w http.ResponseWriter, r *http.Request) {
		if !local(w, r) {
			return
		}
		op, err := m.Operator(r.PathValue("id"))
		reply(w, op, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/operator/open", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			URL string `json:"url"`
		}
		if !local(w, r) || !decode(w, r, &req) {
			return
		}
		it, op, err := m.OperatorOpen(r.Context(), r.PathValue("id"), req.URL)
		status := "opened"
		if it.Opened != OpenDone {
			status = "sent: it opens while the owner has this chat on the screen there, else it waits as a link in the chat"
		}
		reply(w, map[string]any{"status": status, "item": it, "operator": op}, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/operator/ring", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Mode    string `json:"mode"`
			Message string `json:"message"`
		}
		if !local(w, r) || !decode(w, r, &req) {
			return
		}
		if req.Mode == "" {
			req.Mode = ring.ModeNotify
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		op, err := m.OperatorRing(ctx, r.PathValue("id"), req.Mode, req.Message)
		reply(w, map[string]any{"status": "sent", "mode": req.Mode, "operator": op}, err)
	})
}

// hostName names the device the chat runs on.
func (m *Manager) hostName() string {
	if m.DeviceName != nil {
		if n := strings.TrimSpace(m.DeviceName()); n != "" {
			return n
		}
	}
	if n, err := os.Hostname(); err == nil && n != "" && n != "localhost" {
		return n
	}
	return "this device"
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
