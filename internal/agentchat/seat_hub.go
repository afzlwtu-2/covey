// The Hub: the one device (a Server Agent when there is one) that owns and lends the owner's agent seats; every other device only borrows, hands new seats to it, gives borrowed seats back when idle and pushes refreshed tokens to it at once; an optional backup device takes over while the Hub is down.
package agentchat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Timings of the Hub's rules (owner, 2026-12-17).
var (
	// hubAccessHealthy and hubRefreshHealthy are what a seat must still have left for an idle
	// borrower to give it back at once; below them it waits (it keeps pushing its newest
	// tokens to the Hub meanwhile) until hubForceReturn of idleness.
	hubAccessHealthy  = 15 * time.Minute
	hubRefreshHealthy = 24 * time.Hour
	hubForceReturn    = time.Hour
	// hubDownAfter is how many checks (hubEvery apart) the Hub must miss before it counts as down.
	hubDownAfter = 3
	hubEvery     = 30 * time.Second
	// heldEvery is how often borrowed seats are checked for refreshed tokens and idleness.
	heldEvery = 5 * time.Second
)

// SeatHubDevice names a device in the Hub's state.
type SeatHubDevice struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Self   bool   `json:"self,omitempty"`
	Server bool   `json:"server,omitempty"` // a Server Agent
}

// HubState is what GET /v1/chat/hub answers.
type HubState struct {
	// Hub is the device that owns the seats (nil: no Hub, each device lends its own).
	Hub *SeatHubDevice `json:"hub,omitempty"`
	// Backup takes over while the Hub is down.
	Backup *SeatHubDevice `json:"backup,omitempty"`
	// Serving is who owns the seats right now: the Hub, or its backup while the Hub is down.
	Serving *SeatHubDevice `json:"serving,omitempty"`
	Down    bool           `json:"down,omitempty"`
	// IsHub: this device owns and lends the seats now (it is the Hub or the serving backup).
	IsHub bool `json:"is_hub"`
	// Declared: this device's own setting names itself the Hub (what other devices adopt).
	Declared bool `json:"declared,omitempty"`
	// CustodyOnly: this device is a Server Agent: it keeps and lends seats and never runs an
	// agent program, so its limits are the last readings borrowers reported (Quota.Stale,
	// Quota.ReportedBy) and POST /v1/chat/seat-hub/quota on a device asks for a fresh one.
	CustodyOnly    bool `json:"custody_only,omitempty"`
	Assignments    bool `json:"assignments,omitempty"`     // supports explicit idle-seat handoff
	RecoveryMirror bool `json:"recovery_mirror,omitempty"` // can store a copy without promoting it
	// Offer is a paired Server Agent that could be made the Hub (no Hub is set yet).
	Offer   *SeatHubDevice  `json:"offer,omitempty"`
	Devices []SeatHubDevice `json:"devices"`
}

// HubSet changes the Hub and its backup. Hub "self" names this device; "" removes the Hub.
type HubSet struct {
	Hub    string `json:"hub"`
	Backup string `json:"backup"`
	// Announced marks a change another device made and passed on: it is saved, not repeated.
	Announced bool `json:"announced,omitempty"`
}

type seatHubRuntime struct {
	mu    sync.Mutex
	fails int
	down  bool
	// heldPushed is the hash of the credentials last sent to the Hub per owned seat;
	// heldIdle is when each legacy non-assigned borrowed seat was last seen in use;
	// dirtySeats tracks seats whose token sync failed while the Hub was unreachable.
	heldPushed map[string][32]byte
	heldIdle   map[string]time.Time
	dirtySeats map[string]bool
	watchWake  chan struct{}
	adoptTick  int
	// mirrored is what the Hub last copied to its backup; promoted that this backup has
	// installed the copies for the current outage.
	mirrored string
	promoted bool
	// quotaSent is what this device last reported to a lender per owned seat; qmu guards the
	// Hub's file of reported readings (hub_custody.go); pmu guards hub-profiles.json and
	// cached client-side Hub profile state.
	quotaSent      map[string]quotaMark
	qmu            sync.Mutex
	pmu            sync.Mutex
	profiles       HubProfilesStore
	profilesSynced time.Time
	// chatsSent and chatsSentAt are the seats this device last told the Hub its open chats
	// use (seat_chats.go); cmu guards the Hub's file of those reports.
	chatsSent   string
	chatsSentAt time.Time
	cmu         sync.Mutex
	sync        serverSyncRuntime
}

