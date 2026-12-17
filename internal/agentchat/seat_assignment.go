// Hub seat ownership: Option 3 direct device ownership for all four providers (Claude Code, Codex, Qwen, Antigravity) with idle handoff, offline takeover from synced recovery copies, returning-device reconciliation, and Hub-coordinated limits and 5-hour warm-ups.
package agentchat

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// releaseProbeWait bounds how long the Hub waits for a current owner to answer a release
// request before treating that device as offline and handing over from the synced copy.
var releaseProbeWait = 8 * time.Second

func (m *Manager) assignmentHub() bool {
	self := m.selfID()
	return self != "" && m.hubSetting() == self && m.custodyOnly()
}

// All four providers (Claude Code, Codex, Qwen, Antigravity) share the same Option 3
// device ownership model when served by a custody-only Hub.
func (m *Manager) assignsSeats(provider string) bool {
	return m.assignmentHub() && slices.Contains(loanProviders, loginFamily(provider))
}

type hubSeatRequest struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Account  string `json:"account,omitempty"`
	Lease    string `json:"lease,omitempty"`
	Window   string `json:"window,omitempty"`
}

type hubSeatReading struct {
	Held     bool   `json:"held"`
	Offline  bool   `json:"offline,omitempty"`
	FreeSeat string `json:"free_seat,omitempty"`
	By       string `json:"by,omitempty"`
	ByName   string `json:"by_name,omitempty"`
	Quota    Quota  `json:"quota"`
}

type seatOwnerInfo struct {
	Holder     string `json:"holder"`
	HolderName string `json:"holder_name,omitempty"`
	Lease      string `json:"lease"`
	SeatID     string `json:"seat_id,omitempty"`
	Account    string `json:"account,omitempty"`
}

// Reopen a saved chat using its stable local alias if that seat has left this
// device. Background quota and terminal commands do not silently take it.
func (m *Manager) reacquireChatSeat(ctx context.Context, provider, local string) error {
	family := loginFamily(provider)
	if local == "" || !loginNameRE.MatchString(local) ||
		!slices.Contains(loanProviders, family) {
		return nil
	}
	var previous Borrow
	readJSON(filepath.Join(m.heldBorrowRoot(), family, local, "assignment.json"), &previous)
	if !previous.Assign || previous.Local != local || previous.Provider != family ||
		previous.Peer == "" || previous.Peer != m.hubSetting() {
		return nil
	}
	if m.PeerJSON != nil {
		m.reconcileOwnedSeats(ctx)
	}
	b := m.heldBorrow(provider, local)
	if b != nil && b.Ready {
		return nil
	}
	held, err := m.acquireSignin(ctx, previous)
	if err == nil && held.Local != local {
		return ErrConflict
	}
	return err
}

func isPeerBusy(err error) bool {
	if errors.Is(err, ErrBusy) {
		return true
	}
	var c interface{ APICode() string }
	return errors.As(err, &c) && c.APICode() == "signin_busy"
}

func isPeerLeaseEnded(err error) bool {
	if errors.Is(err, ErrConflict) {
		return true
	}
	var c interface{ APICode() string }
	return errors.As(err, &c) && c.APICode() == "lease_ended"
}

