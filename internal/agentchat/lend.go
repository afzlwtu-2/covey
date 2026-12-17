// Lending a sign-in between the owner's devices (any signed-in seat, to any paired device whose access allows agents): the lender hands a Claude Code or Codex sign-in to one paired device at a time under a lease, stops using it locally meanwhile, and gets the refreshed credentials back on every renewal and on return — what `ch run` does between two laptops, over Covey's own mTLS links.
package agentchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Lease timings: a borrower renews while it uses the sign-in and returns it once idle. A
// lease that is not renewed lapses, and the lender may use the sign-in again with the last
// credentials the borrower sent.
var (
	leaseTTL     = 10 * time.Minute
	leaseRenew   = time.Minute
	borrowIdle   = 3 * time.Minute
	lendTakeWait = 20 * time.Second
)

// Borrow is a sign-in this device borrows from a paired device.
type Borrow struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`      // the sign-in's name on the lender
	Peer     string `json:"peer"`      // the lender's device ID
	PeerName string `json:"peer_name"` // for display
	Local    string `json:"local"`     // the account name here ("work-laptop")
	Force    bool   `json:"force,omitempty"`
	Assign   bool   `json:"assign,omitempty"` // a Hub seat that stays here until another device needs it
}

// Lease is a lender's record of who holds a sign-in.
type Lease struct {
	ID         string `json:"id"`
	Holder     string `json:"holder"`
	HolderName string `json:"holder_name,omitempty"`
	Since      int64  `json:"since"`
	Expires    int64  `json:"expires"`
	Credential string `json:"credential,omitempty"`
	OwnerDir   string `json:"owner_dir,omitempty"`
	Persistent bool   `json:"persistent,omitempty"`
	Returning  bool   `json:"returning,omitempty"`
	Key        string `json:"key,omitempty"`
	Given      bool   `json:"given,omitempty"` // the borrower kept it (seat_move.go)
	Assigned   bool   `json:"assigned,omitempty"`
}

func (l Lease) active() bool {
	return l.ID != "" && (l.Persistent || time.Now().Unix() <= l.Expires)
}

// LendRequest is what a borrower sends to the lender.
type LendRequest struct {
	Action      string           `json:"action"` // take, renew, return, hold, release-hold, give, sync-hold, report-quota
	Lease       string           `json:"lease,omitempty"`
	Credentials []byte           `json:"credentials,omitempty"` // the borrower's current copy (renew, return)
	Warmup      map[string]int64 `json:"warmup,omitempty"`
	Force       bool             `json:"force,omitempty"`
	Assign      bool             `json:"assign,omitempty"`
	Window      string           `json:"window,omitempty"`
	// Quota is the limits reading the borrower made of this seat (report-quota, and sent along
	// with release-hold): a lender that runs no agent program (the Hub) keeps and serves it.
	Quota *Quota `json:"quota,omitempty"`
}

// LendReply is the lender's answer.
type LendReply struct {
	Lease       string           `json:"lease,omitempty"`
	Expires     int64            `json:"expires,omitempty"`
	Credential  string           `json:"credential,omitempty"`
	Credentials []byte           `json:"credentials,omitempty"` // take only
	Warmup      map[string]int64 `json:"warmup,omitempty"`
	Known       *KnownModels     `json:"known,omitempty"`
	// Account and SeatID name the seat (hold and give), so the borrower groups it.
	Account       string `json:"account,omitempty"`
	SeatID        string `json:"seat_id,omitempty"`
	Home          string `json:"home,omitempty"`
	Assigned      bool   `json:"assigned,omitempty"`
	WarmupGranted bool   `json:"warmup_granted,omitempty"`
}

// Lendable is one sign-in a device offers to lend.
type Lendable struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Label    string `json:"label,omitempty"`
	LentTo   string `json:"lent_to,omitempty"`
	CanHold  bool   `json:"can_hold,omitempty"`
}

func leaseKey(provider, name string) string {
	if name == "" && slices.Contains(loanProviders, loginFamily(provider)) {
		name = defaultLoanProfile
	}
	return loginFamily(provider) + "/" + name
}

func (m *Manager) leasesFile() string {
	return filepath.Join(m.State, "agentchat", "signins", "leases.json")
}

func (m *Manager) leases() map[string]Lease {
	l := map[string]Lease{}
	readJSON(m.leasesFile(), &l)
	return l
}

// canLend reports whether this device may lend a sign-in to the owner's paired devices: any
// signed-in seat it holds (owner, 2026-12-16: no per-seat "Lend to my devices" switch). Who may
// borrow is decided before the request gets here: the server passes on only paired devices
// whose access allows agents ("Terminal and commands"). A signed-out sign-in (no credentials,
// or its last limits read said it must sign in again) is no seat and cannot be lent, and a
// seat moving to another device is not lent meanwhile.
func (m *Manager) canLend(provider, name string) bool {
	if !m.mayLend() {
		return false // a Hub owns the seats; this device only borrows (seat_hub.go)
	}
	if _, moving := m.pendingMoves()[leaseKey(provider, name)]; moving {
		return false
	}
	if !m.canOfferLoan(provider, name) && !(slices.Contains(signinAgents, provider) && m.isCoveySignin(provider, name)) {
		return false
	}
	return !m.signedOut(provider, name)
}

// signedOut reports whether the last limits read found a sign-in that must sign in again.
func (m *Manager) signedOut(provider, name string) bool {
	m.quotaMu.Lock()
	defer m.quotaMu.Unlock()
	q, ok := m.quotas[accountKey(provider, name)]
	return ok && signInError(q.Error)
}

// lendKeys are the sign-ins this device can lend now (agent/name, ~default for the default
// sign-in): its own sign-ins, Covey's, extra logins with their own folder and seats lent out
// now. The default sign-in is offered only where the Agents tab lists it (not when it
// repeats another listed sign-in), so one token is never offered twice.
func (m *Manager) lendKeys() []string {
	set := m.Settings()
	leases := m.leases()
	var keys []string
	for _, p := range loanProviders {
		names := slices.Clone(m.coveySignins(p))
		for _, l := range m.logins(set) {
			if l.Provider == p && !slices.Contains(names, l.Name) {
				names = append(names, l.Name)
			}
		}
		for key, l := range leases {
			if family, name, ok := strings.Cut(key, "/"); ok && family == p && l.Persistent &&
				name != defaultLoanProfile && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		if leases[leaseKey(p, "")].active() || !m.hideDefault(p, names) {
			names = append([]string{""}, names...)
		}
		for _, n := range names {
			if k := leaseKey(p, n); !slices.Contains(keys, k) && m.canLend(p, n) {
				keys = append(keys, k)
			}
		}
	}
	return keys
}

// lentTo names the device holding a sign-in now ("" when it is here).
func (m *Manager) lentTo(provider, name string) string {
	m.lendMu.Lock()
	defer m.lendMu.Unlock()
	l, ok := m.leases()[leaseKey(provider, name)]
	if !ok || !l.active() {
		return ""
	}
	return firstNonEmpty(l.HolderName, l.Holder)
}

// Lendables lists the sign-ins this device lends and who holds each.
func (m *Manager) Lendables() []Lendable {
	out := []Lendable{}
	for _, k := range m.lendKeys() {
		provider, name, _ := strings.Cut(k, "/")
		out = append(out, Lendable{Provider: provider, Name: name, Label: borrowLabel(name), LentTo: m.lentTo(provider, name), CanHold: true})
	}
	return out
}

// Lend answers a borrower. peer is the calling device (never empty: only paired devices borrow).
func (m *Manager) Lend(provider, name, peer, peerName string, req LendRequest) (LendReply, error) {
	key := leaseKey(provider, name)
	if peer == "" {
		return LendReply{}, fmt.Errorf("%w: only a paired device borrows a sign-in", ErrBadRequest)
	}
	if slices.Contains([]string{"hold", "release-hold", "give", "sync-hold", "report-quota", "warmup-claim"}, req.Action) {
		return m.holdLend(provider, name, peer, peerName, req)
	}
	if !slices.Contains(signinAgents, provider) {
		return LendReply{}, fmt.Errorf("%w: use explicit checkout and return for this agent", ErrBadRequest)
	}
	// A new loan needs a signed-in seat; a running one renews and returns while its files last.
	if req.Action == "take" && !m.canLend(provider, name) || !m.isCoveySignin(provider, name) {
		return LendReply{}, fmt.Errorf("%w: this device does not lend %s", ErrBadRequest, key)
	}
	cred := filepath.Join(m.signinDir(provider, name), signinCredential(provider))
	m.lendMu.Lock()
	defer m.lendMu.Unlock()
	leases := m.leases()
	cur := leases[key]
	if cur.Persistent {
		return LendReply{}, fmt.Errorf("%w: %s is held until the borrower returns it", ErrBusy, key)
	}
	held := cur.active()
	now := time.Now()
	switch req.Action {
	case "take":
		if held && cur.Holder != peer {
			return LendReply{}, fmt.Errorf("%w: %s is lent to %s", ErrBusy, key, firstNonEmpty(cur.HolderName, cur.Holder))
		}
		if busy := m.localUse(provider, name); busy != "" {
			return LendReply{}, fmt.Errorf("%w: %s", ErrBusy, busy)
		}
		b, err := os.ReadFile(cred)
		if err != nil {
			return LendReply{}, err
		}
		if !held {
			cur = Lease{ID: newID(), Holder: peer, HolderName: peerName, Since: now.Unix()}
		}
		cur.Expires = now.Add(leaseTTL).Unix()
		leases[key] = cur
		writeJSON(m.leasesFile(), leases)
		return LendReply{Lease: cur.ID, Expires: cur.Expires, Credentials: b, Known: m.knownForAccount(provider, name)}, nil
	case "renew", "return":
		if !held || cur.ID != req.Lease || cur.Holder != peer {
			return LendReply{}, fmt.Errorf("%w: the lease on %s has ended", ErrConflict, key)
		}
		if len(req.Credentials) > 0 {
			if !json.Valid(req.Credentials) {
				return LendReply{}, fmt.Errorf("%w: the credentials are not JSON", ErrBadRequest)
			}
			if err := writeAtomic(cred, req.Credentials); err != nil {
				return LendReply{}, err
			}
		}
		if req.Action == "return" {
			delete(leases, key)
			writeJSON(m.leasesFile(), leases)
			return LendReply{}, nil
		}
		cur.Expires = now.Add(leaseTTL).Unix()
		leases[key] = cur
		writeJSON(m.leasesFile(), leases)
		return LendReply{Lease: cur.ID, Expires: cur.Expires}, nil
	}
	return LendReply{}, fmt.Errorf("%w: action is take, renew or return", ErrBadRequest)
}

// TakeBack ends a lease on this device's sign-in at once. The borrower's newer credentials, if
// it refreshed them since its last renewal, are lost, and the sign-in may need signing in again.
func (m *Manager) TakeBack(provider, name string) error {
	m.lendMu.Lock()
	defer m.lendMu.Unlock()
	leases := m.leases()
	key := leaseKey(provider, name)
	if leases[key].Persistent {
		return fmt.Errorf("%w: return this sign-in from the borrowing device", ErrBusy)
	}
	delete(leases, key)
	writeJSON(m.leasesFile(), leases)
	return nil
}

// localUse says why this device is using a sign-in now ("" when it is not).
func (m *Manager) localUse(provider, name string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		info := s.Info()
		if info.Live && loginFamily(info.Provider) == loginFamily(provider) && info.Account == name {
			return "a chat here is using it (" + clipN(info.Title, 40) + ")"
		}
	}
	return ""
}

// checkNotLent refuses to run a sign-in that another device holds.
func (m *Manager) checkNotLent(provider, name string) error {
	if p, ok := m.pendingMoves()[leaseKey(provider, name)]; ok {
		return fmt.Errorf("%w: %s · %s is moving to %s and is not used here meanwhile", ErrBusy,
			loginFamily(provider), firstNonEmpty(name, "Default"), firstNonEmpty(p.ToName, p.To))
	}
	if to := m.lentTo(provider, name); to != "" {
		return fmt.Errorf("%w: %s · %s is lent to %s; it comes back when that device is done, or take it back in Accounts",
			ErrBadRequest, loginFamily(provider), firstNonEmpty(name, "Default"), to)
	}
	return nil
}

// ---- borrowing ----

type borrowRun struct {
	lease   string
	expires time.Time
	pushed  []byte    // the credentials the lender has
	used    time.Time // the last time a chat here used it
}

func (m *Manager) borrowed(provider, local string) *Borrow {
	if b := m.heldBorrow(provider, local); b != nil {
		return &b.Borrow
	}
	for _, b := range m.Settings().Borrow {
		if loginFamily(b.Provider) == loginFamily(provider) && b.Local == local {
			return &b
		}
	}
	return nil
}

func (m *Manager) borrowDir(b Borrow) string {
	return filepath.Join(m.State, "agentchat", "borrowed", loginFamily(b.Provider), b.Local)
}

// borrowEnv takes (or keeps) the lease on a borrowed sign-in and returns the environment that
// runs the agent with it.
func (m *Manager) borrowEnv(ctx context.Context, b Borrow) (map[string]string, error) {
	if m.PeerJSON == nil {
		return nil, fmt.Errorf("%w: this Covey cannot reach paired devices", ErrBadRequest)
	}
	key := leaseKey(b.Provider, b.Local)
	dir := m.borrowDir(b)
	cred := filepath.Join(dir, signinCredential(b.Provider))
	m.lendMu.Lock()
	r := m.borrows[key]
	m.lendMu.Unlock()
	if r == nil || time.Now().After(r.expires) {
		tctx, cancel := context.WithTimeout(ctx, lendTakeWait)
		defer cancel()
		var rep LendReply
		path := Prefix + "/signins/" + loginFamily(b.Provider) + "/" + b.Name + "/lend"
		if err := m.PeerJSON(tctx, b.Peer, "POST", path, LendRequest{Action: "take"}, &rep); err != nil {
			return nil, fmt.Errorf("could not borrow %s · %s from %s: %w", loginFamily(b.Provider), b.Name, b.PeerName, err)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		if err := writeAtomic(cred, rep.Credentials); err != nil {
			return nil, err
		}
		if rep.Known != nil {
			m.seedKnownModels(loginFamily(b.Provider), b.Local, *rep.Known)
		}
		r = &borrowRun{lease: rep.Lease, expires: time.Unix(rep.Expires, 0), pushed: rep.Credentials}
	}
	r.used = time.Now()
	m.lendMu.Lock()
	if m.borrows == nil {
		m.borrows = map[string]*borrowRun{}
	}
	m.borrows[key] = r
	m.lendMu.Unlock()
	m.saveBorrows()
	switch loginFamily(b.Provider) {
	case "claude":
		return map[string]string{"CLAUDE_SECURESTORAGE_CONFIG_DIR": dir}, nil
	case "codex":
		if err := linkShared(m.sharedCodexHome(), dir); err != nil {
			return nil, err
		}
		return map[string]string{"CODEX_HOME": dir, "CODEX_SQLITE_HOME": m.sharedCodexHome()}, nil
	}
	return nil, fmt.Errorf("%w: %s sign-ins cannot be borrowed", ErrBadRequest, b.Provider)
}

func (m *Manager) borrowsFile() string {
	return filepath.Join(m.State, "agentchat", "borrowed", "leases.json")
}

type savedBorrow struct {
	Lease   string `json:"lease"`
	Expires int64  `json:"expires"`
}

func (m *Manager) saveBorrows() {
	m.lendMu.Lock()
	out := map[string]savedBorrow{}
	for k, r := range m.borrows {
		out[k] = savedBorrow{Lease: r.lease, Expires: r.expires.Unix()}
	}
	m.lendMu.Unlock()
	writeJSON(m.borrowsFile(), out)
}

// loadBorrows picks up leases an earlier run held, so they are renewed or returned.
func (m *Manager) loadBorrows() {
	saved := map[string]savedBorrow{}
	readJSON(m.borrowsFile(), &saved)
	m.lendMu.Lock()
	defer m.lendMu.Unlock()
	if m.borrows == nil {
		m.borrows = map[string]*borrowRun{}
	}
	for k, s := range saved {
		m.borrows[k] = &borrowRun{lease: s.Lease, expires: time.Unix(s.Expires, 0), used: time.Now()}
	}
}

// tendBorrows renews the borrowed sign-ins chats use, sending the lender the current
// credentials, and returns the ones idle for borrowIdle.
func (m *Manager) tendBorrows(ctx context.Context) {
	m.lendMu.Lock()
	keys := make([]string, 0, len(m.borrows))
	for k := range m.borrows {
		keys = append(keys, k)
	}
	m.lendMu.Unlock()
	for _, key := range keys {
		provider, local, _ := strings.Cut(key, "/")
		b := m.borrowed(provider, local)
		m.lendMu.Lock()
		r := m.borrows[key]
		m.lendMu.Unlock()
		if r == nil {
			continue
		}
		if b == nil {
			m.dropBorrow(key, "")
			continue
		}
		cred := filepath.Join(m.borrowDir(*b), signinCredential(provider))
		cur, _ := os.ReadFile(cred)
		inUse := m.localUse(provider, local) != ""
		if inUse {
			r.used = time.Now()
		}
		action := "renew"
		if !inUse && time.Since(r.used) > borrowIdle {
			action = "return"
		} else if time.Until(r.expires) > leaseTTL-leaseRenew && bytes.Equal(cur, r.pushed) {
			continue // renewed recently and nothing new to send
		}
		req := LendRequest{Action: action, Lease: r.lease}
		if len(cur) > 0 && !bytes.Equal(cur, r.pushed) || action == "return" {
			req.Credentials = cur
		}
		var rep LendReply
		path := Prefix + "/signins/" + loginFamily(b.Provider) + "/" + b.Name + "/lend"
		cctx, cancel := context.WithTimeout(ctx, lendTakeWait)
		err := m.PeerJSON(cctx, b.Peer, "POST", path, req, &rep)
		cancel()
		switch {
		case err != nil && errors.Is(err, ErrConflict) || err != nil && strings.Contains(err.Error(), "has ended"):
			m.dropBorrow(key, cred) // the lender took it back
		case err != nil:
			line, _ := json.Marshal(map[string]string{"borrow": key, "action": action, "error": err.Error()})
			fmt.Fprintln(os.Stderr, string(line))
		case action == "return":
			m.dropBorrow(key, cred)
		default:
			m.lendMu.Lock()
			r.expires, r.pushed = time.Unix(rep.Expires, 0), cur
			m.lendMu.Unlock()
		}
	}
	m.saveBorrows()
}

// dropBorrow forgets a lease and removes the borrowed credentials.
func (m *Manager) dropBorrow(key, cred string) {
	m.lendMu.Lock()
	delete(m.borrows, key)
	m.lendMu.Unlock()
	if cred != "" {
		_ = os.Remove(cred)
	}
}

// runBorrows tends borrowed sign-ins until ctx ends, then returns the idle ones it can.
func (m *Manager) runBorrows(ctx context.Context) {
	m.loadBorrows()
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if m.PeerJSON != nil {
				m.tendBorrows(ctx)
				m.retryMoves(ctx)
			}
		}
	}
}