func (m *Manager) selfID() string {
	if m.DeviceID == nil {
		return ""
	}
	return m.DeviceID()
}

// hubSetting is the Hub's device ID as this device has it saved ("" when there is none).
func (m *Manager) hubSetting() string { return m.Settings().Hub }

// hubID is the device that owns the seats now: the Hub, or the backup while the Hub is down.
func (m *Manager) hubID() string {
	set := m.Settings()
	if set.Hub == "" {
		return ""
	}
	m.seatHub.mu.Lock()
	down := m.seatHub.down
	m.seatHub.mu.Unlock()
	if down && set.HubBackup != "" && set.HubBackup != set.Hub {
		return set.HubBackup
	}
	return set.Hub
}

// mayLend reports whether this device lends seats: always without a Hub, otherwise only the
// device that owns the seats now.
func (m *Manager) mayLend() bool {
	h := m.hubID()
	return h == "" || h == m.selfID()
}

// onHubPolicy is true on a device that must give new seats to the Hub and only borrow.
func (m *Manager) onHubPolicy() bool {
	h := m.hubID()
	return h != "" && h != m.selfID()
}

func (m *Manager) hubDevice(id string) *SeatHubDevice {
	if id == "" {
		return nil
	}
	d := &SeatHubDevice{ID: id, Self: id == m.selfID()}
	if d.Self {
		d.Name = m.deviceNameSelf()
		d.Server = m.Settings().ServerAgent()
	} else {
		d.Name = m.deviceName(id)
		d.Server = m.PeerKind != nil && m.PeerKind(id) == "server"
	}
	return d
}

func (m *Manager) deviceNameSelf() string {
	if m.DeviceName != nil {
		return m.DeviceName()
	}
	return "This device"
}

// HubState describes the Hub for the Agents screen.
func (m *Manager) HubState() HubState {
	set := m.Settings()
	st := HubState{Devices: []SeatHubDevice{}}
	st.Hub, st.Backup = m.hubDevice(set.Hub), m.hubDevice(set.HubBackup)
	st.Serving = m.hubDevice(m.hubID())
	m.seatHub.mu.Lock()
	st.Down = m.seatHub.down
	m.seatHub.mu.Unlock()
	st.IsHub = st.Serving != nil && st.Serving.Self
	st.Declared = set.Hub != "" && set.Hub == m.selfID()
	st.CustodyOnly = set.ServerAgent()
	st.Assignments = m.assignmentHub()
	st.RecoveryMirror = true
	if self := m.hubDevice(m.selfID()); self != nil && self.ID != "" {
		st.Devices = append(st.Devices, *self)
	}
	if m.PeerIDs != nil {
		ids := m.PeerIDs()
		sort.Strings(ids)
		for _, id := range ids {
			if d := m.hubDevice(id); d != nil {
				st.Devices = append(st.Devices, *d)
				if st.Hub == nil && st.Offer == nil && d.Server {
					st.Offer = d
				}
			}
		}
	}
	return st
}

// SetHub saves the Hub and backup on this device and tells the other paired devices (once).
func (m *Manager) SetHub(ctx context.Context, req HubSet) (HubState, error) {
	self := m.selfID()
	if req.Hub == "self" {
		req.Hub = self
	}
	if req.Backup == "self" {
		req.Backup = self
	}
	known := func(id string) bool {
		return id == "" || id == self || m.PeerName != nil && m.PeerName(id) != ""
	}
	if !known(req.Hub) || !known(req.Backup) {
		return HubState{}, fmt.Errorf("%w: choose paired devices", ErrBadRequest)
	}
	if req.Hub == "" {
		req.Backup = ""
	}
	if req.Backup != "" && req.Backup == req.Hub {
		return HubState{}, fmt.Errorf("%w: the backup must be another device than the Hub", ErrBadRequest)
	}
	set := m.Settings()
	set.Hub, set.HubBackup = req.Hub, req.Backup
	if err := m.SaveSettings(set); err != nil {
		return HubState{}, err
	}
	m.seatHub.mu.Lock()
	m.seatHub.fails, m.seatHub.down = 0, false
	m.seatHub.mu.Unlock()
	if !req.Announced && m.PeerJSON != nil && m.PeerIDs != nil {
		out := HubSet{Hub: req.Hub, Backup: req.Backup, Announced: true}
		for _, id := range m.PeerIDs() {
			go func(id string) {
				c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				_ = m.PeerJSON(c, id, http.MethodPost, Prefix+"/seat-hub", out, nil)
			}(id)
		}
	}
	m.wakeKeeper()
	return m.HubState(), nil
}