// releaseForAssignment handles Option 3 seat ownership handoff on the Hub:
//  1. If another device owns the seat, ask it to release (bounded timeout).
//  2. If it answers busy (active chat or CLI), refuse immediately.
//  3. If it releases cleanly, proceed with its freshly uploaded credentials.
//  4. If it is offline/unreachable (or no longer holds that lease), take over from the
//     Hub's latest synced recovery copy and invalidate the old device's lease ID so it
//     retires its stale copy when it comes back online.
func (m *Manager) releaseForAssignment(ctx context.Context, provider, name, requester string, req LendRequest) error {
	if requester == "" || !loanID(req.Lease) || !lendNameOK(name) {
		return ErrBadRequest
	}
	if !m.assignsSeats(provider) {
		return nil
	}
	cur := m.leases()[leaseKey(provider, name)]
	if !cur.active() || cur.Holder == requester {
		return nil
	}
	if !cur.Persistent || m.PeerJSON == nil {
		return fmt.Errorf("%w: this seat is with %s", ErrBusy, firstNonEmpty(cur.HolderName, "another device"))
	}
	probeCtx, cancel := context.WithTimeout(ctx, releaseProbeWait)
	err := m.PeerJSON(probeCtx, cur.Holder, http.MethodPost, Prefix+"/seat-hub/release-held",
		hubSeatRequest{Provider: provider, Name: name, Lease: cur.ID}, &struct{}{})
	cancel()
	if err == nil {
		return nil
	}
	if isPeerBusy(err) {
		if msg := strings.TrimPrefix(err.Error(), ErrBusy.Error()+": "); strings.HasPrefix(msg, "a chat on ") {
			return fmt.Errorf("%w: %s", ErrBusy, msg)
		}
		return fmt.Errorf("%w: this seat is currently in use on %s", ErrBusy, firstNonEmpty(cur.HolderName, "another device"))
	}
	if refused(err) && !isPeerLeaseEnded(err) {
		return fmt.Errorf("%w: %s could not release this seat: %v", ErrBusy, firstNonEmpty(cur.HolderName, "another device"), err)
	}
	// Holder is offline/unreachable or returned lease_ended (no longer holds that lease):
	// Option 3 allows another device to take ownership from the Hub's latest synced copy,
	// unless that device last said an open chat there uses the seat.
	if !isPeerLeaseEnded(err) && m.seatInChat(provider, name) {
		return fmt.Errorf("%w: a chat on %s uses this seat; it stays there while that device is offline",
			ErrBusy, firstNonEmpty(cur.HolderName, "another device"))
	}
	return m.revokeForTakeover(provider, name, cur)
}

// revokeForTakeover ends an offline or stale holder's lease using the Hub's latest synced
// recovery copy, recording the old lease ID as returned so the old holder retires its copy
// when it comes back online.
func (m *Manager) revokeForTakeover(provider, name string, expected Lease) error {
	m.lendMu.Lock()
	defer m.lendMu.Unlock()
	key := leaseKey(provider, name)
	leases := m.leases()
	cur := leases[key]
	if !cur.active() {
		return nil
	}
	if cur.ID != expected.ID || cur.Holder != expected.Holder {
		return fmt.Errorf("%w: this seat is now owned by %s", ErrBusy, firstNonEmpty(cur.HolderName, "another device"))
	}
	if cur.Returning {
		return fmt.Errorf("%w: this seat is already changing devices", ErrBusy)
	}
	seatName := name
	if seatName == defaultLoanProfile {
		seatName = ""
	}
	dir := firstNonEmpty(cur.OwnerDir, m.loanDir(provider, seatName))
	file := loanFilename(provider, cur.Credential)
	if file == "" {
		file = m.selectedLoanFile(provider, dir)
	}
	cred, parked := ownerLoanPaths(provider, dir, file)
	data, _, err := m.readRecovery(parked)
	if err != nil || !validLoanCredential(provider, file, data) {
		return fmt.Errorf("%w: %s is unreachable and the Hub has no synced backup for this seat",
			ErrBusy, firstNonEmpty(cur.HolderName, "the owning device"))
	}
	if err := m.restoreRecovery(parked, cred); err != nil {
		return err
	}
	receipt := filepath.Join(filepath.Dir(m.leasesFile()), "returned", cur.ID+".json")
	if err := storeBorrowRecord(receipt, cur); err != nil {
		return err
	}
	delete(leases, key)
	if err := storeBorrowRecord(m.leasesFile(), leases); err != nil {
		return err
	}
	m.wakeKeeper()
	return nil
}

// reconcileOwnedSeats asks the Hub who owns each seat and retires any locally held assigned
// seat whose ownership moved to another device while this device was offline.
func (m *Manager) reconcileOwnedSeats(ctx context.Context) {
	if !m.onHubPolicy() || m.PeerJSON == nil {
		return
	}
	hub := m.hubSetting()
	if hub == "" {
		return
	}
	var owned []heldBorrow
	for _, provider := range loanProviders {
		for _, b := range m.heldBorrows(provider) {
			if b.Assigned && b.Peer == hub {
				owned = append(owned, b)
			}
		}
	}
	if len(owned) == 0 {
		return
	}
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var owners map[string]seatOwnerInfo
	if err := m.PeerJSON(c, hub, http.MethodGet, Prefix+"/seat-hub/ownership", nil, &owners); err != nil {
		return
	}
	self := m.selfID()
	for _, b := range owned {
		key := leaseKey(b.Provider, b.Name)
		cur, ok := owners[key]
		if ok && cur.Holder == self && cur.Lease == b.ID {
			continue
		}
		m.retireLostSeat(b)
	}
}

