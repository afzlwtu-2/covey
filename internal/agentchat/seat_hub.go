// The Hub: the one device (a Server Agent when there is one) that owns and lends the owner's agent seats; every other device only borrows, hands new seats to it, gives borrowed seats back when idle and pushes refreshed tokens to it at once; an optional backup device takes over while the Hub is down.
package agentchat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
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
	// heldPushed is the hash of the credentials last sent to the Hub per borrowed seat;
	// heldIdle is when each borrowed seat was last seen in use.
	heldPushed map[string][32]byte
	heldIdle   map[string]time.Time
	adoptTick  int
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

// runHub keeps the Hub's rules going until ctx ends: it watches the Hub, hands new seats to
// it, gives idle borrowed seats back and pushes refreshed tokens to it.
func (m *Manager) runHub(ctx context.Context) {
	slow := time.NewTicker(hubEvery)
	fast := time.NewTicker(heldEvery)
	defer slow.Stop()
	defer fast.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-slow.C:
			if m.PeerJSON != nil {
				m.watchHub(ctx)
				m.handoverSeats(ctx)
			}
		case <-fast.C:
			if m.PeerJSON != nil {
				m.tendHeldBorrows(ctx)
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
			if m.signedOut(provider, name) || !m.isCoveySignin(provider, name) {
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
			_, _ = m.MoveSeat(c, provider, name, hub)
			cancel()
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
	if !b.Ready || fileExists(filepath.Join(dir, returningSignin)) {
		return
	}
	data, err := readLoanCredential(filepath.Join(dir, b.credential()))
	if err != nil || len(data) == 0 {
		return
	}
	key := leaseKey(b.Provider, b.Local)
	sum := sha256.Sum256(data)
	m.seatHub.mu.Lock()
	if m.seatHub.heldPushed == nil {
		m.seatHub.heldPushed, m.seatHub.heldIdle = map[string][32]byte{}, map[string]time.Time{}
	}
	pushed, ok := m.seatHub.heldPushed[key]
	if !ok {
		pushed = b.Original
	}
	m.seatHub.mu.Unlock()
	if sum != pushed {
		path := Prefix + "/signins/" + b.Provider + "/" + b.Name + "/lend"
		c, cancel := context.WithTimeout(ctx, lendTakeWait)
		err := m.PeerJSON(c, b.Peer, http.MethodPost, path, LendRequest{Action: "sync-hold", Lease: b.ID, Credentials: data}, &LendReply{})
		cancel()
		if err == nil {
			m.seatHub.mu.Lock()
			m.seatHub.heldPushed[key] = sum
			m.seatHub.mu.Unlock()
		}
	}
	if !m.onHubPolicy() || b.Peer != m.hubID() {
		return
	}
	now := time.Now()
	if m.signinBusy(b.Provider, b.Local, dir) {
		m.seatHub.mu.Lock()
		m.seatHub.heldIdle[key] = now
		m.seatHub.mu.Unlock()
		return
	}
	m.seatHub.mu.Lock()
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
func (m *Manager) syncHold(provider, name, parked, file string, req LendRequest) error {
	if !validLoanCredential(provider, file, req.Credentials) {
		return fmt.Errorf("%w: invalid sign-in file", ErrBadRequest)
	}
	cur, err := readLoanCredential(parked)
	if err != nil {
		return err
	}
	if bytes.Equal(cur, req.Credentials) {
		return nil
	}
	if err := storeBorrowFile(parked, req.Credentials); err != nil {
		return err
	}
	m.wakeKeeper()
	return nil
}