// runHub keeps the Hub's rules going until ctx ends: watches Hub reachability, hands newly
// signed-in seats to the Hub, mirrors recovery snapshots to the backup, and runs the
// event-driven token watcher (syncing credentials only when a token file changes, never
// polling every 5 seconds).
func (m *Manager) runHub(ctx context.Context) {
	go m.runTokenWatch(ctx)
	slow := time.NewTicker(hubEvery)
	defer slow.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-slow.C:
			if m.PeerJSON != nil {
				m.watchHub(ctx)
				m.handoverSeats(ctx)
				m.mirrorSeats(ctx)
				m.promoteWhileServing()
				m.tendLegacyBorrows(ctx)
			}
		}
	}
}

// hubDown reports whether the configured Hub currently appears unreachable.
func (m *Manager) hubDown() bool {
	m.seatHub.mu.Lock()
	defer m.seatHub.mu.Unlock()
	return m.seatHub.down
}

// tendLegacyBorrows only ticks non-assigned borrows from older peers that do not support
// Option 3 persistent seat ownership.
func (m *Manager) tendLegacyBorrows(ctx context.Context) {
	for _, provider := range loanProviders {
		for _, b := range m.heldBorrows(provider) {
			if !b.Assigned {
				m.tendHeld(ctx, b)
			}
		}
	}
}

// watchHub asks the Hub whether it is up, learns its backup, and without a Hub of its own
// adopts the one a paired Server Agent declares.
func (m *Manager) watchHub(ctx context.Context) {
	set := m.Settings()
	if set.Hub == "" {
		m.seatHub.mu.Lock()
		m.seatHub.adoptTick++
		due := m.seatHub.adoptTick%10 == 1
		m.seatHub.mu.Unlock()
		if !due || m.PeerIDs == nil || m.PeerKind == nil {
			return
		}
		for _, id := range m.PeerIDs() {
			if m.PeerKind(id) != "server" {
				continue
			}
			var st HubState
			c, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := m.PeerJSON(c, id, http.MethodGet, Prefix+"/seat-hub", nil, &st)
			cancel()
			if err == nil && st.Declared {
				set := m.Settings()
				if set.Hub == "" {
					set.Hub, set.HubBackup = id, backupID(st)
					_ = m.SaveSettings(set)
				}
				return
			}
		}
		return
	}
	if set.Hub == m.selfID() {
		return
	}
	var st HubState
	c, cancel := context.WithTimeout(ctx, 15*time.Second)
	err := m.PeerJSON(c, set.Hub, http.MethodGet, Prefix+"/seat-hub", nil, &st)
	cancel()
	m.seatHub.mu.Lock()
	if err != nil {
		m.seatHub.fails++
		if m.seatHub.fails >= hubDownAfter {
			m.seatHub.down = true
		}
		m.seatHub.mu.Unlock()
		return
	}
	m.seatHub.fails, m.seatHub.down = 0, false
	m.seatHub.mu.Unlock()
	if want := backupID(st); want != set.HubBackup && st.Declared {
		set.HubBackup = want
		_ = m.SaveSettings(set)
	}
	// Hub is reachable: reconcile ownership (retiring any seat taken while offline) and
	// flush any dirty tokens whose earlier sync failed while offline.
	m.flushProfileDeletes(ctx)
	m.flushSeatDeletes(ctx)
	m.reconcileOwnedSeats(ctx)
	m.reportSeatChats(ctx)
	m.syncDirtySeats(ctx)
	m.syncHubProfileGroups(ctx)
	m.syncWithServerPeriodic(ctx)
}

func backupID(st HubState) string {
	if st.Backup == nil {
		return ""
	}
	return st.Backup.ID
}

