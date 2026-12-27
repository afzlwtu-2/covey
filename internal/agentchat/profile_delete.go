// Deleting a profile everywhere: the device removes the profile's seats it holds, the Hub records a tombstone for every seat ID of that profile and removes its own copies, and each other device removes its copies the next time it reaches the Hub (offline devices included); a new sign-in has a new seat ID, so it is never affected.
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

// DeletedSeat is the tombstone of one seat whose profile was deleted, keyed by seat ID.
type DeletedSeat struct {
	Provider string `json:"provider"`
	Account  string `json:"account"`
	At       int64  `json:"at"`
	By       string `json:"by,omitempty"`
	// Pending marks a tombstone this device has not told its Hub yet (it was unreachable).
	Pending bool `json:"pending,omitempty"`
	// PendingSeat is Pending for one deleted seat (seat_delete.go). It is a field of its own so
	// that no version ever sends it as a profile delete, which would remove the other seats too.
	PendingSeat bool `json:"pending_seat,omitempty"`
}

// ProfileDelete asks to delete one profile (provider and account label) everywhere. Seats are
// the seat IDs the asking device knows; the Hub adds its own.
type ProfileDelete struct {
	Provider string   `json:"provider"`
	Account  string   `json:"account"`
	Seats    []string `json:"seats,omitempty"`
}

// ProfileDeleteResult says what a delete did on this device.
type ProfileDeleteResult struct {
	Removed int `json:"removed"`
	Seats   int `json:"seats"`
	// HubPending: the Hub did not answer; this device tells it when it can reach it again.
	HubPending bool   `json:"hub_pending,omitempty"`
	Hub        string `json:"hub,omitempty"`
}

// tombstoneKeep is how long a tombstone is kept: longer than any device stays offline.
const tombstoneKeep = 180 * 24 * time.Hour

func (m *Manager) deletedSeatsFile() string {
	return filepath.Join(m.State, "agentchat", "deleted-seats.json")
}

// localTombstones are the tombstones this device recorded itself (without a Hub, or waiting
// to reach it).
func (m *Manager) localTombstones() map[string]DeletedSeat {
	out := map[string]DeletedSeat{}
	readJSON(m.deletedSeatsFile(), &out)
	return out
}

func (m *Manager) storeLocalTombstones(all map[string]DeletedSeat) error {
	if err := os.MkdirAll(filepath.Dir(m.deletedSeatsFile()), 0o700); err != nil {
		return err
	}
	return storeBorrowRecord(m.deletedSeatsFile(), pruneTombstones(all))
}

func pruneTombstones(all map[string]DeletedSeat) map[string]DeletedSeat {
	cut := time.Now().Add(-tombstoneKeep).Unix()
	for id, d := range all {
		if d.At < cut && !d.Pending && !d.PendingSeat {
			delete(all, id)
		}
	}
	return all
}

// seatDeleted reports whether a seat ID was deleted (on the Hub's registry or this device's).
func (m *Manager) seatDeleted(id string) bool {
	if id == "" {
		return false
	}
	if _, ok := m.localTombstones()[id]; ok {
		return true
	}
	m.seatHub.pmu.Lock()
	defer m.seatHub.pmu.Unlock()
	if m.hubSetting() == m.selfID() && m.selfID() != "" {
		_, ok := m.loadHubProfiles().Deleted[id]
		return ok
	}
	_, ok := m.seatHub.profiles.Deleted[id]
	return ok
}

// profileSeat is one seat of a profile on this device: a sign-in Covey holds, or one held
// from the Hub.
type profileSeat struct {
	Provider string
	Name     string
	ID       string
	Label    string
	Held     *heldBorrow
}

// profileSeatsHere lists every seat this device holds, with its profile label and seat ID.
func (m *Manager) profileSeatsHere() []profileSeat {
	metas := m.seatMetas()
	var out []profileSeat
	for _, provider := range movableProviders {
		for _, name := range m.coveySignins(provider) {
			meta := metas[leaseKey(provider, name)]
			out = append(out, profileSeat{Provider: provider, Name: name, ID: meta.ID,
				Label: firstNonEmpty(strings.TrimSpace(meta.Account), name)})
		}
		for _, b := range m.heldBorrows(provider) {
			b := b
			meta := metas[leaseKey(provider, b.Local)]
			label := strings.TrimSpace(meta.Account)
			if label == "" {
				label = borrowLabel(b.Name)
			}
			out = append(out, profileSeat{Provider: provider, Name: b.Local, ID: meta.ID, Label: label, Held: &b})
		}
	}
	return out
}

