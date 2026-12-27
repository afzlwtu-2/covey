// Deleting one seat everywhere: the seat (signed in or not) leaves this device, the Hub and every other device through the same seat-ID tombstones as a profile delete, while the profile's other seats stay; a seat a chat uses is refused.
package agentchat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// SeatDelete asks to delete one seat everywhere: by its seat ID, or by its sign-in name on
// this device when it has none yet.
type SeatDelete struct {
	Provider string `json:"provider"`
	Name     string `json:"name,omitempty"`
	SeatID   string `json:"seat_id,omitempty"`
	// Account is the profile's label, for the tombstone of a seat this device does not hold.
	Account string `json:"account,omitempty"`
}

// seatsWithID are this device's copies of one seat.
func (m *Manager) seatsWithID(provider, id string) []profileSeat {
	var out []profileSeat
	for _, s := range m.profileSeatsHere() {
		if id != "" && s.Provider == provider && s.ID == id {
			out = append(out, s)
		}
	}
	return out
}

// DeleteSeat deletes one seat on every device: here at once, on the Hub now (or as soon as it
// answers), and on every other device the next time it reaches the Hub.
func (m *Manager) DeleteSeat(ctx context.Context, req SeatDelete) (ProfileDeleteResult, error) {
	res := ProfileDeleteResult{}
	fam, id := loginFamily(req.Provider), strings.TrimSpace(req.SeatID)
	if !slices.Contains(movableProviders, fam) || len(id) > 64 || len(req.Account) > 80 || id == "" && req.Name == "" {
		return res, fmt.Errorf("%w: choose a seat to delete", ErrBadRequest)
	}
	seats := m.seatsWithID(fam, id)
	if id == "" {
		for _, s := range m.profileSeatsHere() {
			if s.Provider == fam && s.Name == req.Name {
				id = s.ID
				seats = append(seats, s)
			}
		}
		if len(seats) == 0 {
			return res, fmt.Errorf("%w: this device has no such seat", ErrBadRequest)
		}
	}
	label := strings.TrimSpace(req.Account)
	for _, s := range seats {
		label = s.Label
		if m.seatBusy(s) {
			return res, fmt.Errorf("%w: a chat or terminal agent is using this seat here; stop it first", ErrBusy)
		}
	}
	hub := m.hubSetting()
	switch {
	case id == "":
		// Never registered with a Hub: only this device knows it.
	case hub != "" && hub == m.selfID():
		if _, err := m.hubDeleteSeat(SeatDelete{Provider: fam, SeatID: id, Account: label}, m.selfID(), m.deviceNameSelf()); err != nil {
			return res, err
		}
		go m.announceProfilesChanged(context.WithoutCancel(ctx))
	case hub != "" && m.PeerJSON != nil:
		res.Hub = m.deviceName(hub)
		st, err := m.tellHubSeatDeleted(ctx, hub, SeatDelete{Provider: fam, SeatID: id, Account: label})
		var api interface{ APICode() string }
		if errors.As(err, &api) && api.APICode() == "signin_busy" {
			return res, fmt.Errorf("%w: %s", ErrBusy, err.Error())
		}
		res.HubPending = err != nil
		if err := m.recordSeatTombstone(fam, label, id, res.HubPending); err != nil {
			return res, err
		}
		if err == nil {
			m.cacheHubProfiles(st)
		}
	default:
		if err := m.recordSeatTombstone(fam, label, id, false); err != nil {
			return res, err
		}
	}
	for _, s := range seats {
		if err := m.removeSeatHere(s); err != nil {
			return res, err
		}
		res.Removed++
	}
	res.Seats = 1
	m.wakeKeeper()
	m.notifyActivity()
	return res, nil
}

func (m *Manager) tellHubSeatDeleted(ctx context.Context, hub string, req SeatDelete) (HubProfilesStore, error) {
	var st HubProfilesStore
	c, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err := m.PeerJSON(c, hub, http.MethodPost, Prefix+"/seat-hub/seat-delete", req, &st)
	return st, err
}