// handoverSeats gives the Hub every Covey-held sign-in this device holds (a new "+ Seat", or
// one that was busy last time): the Hub is the only owner and lender.
func (m *Manager) handoverSeats(ctx context.Context) {
	if !m.onHubPolicy() {
		return
	}
	hub := m.hubID()
	for _, provider := range movableProviders {
		for _, name := range m.coveySignins(provider) {
			if m.signedOut(provider, name) || !m.isCoveySignin(provider, name) ||
				m.seatDeleted(m.seatMetas()[leaseKey(provider, name)].ID) {
				continue
			}
			if _, moving := m.pendingMoves()[leaseKey(provider, name)]; moving {
				continue
			}
			m.lendMu.Lock()
			lent := m.leases()[leaseKey(provider, name)].active()
			m.lendMu.Unlock()
			if lent || m.signinBusy(provider, name, m.loanDir(provider, name)) {
				continue
			}
			c, cancel := context.WithTimeout(ctx, lendTakeWait)
			if _, _, err := m.handoverToHub(c, provider, name, hub); err != nil && !errors.Is(err, ErrBusy) {
				line, _ := json.Marshal(map[string]any{"seat_handover_error": err.Error(), "provider": provider, "account": name})
				fmt.Fprintln(os.Stderr, string(line))
			}
			cancel()
		}
	}
}

// Register the recovery copy through the existing parked transfer. On a Hub
// that supports assignments the signing device immediately owns the active copy
// for all four providers (Claude Code, Codex, Qwen, Antigravity).
func (m *Manager) handoverToHub(ctx context.Context, provider, name, hub string) (SeatReceipt, Borrow, error) {
	var st HubState
	if hub == m.hubSetting() && m.PeerJSON != nil {
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		_ = m.PeerJSON(probe, hub, http.MethodGet, Prefix+"/seat-hub", nil, &st)
		cancel()
	}
	rc, err := m.MoveSeat(ctx, provider, name, hub)
	if err != nil || !st.Declared || !st.Assignments {
		return rc, Borrow{}, err
	}
	b, err := m.acquireSignin(ctx, Borrow{Provider: provider, Name: rc.Name, Peer: hub, Assign: true})
	return rc, b, err
}

// flushOwnedSeats pushes any updated owned-seat tokens to the Hub on orderly shutdown
// while preserving local ownership across quick restarts (an offline device's seats can
// still be claimed from the Hub's synced recovery copy if another device needs them).
func (m *Manager) flushOwnedSeats() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m.syncChangedSeats(ctx)
}

// An orderly agent shutdown can prove that its seat is idle and give the Hub
// the newest copy. A crash or partition leaves the assignment in force.
func (m *Manager) parkAssignedSeats() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, provider := range loanProviders {
		for _, b := range m.heldBorrows(provider) {
			if b.Assigned && ctx.Err() == nil {
				_ = m.releaseSignin(ctx, b.Provider, b.Local, b.ID)
			}
		}
	}
}

// tendHeldBorrows pushes a borrowed seat's refreshed tokens to its lender at once and, on a
// device that follows the Hub, gives the seat back after it has been idle: at once when its
// access token has more than 15 minutes and its refresh token more than a day left (when
// they are known), otherwise after an hour of idleness.
func (m *Manager) tendHeldBorrows(ctx context.Context) {
	for _, provider := range loanProviders {
		for _, b := range m.heldBorrows(provider) {
			m.tendHeld(ctx, b)
		}
	}
}