// seatsOfProfile are this device's seats of (provider, account label).
func (m *Manager) seatsOfProfile(provider, account string) []profileSeat {
	fam := loginFamily(provider)
	var out []profileSeat
	for _, s := range m.profileSeatsHere() {
		if s.Provider == fam && strings.EqualFold(s.Label, account) {
			out = append(out, s)
		}
	}
	return out
}

// seatBusy reports whether a chat or terminal agent is using the seat on this device now.
func (m *Manager) seatBusy(s profileSeat) bool {
	if s.Held != nil {
		return m.signinBusy(s.Provider, s.Name, m.heldBorrowDir(*s.Held))
	}
	return m.signinBusy(s.Provider, s.Name, m.loanDir(s.Provider, s.Name))
}

// removeSeatHere deletes one seat's credentials and records from this device, also while it
// is lent (the Hub's copy goes too, so the borrower's copy can never come back here).
func (m *Manager) removeSeatHere(s profileSeat) error {
	if m.seatBusy(s) {
		return fmt.Errorf("%w: a chat or terminal agent is using %s; stop it first", ErrBusy, borrowLabel(s.Label))
	}
	m.borrowActionMu.Lock()
	defer m.borrowActionMu.Unlock()
	key := leaseKey(s.Provider, s.Name)
	if s.Provider == "agy" {
		if err := m.retireAgyLoanKeyring(s.Name); err != nil {
			return err
		}
	}
	if s.Held != nil {
		if err := os.RemoveAll(m.heldBorrowDir(*s.Held)); err != nil {
			return err
		}
	} else {
		m.lendMu.Lock()
		leases := m.leases()
		if _, ok := leases[key]; ok {
			delete(leases, key)
			if err := storeBorrowRecord(m.leasesFile(), leases); err != nil {
				m.lendMu.Unlock()
				return err
			}
		}
		var err error
		if s.Provider == "agy" {
			file := m.agyKeyringFile(s.Name)
			for _, f := range []string{file, file + "." + parkedSignin} {
				if e := os.Remove(f); e != nil && !errors.Is(e, os.ErrNotExist) {
					err = e
				}
			}
		} else {
			err = os.RemoveAll(m.signinDir(s.Provider, s.Name))
		}
		m.lendMu.Unlock()
		if err != nil {
			return err
		}
		if _, moving := m.pendingMoves()[key]; moving {
			_ = m.storeMove(key, nil)
		}
	}
	_ = m.dropSeatSettings(s.Provider, s.Name)
	_ = m.setSeat(s.Provider, s.Name, seatMeta{})
	m.dropSeatQuota(s.Provider, s.Name)
	m.seatHub.mu.Lock()
	delete(m.seatHub.heldPushed, key)
	delete(m.seatHub.dirtySeats, key)
	m.seatHub.mu.Unlock()
	m.notifyTokenWatch()
	return nil
}

// applyTombstones removes every seat here whose ID was deleted. A seat in use stays until the
// next pass (the tombstone stays too). It reports how many seats it removed.
func (m *Manager) applyTombstones(deleted map[string]DeletedSeat) int {
	if len(deleted) == 0 {
		return 0
	}
	n := 0
	for _, s := range m.profileSeatsHere() {
		if _, gone := deleted[s.ID]; gone && s.ID != "" {
			if m.removeSeatHere(s) == nil {
				n++
			}
		}
	}
	if n > 0 {
		m.wakeKeeper()
		m.notifyActivity()
	}
	return n
}