// retireLostSeat removes live credentials for an assigned seat whose ownership moved to
// another device while this device was offline, keeping assignment.json so saved chats can
// re-claim ownership once the seat becomes free again.
func (m *Manager) retireLostSeat(b heldBorrow) {
	m.borrowActionMu.Lock()
	defer m.borrowActionMu.Unlock()
	cur := m.heldBorrow(b.Provider, b.Local)
	if cur == nil || cur.ID != b.ID || !cur.Assigned {
		return
	}
	dir := m.heldBorrowDir(*cur)
	if m.signinBusy(cur.Provider, cur.Local, dir) {
		return
	}
	if cur.Provider == "agy" {
		if err := m.retireAgyLoanKeyring(cur.Local); err != nil {
			return
		}
	}
	if selection := m.terminalChoice(); selection[cur.Provider] == cur.Local {
		delete(selection, cur.Provider)
		if err := storeBorrowRecord(m.terminalFile(), selection); err == nil {
			_ = m.writeTerminalEnv(selection)
		}
	}
	if cred := cur.credential(); cred != "" {
		_ = os.Remove(filepath.Join(dir, cred))
	}
	_ = os.Remove(filepath.Join(dir, returningSignin))
	_ = os.Remove(filepath.Join(dir, "borrow.json"))
	_ = m.setSeat(cur.Provider, cur.Local, seatMeta{})
	key := leaseKey(cur.Provider, cur.Local)
	m.seatHub.mu.Lock()
	delete(m.seatHub.heldPushed, key)
	delete(m.seatHub.dirtySeats, key)
	m.seatHub.mu.Unlock()
	m.notifyTokenWatch()
}

// heldByHub authenticates the coordinator and binds its operation to the
// exact loan. Retries for an earlier holder cannot release a later assignment.
func (m *Manager) heldByHub(peer string, req hubSeatRequest) (heldBorrow, error) {
	if peer == "" || peer != m.hubSetting() || !loanID(req.Lease) ||
		!slices.Contains(loanProviders, req.Provider) || !lendNameOK(req.Name) {
		return heldBorrow{}, ErrBadRequest
	}
	for _, b := range m.heldBorrows(req.Provider) {
		if b.Peer == peer && b.Name == req.Name && b.ID == req.Lease {
			return b, nil
		}
	}
	return heldBorrow{}, ErrConflict
}