func (m *Manager) tendHeld(ctx context.Context, b heldBorrow) {
	dir := m.heldBorrowDir(b)
	if fileExists(filepath.Join(dir, returningSignin)) {
		if b.Assigned {
			_ = m.releaseSignin(ctx, b.Provider, b.Local, b.ID)
		}
		return
	}
	if !b.Ready {
		return
	}
	m.syncHeldSeat(ctx, b)
	// The lender cannot read this seat's limits itself (a Server Agent runs no agent program):
	// tell it what this device read.
	_ = m.reportHeldQuota(ctx, b, false)
	if b.Assigned || !m.onHubPolicy() || b.Peer != m.hubID() {
		return
	}
	data, err := readLoanCredential(filepath.Join(dir, b.credential()))
	if err != nil || len(data) == 0 {
		return
	}
	key := leaseKey(b.Provider, b.Local)
	now := time.Now()
	if m.signinBusy(b.Provider, b.Local, dir) {
		m.seatHub.mu.Lock()
		if m.seatHub.heldIdle == nil {
			m.seatHub.heldIdle = map[string]time.Time{}
		}
		m.seatHub.heldIdle[key] = now
		m.seatHub.mu.Unlock()
		return
	}
	m.seatHub.mu.Lock()
	if m.seatHub.heldIdle == nil {
		m.seatHub.heldIdle = map[string]time.Time{}
	}
	since, seen := m.seatHub.heldIdle[key]
	if !seen {
		since = now
		m.seatHub.heldIdle[key] = now
	}
	m.seatHub.mu.Unlock()
	idle := now.Sub(since)
	if idle < borrowIdle || !seatHealthy(expiryOf(b.Provider, data), now) && idle < hubForceReturn {
		return
	}
	if err := m.returnSignin(ctx, b.Provider, b.Local); err == nil {
		m.seatHub.mu.Lock()
		delete(m.seatHub.heldPushed, key)
		delete(m.seatHub.heldIdle, key)
		m.seatHub.mu.Unlock()
	}
}

// seatHealthy reports whether a seat's tokens still last: the access token more than 15
// minutes, the refresh token more than a day. A lifetime a sign-in does not state is fine.
func seatHealthy(e tokenExpiry, now time.Time) bool {
	if e.Access > 0 && time.Unix(e.Access, 0).Sub(now) <= hubAccessHealthy {
		return false
	}
	return e.Refresh <= 0 || time.Unix(e.Refresh, 0).Sub(now) > hubRefreshHealthy
}

// syncHold is the lender's side of a borrower's refreshed tokens: the parked copy it keeps is
// replaced, so a return (or a Hub backup) starts from the newest tokens.
func (m *Manager) syncHold(provider, name, parked, file string, assigned bool, req LendRequest) error {
	if !validLoanCredential(provider, file, req.Credentials) {
		return fmt.Errorf("%w: invalid sign-in file", ErrBadRequest)
	}
	cur, sealed, err := m.readRecovery(parked)
	if err != nil {
		return err
	}
	if bytes.Equal(cur, req.Credentials) && (!assigned || sealed) {
		return nil
	}
	write := storeBorrowFile
	if assigned {
		write = m.writeRecovery
	}
	if err := write(parked, req.Credentials); err != nil {
		return err
	}
	m.wakeKeeper()
	return nil
}

// SeatMirror is the Hub's copy of its seats for its backup device.
type SeatMirror struct {
	Seats        []SeatTransfer `json:"seats"`
	RecoveryOnly bool           `json:"recovery_only,omitempty"`
}

func (m *Manager) mirrorFile() string {
	return filepath.Join(m.State, "agentchat", "hub-mirror.json")
}

// mirrorSeats sends the backup a copy of every seat the Hub holds (live or parked while lent
// out), whenever one changed. The copies are kept aside, never used, unless the Hub is down.
func (m *Manager) mirrorSeats(ctx context.Context) {
	set := m.Settings()
	if set.Hub == "" || set.Hub != m.selfID() || set.HubBackup == "" || m.PeerJSON == nil {
		return
	}
	out := SeatMirror{RecoveryOnly: m.assignmentHub()}
	if out.RecoveryOnly {
		// An older backup would promote the copies based on a network timeout.
		var backup HubState
		c, cancel := context.WithTimeout(ctx, lendTakeWait)
		err := m.PeerJSON(c, set.HubBackup, http.MethodGet, Prefix+"/seat-hub", nil, &backup)
		cancel()
		if err != nil {
			return
		}
		if !backup.RecoveryMirror {
			// Clear any earlier snapshots this backup could otherwise promote.
			c, cancel := context.WithTimeout(ctx, lendTakeWait)
			_ = m.PeerJSON(c, set.HubBackup, http.MethodPost, Prefix+"/seat-hub/mirror", SeatMirror{}, &struct{}{})
			cancel()
			return
		}
	}
	h := sha256.New()
	for _, provider := range movableProviders {
		for _, name := range m.coveySignins(provider) {
			cred, parked, file := m.seatPaths(provider, name)
			data, err := readLoanCredential(cred)
			if err != nil {
				if data, _, err = m.readRecovery(parked); err != nil {
					continue
				}
			}
			cleaned, ok := cleanLoanCredential(provider, file, data)
			if !ok {
				continue
			}
			data = cleaned
			meta := m.seatMetas()[leaseKey(provider, name)]
			t := SeatTransfer{Provider: provider, Name: name, Account: firstNonEmpty(meta.Account, name),
				SeatID: meta.ID, Credential: file, Credentials: data}
			var reported int64
			if rep, ok := m.seatQuotas()[leaseKey(provider, name)]; ok {
				q := rep.Quota
				t.Quota, reported = &q, q.Updated
			}
			out.Seats = append(out.Seats, t)
			fmt.Fprintf(h, "%s\x00%s\x00%x\x00%d\x00", provider, name, sha256.Sum256(data), reported)
		}
	}
	sum := fmt.Sprintf("%s|%x", set.HubBackup, h.Sum(nil))
	m.seatHub.mu.Lock()
	same := m.seatHub.mirrored == sum
	m.seatHub.mu.Unlock()
	if same {
		return
	}
	c, cancel := context.WithTimeout(ctx, lendTakeWait)
	defer cancel()
	if err := m.PeerJSON(c, set.HubBackup, http.MethodPost, Prefix+"/seat-hub/mirror", out, &struct{}{}); err == nil {
		m.seatHub.mu.Lock()
		m.seatHub.mirrored = sum
		m.seatHub.mu.Unlock()
	}
}