// DeleteProfile deletes one profile on every device: here at once, on the Hub now (or as soon
// as it answers), and on every other device the next time it reaches the Hub.
func (m *Manager) DeleteProfile(ctx context.Context, req ProfileDelete) (ProfileDeleteResult, error) {
	fam := loginFamily(req.Provider)
	label := strings.TrimSpace(req.Account)
	if !slices.Contains(movableProviders, fam) || label == "" || len(label) > 80 {
		return ProfileDeleteResult{}, fmt.Errorf("%w: choose a profile to delete", ErrBadRequest)
	}
	seats := m.seatsOfProfile(fam, label)
	for _, s := range seats {
		if m.seatBusy(s) {
			return ProfileDeleteResult{}, fmt.Errorf("%w: a chat or terminal agent is using %s here; stop it first", ErrBusy, label)
		}
	}
	ids := slices.Clone(req.Seats)
	for _, s := range seats {
		if s.ID != "" && !slices.Contains(ids, s.ID) {
			ids = append(ids, s.ID)
		}
	}
	res := ProfileDeleteResult{}
	hub := m.hubSetting()
	switch {
	case hub != "" && hub == m.selfID():
		st, err := m.hubDeleteProfile(ProfileDelete{Provider: fam, Account: label, Seats: ids}, m.deviceNameSelf())
		if err != nil {
			return res, err
		}
		res.Seats = countProfileTombstones(st.Deleted, fam, label)
		go m.announceProfilesChanged(context.WithoutCancel(ctx))
	case hub != "" && m.PeerJSON != nil:
		res.Hub = m.deviceName(hub)
		var st HubProfilesStore
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := m.PeerJSON(c, hub, http.MethodPost, Prefix+"/seat-hub/profile-delete",
			ProfileDelete{Provider: fam, Account: label, Seats: ids}, &st)
		cancel()
		if err == nil {
			m.cacheHubProfiles(st)
			res.Seats = countProfileTombstones(st.Deleted, fam, label)
		} else {
			res.HubPending = true
		}
		if err := m.recordLocalTombstones(fam, label, ids, err != nil); err != nil {
			return res, err
		}
		if res.Seats == 0 {
			res.Seats = len(ids)
		}
	default:
		if err := m.recordLocalTombstones(fam, label, ids, false); err != nil {
			return res, err
		}
		res.Seats = len(ids)
	}
	for _, s := range seats {
		if err := m.removeSeatHere(s); err != nil {
			return res, err
		}
		res.Removed++
	}
	m.forgetProfileSettings(fam, label)
	m.wakeKeeper()
	m.notifyActivity()
	return res, nil
}

func countProfileTombstones(all map[string]DeletedSeat, provider, account string) int {
	n := 0
	for _, d := range all {
		if d.Provider == provider && strings.EqualFold(d.Account, account) {
			n++
		}
	}
	return n
}

func (m *Manager) recordLocalTombstones(provider, account string, ids []string, pending bool) error {
	all := m.localTombstones()
	now := time.Now().Unix()
	for _, id := range ids {
		all[id] = DeletedSeat{Provider: provider, Account: account, At: now, By: m.deviceNameSelf(), Pending: pending}
	}
	return m.storeLocalTombstones(all)
}

// forgetProfileSettings drops the deleted profile's per-account settings on this device.
func (m *Manager) forgetProfileSettings(provider, account string) {
	set := m.Settings()
	changed := false
	for key := range set.Accounts {
		p, a, ok := strings.Cut(key, "/")
		if ok && loginFamily(p) == provider && strings.EqualFold(a, account) {
			delete(set.Accounts, key)
			changed = true
		}
	}
	if changed {
		_ = m.SaveSettings(set)
	}
}