func (m *Manager) assignmentRoutes(mux *http.ServeMux) {
	m.profileRoutes(mux)
	m.seatChatsRoutes(mux)
	mux.HandleFunc("GET "+Prefix+"/seat-hub/ownership", func(w http.ResponseWriter, r *http.Request) {
		if !m.assignmentHub() {
			fail(w, ErrBadRequest)
			return
		}
		metas := m.seatMetas()
		out := map[string]seatOwnerInfo{}
		for key, l := range m.leases() {
			if !l.active() {
				continue
			}
			meta := metas[key]
			out[key] = seatOwnerInfo{
				Holder:     l.Holder,
				HolderName: l.HolderName,
				Lease:      l.ID,
				SeatID:     meta.ID,
				Account:    meta.Account,
			}
		}
		send(w, out)
	})
	mux.HandleFunc("POST "+Prefix+"/seat-hub/release-held", func(w http.ResponseWriter, r *http.Request) {
		var req hubSeatRequest
		if !decode(w, r, &req) {
			return
		}
		b, err := m.heldByHub(r.Header.Get(PeerHeader), req)
		if err == nil {
			err = m.heldSeatInChat(b)
		}
		if err == nil {
			err = m.releaseSignin(r.Context(), b.Provider, b.Local, b.ID)
		}
		reply(w, struct{}{}, err)
	})
	mux.HandleFunc("POST "+Prefix+"/seat-hub/read-held", func(w http.ResponseWriter, r *http.Request) {
		var req hubSeatRequest
		if !decode(w, r, &req) {
			return
		}
		b, err := m.heldByHub(r.Header.Get(PeerHeader), req)
		if err != nil {
			fail(w, err)
			return
		}
		q := m.accountQuotaAge(r.Context(), b.Provider, b.Local, 0)
		// If the CLI refreshed a token during the limits query, sync it immediately.
		m.syncHeldSeat(r.Context(), b)
		if q.Error == "" {
			_ = m.reportHeldQuota(r.Context(), b, true)
		}
		reply(w, hubSeatReading{Held: true, By: m.selfID(), ByName: m.deviceNameSelf(), Quota: q}, nil)
	})
	mux.HandleFunc("POST "+Prefix+"/seat-hub/read-holder", func(w http.ResponseWriter, r *http.Request) {
		var req hubSeatRequest
		if !decode(w, r, &req) {
			return
		}
		requester := r.Header.Get(PeerHeader)
		if requester == "" || !m.assignmentHub() || m.PeerJSON == nil ||
			!slices.Contains(loanProviders, loginFamily(req.Provider)) || !lendNameOK(req.Name) {
			fail(w, ErrBadRequest)
			return
		}
		reading, err := m.hubRefreshProfile(r.Context(), req.Provider, req.Name, req.Account, requester)
		reply(w, reading, err)
	})
	mux.HandleFunc("POST "+Prefix+"/seat-hub/run-warmup", func(w http.ResponseWriter, r *http.Request) {
		var req hubSeatRequest
		if !decode(w, r, &req) {
			return
		}
		b, err := m.heldByHub(r.Header.Get(PeerHeader), req)
		if err != nil {
			fail(w, err)
			return
		}
		res, err := m.runHubDispatchedWarmup(r.Context(), b, req.Window)
		reply(w, res, err)
	})
}

// Hub warm-up claims are keyed by provider account and window. lendMu protects
// the lease check and the durable reservation across all seats of the account.
func (m *Manager) hubWarmups(provider, name string) (string, map[string]int64, error) {
	meta := m.seatMetas()[leaseKey(provider, name)]
	account := strings.ToLower(firstNonEmpty(meta.Account, borrowLabel(name)))
	digest := sha256.Sum256([]byte(leaseKey(provider, account)))
	path := filepath.Join(m.State, "agentchat", "hub-warmups", fmt.Sprintf("%x.json", digest))
	receipts := map[string]int64{}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		err = json.Unmarshal(data, &receipts)
	case errors.Is(err, os.ErrNotExist):
		err = nil
	}
	if receipts == nil {
		err = errors.New("invalid Hub warm-up receipts")
	}
	return path, receipts, err
}

func (m *Manager) claimHubWarmup(provider, name, window string) (LendReply, error) {
	if !strings.HasPrefix(window, "5h") || len(window) >= 32 {
		return LendReply{}, ErrBadRequest
	}
	path, receipts, err := m.hubWarmups(provider, name)
	if err != nil {
		return LendReply{}, err
	}
	now := time.Now().Unix()
	if receipts[window] > now {
		return LendReply{Warmup: receipts}, nil
	}
	// A crashed client cannot immediately cause a second ping. Other clients
	// still re-read the provider's actual limits before requesting a claim.
	receipts[window] = now + int64((10*time.Minute)/time.Second)
	if err := storeBorrowRecord(path, receipts); err != nil {
		return LendReply{}, err
	}
	return LendReply{WarmupGranted: true}, nil
}

func (m *Manager) releaseHubWarmupClaim(provider, name, window string) {
	m.lendMu.Lock()
	defer m.lendMu.Unlock()
	path, receipts, err := m.hubWarmups(provider, name)
	if err != nil {
		return
	}
	if _, ok := receipts[window]; ok {
		delete(receipts, window)
		_ = storeBorrowRecord(path, receipts)
	}
}

func (m *Manager) recordHubWarmup(provider, name string, received map[string]int64) error {
	path, current, err := m.hubWarmups(provider, name)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	for window, until := range received {
		if strings.HasPrefix(window, "5h") && len(window) < 32 && until > now && until <= now+5*3600 {
			current[window] = max(current[window], until)
		}
	}
	return storeBorrowRecord(path, current)
}