// ReceiveMirror keeps the Hub's copies of its seats aside on the backup (only from the Hub).
func (m *Manager) ReceiveMirror(peer string, in SeatMirror) error {
	set := m.Settings()
	if peer == "" || peer != set.Hub || set.HubBackup != m.selfID() {
		return fmt.Errorf("%w: only the Hub copies its seats to its backup", ErrBadRequest)
	}
	for _, t := range in.Seats {
		file := loanFilename(t.Provider, t.Credential)
		if !loginNameRE.MatchString(t.Name) || file == "" || !validLoanCredential(t.Provider, file, t.Credentials) {
			return fmt.Errorf("%w: invalid seat copy", ErrBadRequest)
		}
	}
	m.borrowActionMu.Lock()
	defer m.borrowActionMu.Unlock()
	if in.RecoveryOnly {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		return m.writeRecovery(m.mirrorFile(), data)
	}
	return storeBorrowRecord(m.mirrorFile(), in)
}

// promoteMirror installs the Hub's seat copies as sign-ins here while this backup serves, so
// they can be lent. A seat whose name is already used here is left alone. It reports how many
// it installed.
func (m *Manager) promoteMirror() int {
	var in SeatMirror
	data, _, err := m.readRecovery(m.mirrorFile())
	if err != nil || json.Unmarshal(data, &in) != nil {
		return 0
	}
	if in.RecoveryOnly {
		return 0
	}
	m.borrowActionMu.Lock()
	defer m.borrowActionMu.Unlock()
	n := 0
	for _, t := range in.Seats {
		if m.seatNameTaken(t.Provider, t.Name) || m.seatDeleted(t.SeatID) {
			continue
		}
		path := m.agyKeyringFile(t.Name)
		if t.Provider != "agy" {
			path = filepath.Join(m.signinDir(t.Provider, t.Name), loanFilename(t.Provider, t.Credential))
		}
		if storeBorrowFile(path, t.Credentials) != nil {
			continue
		}
		_ = m.setSeat(t.Provider, t.Name, seatMeta{Account: firstNonEmpty(t.Account, t.Name), ID: t.SeatID})
		if t.Quota != nil {
			_ = m.storeSeatQuota(t.Provider, t.Name, "", "", *t.Quota)
		}
		n++
	}
	if n > 0 {
		m.wakeKeeper()
	}
	return n
}

// promoteWhileServing installs the Hub's seat copies once per outage on the backup that now
// serves, and forgets that it did when the Hub is back (the seats then go home through
// handoverSeats, newest tokens included).
func (m *Manager) promoteWhileServing() {
	set := m.Settings()
	serving := set.Hub != "" && set.Hub != m.selfID() && set.HubBackup == m.selfID() && m.hubID() == m.selfID()
	m.seatHub.mu.Lock()
	done := m.seatHub.promoted
	m.seatHub.promoted = serving
	m.seatHub.mu.Unlock()
	if serving && !done {
		m.promoteMirror()
	}
}