// hubDeleteProfile records the tombstones on the Hub, removes the Hub's own seats of the
// profile (also while lent) and its shared settings, and answers with the registry.
func (m *Manager) hubDeleteProfile(req ProfileDelete, by string) (HubProfilesStore, error) {
	fam := loginFamily(req.Provider)
	label := strings.TrimSpace(req.Account)
	if !slices.Contains(movableProviders, fam) || label == "" || len(label) > 80 || len(req.Seats) > 200 {
		return HubProfilesStore{}, fmt.Errorf("%w: invalid profile", ErrBadRequest)
	}
	seats := m.seatsOfProfile(fam, label)
	ids := []string{}
	for _, id := range req.Seats {
		if len(id) <= 64 && id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, s := range seats {
		if s.ID != "" && !slices.Contains(ids, s.ID) {
			ids = append(ids, s.ID)
		}
	}
	m.seatHub.pmu.Lock()
	st := m.loadHubProfiles()
	if st.Deleted == nil {
		st.Deleted = map[string]DeletedSeat{}
	}
	now := time.Now().Unix()
	for _, id := range ids {
		st.Deleted[id] = DeletedSeat{Provider: fam, Account: label, At: now, By: by}
	}
	st.Deleted = pruneTombstones(st.Deleted)
	delete(st.Profiles, profileKey(fam, label))
	err := os.MkdirAll(filepath.Dir(m.hubProfilesFile()), 0o700)
	if err == nil {
		err = storeBorrowRecord(m.hubProfilesFile(), st)
	}
	m.seatHub.pmu.Unlock()
	if err != nil {
		return HubProfilesStore{}, err
	}
	// The Hub's copies go now; one in use (a Hub that also runs chats) goes on the next pass.
	for _, s := range seats {
		_ = m.removeSeatHere(s)
	}
	m.forgetProfileSettings(fam, label)
	m.notifyActivity()
	return st, nil
}

// cacheHubProfiles keeps the Hub's registry on a device and removes the deleted seats here.
func (m *Manager) cacheHubProfiles(st HubProfilesStore) {
	st.Groups = cleanProfileGroups(st.Groups)
	if st.Profiles == nil {
		st.Profiles = map[string]HubProfile{}
	}
	m.seatHub.pmu.Lock()
	m.seatHub.profiles = st
	m.seatHub.profilesSynced = time.Now()
	m.seatHub.pmu.Unlock()
	m.applyTombstones(st.Deleted)
}

// flushProfileDeletes tells the Hub about deletes made here while it could not be reached.
func (m *Manager) flushProfileDeletes(ctx context.Context) {
	hub := m.hubSetting()
	if hub == "" || hub == m.selfID() || m.PeerJSON == nil {
		return
	}
	all := m.localTombstones()
	byProfile := map[string]*ProfileDelete{}
	for id, d := range all {
		if !d.Pending {
			continue
		}
		k := d.Provider + "/" + strings.ToLower(d.Account)
		if byProfile[k] == nil {
			byProfile[k] = &ProfileDelete{Provider: d.Provider, Account: d.Account}
		}
		byProfile[k].Seats = append(byProfile[k].Seats, id)
	}
	for _, req := range byProfile {
		var st HubProfilesStore
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := m.PeerJSON(c, hub, http.MethodPost, Prefix+"/seat-hub/profile-delete", req, &st)
		cancel()
		if err != nil {
			return
		}
		all = m.localTombstones()
		for _, id := range req.Seats {
			if d, ok := all[id]; ok {
				d.Pending = false
				all[id] = d
			}
		}
		_ = m.storeLocalTombstones(all)
		m.cacheHubProfiles(st)
	}
}

// announceProfilesChanged asks every reachable paired device to read the Hub's registry now,
// so an online device removes a deleted profile at once instead of at its next sync.
func (m *Manager) announceProfilesChanged(ctx context.Context) {
	if m.PeerIDs == nil || m.PeerJSON == nil {
		return
	}
	for _, id := range m.PeerIDs() {
		go func(id string) {
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			_ = m.PeerJSON(c, id, http.MethodPost, Prefix+"/seat-hub/profiles-changed", struct{}{}, &struct{}{})
		}(id)
	}
}

// resyncHubProfiles reads the Hub's registry now (the Hub announced a change).
func (m *Manager) resyncHubProfiles(ctx context.Context) {
	m.seatHub.pmu.Lock()
	m.seatHub.profilesSynced = time.Time{}
	m.seatHub.pmu.Unlock()
	m.syncHubProfileGroups(ctx)
}

func (m *Manager) profileDeleteRoutes(mux *http.ServeMux) {
	// From this device's own app: delete the profile everywhere.
	mux.HandleFunc("POST "+Prefix+"/profiles/delete", func(w http.ResponseWriter, r *http.Request) {
		var req ProfileDelete
		if !decode(w, r, &req) {
			return
		}
		res, err := m.DeleteProfile(r.Context(), req)
		reply(w, res, err)
	})
	// From a paired device, on the Hub: record the tombstones and remove the Hub's copies.
	mux.HandleFunc("POST "+Prefix+"/seat-hub/profile-delete", func(w http.ResponseWriter, r *http.Request) {
		var req ProfileDelete
		if !decode(w, r, &req) {
			return
		}
		peer := r.Header.Get(PeerHeader)
		if peer == "" || m.hubSetting() != m.selfID() {
			fail(w, fmt.Errorf("%w: this device is not the Hub", ErrBadRequest))
			return
		}
		st, err := m.hubDeleteProfile(req, m.deviceName(peer))
		if err == nil {
			go m.announceProfilesChanged(context.WithoutCancel(r.Context()))
		}
		reply(w, st, err)
	})
	// From the Hub: its registry changed (a profile was deleted); read it now.
	mux.HandleFunc("POST "+Prefix+"/seat-hub/profiles-changed", func(w http.ResponseWriter, r *http.Request) {
		peer := r.Header.Get(PeerHeader)
		if peer == "" || peer != m.hubSetting() {
			fail(w, ErrBadRequest)
			return
		}
		go m.resyncHubProfiles(context.WithoutCancel(r.Context()))
		send(w, struct{}{})
	})
}
