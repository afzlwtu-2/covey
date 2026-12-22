// Active chats protect the seats in their sign-ins and report them to the Hub while they work or have scheduled work.
package agentchat

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// seatChatsKeep is how long the Hub trusts an owner's last report: an owner that has been
// away longer no longer pins its seats, so a lost device cannot hold them forever.
var seatChatsKeep = 3 * 24 * time.Hour

// seatChatsRefresh resends an unchanged report so the Hub's copy stays fresh.
const seatChatsRefresh = 10 * time.Minute

// seatChatsReport lists an owner's seats (leaseKey of the Hub's name) its open chats use.
type seatChatsReport struct {
	Seats []string `json:"seats"`
}

type seatChatsEntry struct {
	Seats []string `json:"seats"`
	At    int64    `json:"at"`
}

// A chat with active or scheduled work holds its sign-ins. An idle chat may
// resume on the same sign-in later, reacquiring the seat if it moved.
func chatHoldsSignins(info Info) bool {
	if info.Background > 0 || info.Loop || info.QuotaWait > 0 || info.Retrying > 0 {
		return true
	}
	switch info.Status {
	case StatusStarting, StatusWorking, StatusWaiting:
		return true
	}
	return false
}

// chatSignins is every sign-in in the chat's Sign-ins: the one it runs on and its rotation.
func chatSignins(info Info) []Target {
	out := []Target{{Provider: info.Provider, Account: info.Account}}
	if info.Plan != nil {
		out = append(out, info.Plan.Targets...)
		if info.Plan.Fallback != nil {
			out = append(out, *info.Plan.Fallback)
		}
	}
	return out
}

// chatUsingSignin names an open chat on this device whose sign-ins include provider's sign-in
// local ("" is the default), or returns "".
func (m *Manager) chatUsingSignin(provider, local string) string {
	family := loginFamily(provider)
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		info := s.Info()
		if !chatHoldsSignins(info) {
			continue
		}
		for _, t := range chatSignins(info) {
			if loginFamily(t.Provider) == family && t.Account == local {
				return firstNonEmpty(clipN(info.Title, 40), "a chat")
			}
		}
	}
	return ""
}

// parkedExitWait is how long a stopped idle agent gets to exit before its seat counts as in use.
const parkedExitWait = 2 * time.Second

// parkIdleSeatChats stops the warmed-up processes of idle Covey chats before
// releasing their sign-in. The session and its history remain resumable.
// releaseSignin holds borrowActionMu, which prevents a new provider from taking
// the credentials while they are being parked.
func (m *Manager) parkIdleSeatChats(b heldBorrow) error {
	if title := m.chatUsingSignin(b.Provider, b.Local); title != "" {
		return fmt.Errorf("%w: a chat on %s uses this seat (%s)", ErrBusy, m.deviceNameSelf(), title)
	}
	m.mu.Lock()
	var sessions []*Session
	for _, s := range m.sessions {
		info := s.Info()
		if info.Account == b.Local && loginFamily(info.Provider) == loginFamily(b.Provider) {
			sessions = append(sessions, s)
		}
	}
	m.mu.Unlock()
	for _, s := range sessions {
		// A chat starting now may be waiting on borrowActionMu.
		if !s.busy.TryLock() {
			return ErrBusy
		}
		s.mu.Lock()
		busy := chatHoldsSignins(s.info) || len(s.queue) != 0
		s.mu.Unlock()
		if !busy {
			s.stopDriver()
		}
		s.busy.Unlock()
		if busy {
			return ErrBusy
		}
	}
	// A stopped agent takes a moment to exit; until then it reads as a terminal agent still
	// using the seat and the move is refused.
	if len(sessions) > 0 {
		dir := m.heldBorrowDir(b)
		for end := time.Now().Add(parkedExitWait); time.Now().Before(end) && m.signinBusy(b.Provider, b.Local, dir); {
			time.Sleep(20 * time.Millisecond)
		}
	}
	// A rotation can start on a different account while the idle process stops.
	if title := m.chatUsingSignin(b.Provider, b.Local); title != "" {
		return fmt.Errorf("%w: a chat on %s uses this seat (%s)", ErrBusy, m.deviceNameSelf(), title)
	}
	return nil
}

// reportSeatChats tells the Hub which of the seats this device owns its open chats use, when
// that changed or the last report is getting old.
func (m *Manager) reportSeatChats(ctx context.Context) {
	hub := m.hubSetting()
	if hub == "" || hub == m.selfID() || m.PeerJSON == nil {
		return
	}
	seats := []string{}
	for _, provider := range loanProviders {
		for _, b := range m.heldBorrows(provider) {
			if b.Assigned && b.Peer == hub && m.chatUsingSignin(b.Provider, b.Local) != "" {
				seats = append(seats, leaseKey(b.Provider, b.Name))
			}
		}
	}
	slices.Sort(seats)
	sig := hub + "|" + strings.Join(seats, ",")
	m.seatHub.mu.Lock()
	same := m.seatHub.chatsSent == sig && time.Since(m.seatHub.chatsSentAt) < seatChatsRefresh
	m.seatHub.mu.Unlock()
	if same {
		return
	}
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := m.PeerJSON(c, hub, http.MethodPost, Prefix+"/seat-hub/seat-chats", seatChatsReport{Seats: seats}, &struct{}{})
	cancel()
	if err != nil {
		return
	}
	m.seatHub.mu.Lock()
	m.seatHub.chatsSent, m.seatHub.chatsSentAt = sig, time.Now()
	m.seatHub.mu.Unlock()
}

func (m *Manager) seatChatsFile() string {
	return filepath.Join(filepath.Dir(m.leasesFile()), "hub-seat-chats.json")
}

// seatInChat reports whether the device that owns the Hub's seat said an open chat there uses
// it (within seatChatsKeep).
func (m *Manager) seatInChat(provider, name string) bool {
	key := leaseKey(provider, name)
	cur := m.leases()[key]
	if !cur.active() || cur.Holder == "" {
		return false
	}
	m.seatHub.cmu.Lock()
	all := map[string]seatChatsEntry{}
	readJSON(m.seatChatsFile(), &all)
	m.seatHub.cmu.Unlock()
	e := all[cur.Holder]
	if time.Since(time.Unix(e.At, 0)) > seatChatsKeep {
		return false
	}
	return slices.Contains(e.Seats, key)
}

func (m *Manager) seatChatsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+Prefix+"/seat-hub/seat-chats", func(w http.ResponseWriter, r *http.Request) {
		var req seatChatsReport
		if !decode(w, r, &req) {
			return
		}
		peer := r.Header.Get(PeerHeader)
		if peer == "" || !m.assignmentHub() {
			fail(w, ErrBadRequest)
			return
		}
		// Keep only seats this device owns now: it cannot pin another device's seat.
		leases := m.leases()
		seats := []string{}
		for _, k := range req.Seats {
			if l := leases[k]; l.active() && l.Holder == peer && !slices.Contains(seats, k) {
				seats = append(seats, k)
			}
		}
		m.seatHub.cmu.Lock()
		defer m.seatHub.cmu.Unlock()
		all := map[string]seatChatsEntry{}
		readJSON(m.seatChatsFile(), &all)
		all[peer] = seatChatsEntry{Seats: seats, At: time.Now().Unix()}
		reply(w, struct{}{}, storeBorrowRecord(m.seatChatsFile(), all))
	})
}