func (m *Manager) recordSeatTombstone(provider, account, id string, pending bool) error {
	all := m.localTombstones()
	all[id] = DeletedSeat{Provider: provider, Account: account, At: time.Now().Unix(), By: m.deviceNameSelf(), PendingSeat: pending}
	return m.storeLocalTombstones(all)
}

// hubDeleteSeat records one seat's tombstone on the Hub and removes the Hub's own copy (also
// while lent), unless a chat on a device other than the asking one uses the seat.
func (m *Manager) hubDeleteSeat(req SeatDelete, asker, by string) (HubProfilesStore, error) {
	fam := loginFamily(req.Provider)
	if !slices.Contains(movableProviders, fam) || req.SeatID == "" || len(req.SeatID) > 64 || len(req.Account) > 80 {
		return HubProfilesStore{}, fmt.Errorf("%w: invalid seat", ErrBadRequest)
	}
	seats := m.seatsWithID(fam, req.SeatID)
	label := strings.TrimSpace(req.Account)
	for _, s := range seats {
		label = s.Label
		if l := m.leases()[leaseKey(fam, s.Name)]; l.Holder != asker && m.seatInChat(fam, s.Name) {
			return HubProfilesStore{}, fmt.Errorf("%w: a chat on %s is using this seat; stop it first", ErrBusy, firstNonEmpty(l.HolderName, m.deviceName(l.Holder)))
		}
	}
	m.seatHub.pmu.Lock()
	st := m.loadHubProfiles()
	if st.Deleted == nil {
		st.Deleted = map[string]DeletedSeat{}
	}
	st.Deleted[req.SeatID] = DeletedSeat{Provider: fam, Account: label, At: time.Now().Unix(), By: by}
	st.Deleted = pruneTombstones(st.Deleted)
	err := os.MkdirAll(filepath.Dir(m.hubProfilesFile()), 0o700)
	if err == nil {
		err = storeBorrowRecord(m.hubProfilesFile(), st)
	}
	m.seatHub.pmu.Unlock()
	if err != nil {
		return HubProfilesStore{}, err
	}
	// The Hub's copy goes now; one in use (a Hub that also runs chats) goes on the next pass.
	for _, s := range seats {
		_ = m.removeSeatHere(s)
	}
	m.notifyActivity()
	return st, nil
}

// flushSeatDeletes tells the Hub about single seats deleted here while it could not be reached.
func (m *Manager) flushSeatDeletes(ctx context.Context) {
	hub := m.hubSetting()
	if hub == "" || hub == m.selfID() || m.PeerJSON == nil {
		return
	}
	for id, d := range m.localTombstones() {
		if !d.PendingSeat {
			continue
		}
		st, err := m.tellHubSeatDeleted(ctx, hub, SeatDelete{Provider: d.Provider, SeatID: id, Account: d.Account})
		if err != nil {
			continue // unreachable, too old, or a chat elsewhere uses it: asked again next time
		}
		all := m.localTombstones()
		d.PendingSeat = false
		all[id] = d
		_ = m.storeLocalTombstones(all)
		m.cacheHubProfiles(st)
	}
}

func (m *Manager) seatDeleteRoutes(mux *http.ServeMux) {
	// From this device's own app: delete one seat everywhere.
	mux.HandleFunc("POST "+Prefix+"/seats/delete", func(w http.ResponseWriter, r *http.Request) {
		var req SeatDelete
		if !decode(w, r, &req) {
			return
		}
		res, err := m.DeleteSeat(r.Context(), req)
		reply(w, res, err)
	})
	// From a paired device, on the Hub: record the tombstone and remove the Hub's copy.
	mux.HandleFunc("POST "+Prefix+"/seat-hub/seat-delete", func(w http.ResponseWriter, r *http.Request) {
		var req SeatDelete
		if !decode(w, r, &req) {
			return
		}
		peer := r.Header.Get(PeerHeader)
		if peer == "" || m.hubSetting() != m.selfID() {
			fail(w, fmt.Errorf("%w: this device is not the Hub", ErrBadRequest))
			return
		}
		st, err := m.hubDeleteSeat(req, peer, m.deviceName(peer))
		if err == nil {
			go m.announceProfilesChanged(context.WithoutCancel(r.Context()))
		}
		reply(w, st, err)
	})
}
