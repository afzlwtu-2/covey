// Fallback stub for non-Linux targets where inotify is unavailable; syncs owned seats only when explicitly triggered on token changes.
//go:build !linux

package agentchat

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"path/filepath"
)

func (m *Manager) notifyTokenWatch() {}

func (m *Manager) runTokenWatch(ctx context.Context) {
	<-ctx.Done()
}

func (m *Manager) syncChangedSeats(ctx context.Context) {
	if m.PeerJSON == nil {
		return
	}
	for _, provider := range loanProviders {
		for _, b := range m.heldBorrows(provider) {
			if b.Ready {
				m.syncHeldSeat(ctx, b)
			}
		}
	}
}

func (m *Manager) syncHeldSeatIfChanged(ctx context.Context, provider, local string) {
	if m.PeerJSON == nil {
		return
	}
	if b := m.heldBorrow(provider, local); b != nil && b.Ready {
		m.syncHeldSeat(ctx, *b)
	}
}

func (m *Manager) syncHeldSeat(ctx context.Context, b heldBorrow) bool {
	if m.PeerJSON == nil || !b.Ready {
		return false
	}
	dir := m.heldBorrowDir(b)
	if fileExists(filepath.Join(dir, returningSignin)) {
		return false
	}
	data, err := readLoanCredential(filepath.Join(dir, b.credential()))
	if err != nil || len(data) == 0 {
		return false
	}
	if cleaned, ok := cleanLoanCredential(b.Provider, b.credential(), data); ok {
		data = cleaned
	}
	key := leaseKey(b.Provider, b.Local)
	sum := sha256.Sum256(data)
	m.seatHub.mu.Lock()
	if m.seatHub.heldPushed == nil {
		m.seatHub.heldPushed = map[string][32]byte{}
	}
	if m.seatHub.dirtySeats == nil {
		m.seatHub.dirtySeats = map[string]bool{}
	}
	pushed, ok := m.seatHub.heldPushed[key]
	if !ok {
		pushed = b.Original
	}
	m.seatHub.mu.Unlock()
	if sum == pushed {
		return false
	}
	path := Prefix + "/signins/" + b.Provider + "/" + b.Name + "/lend"
	c, cancel := context.WithTimeout(ctx, lendTakeWait)
	err = m.PeerJSON(c, b.Peer, http.MethodPost, path, LendRequest{
		Action:      "sync-hold",
		Lease:       b.ID,
		Credentials: data,
		Quota:       m.localQuota(b.Provider, b.Local),
	}, &LendReply{})
	cancel()
	if err == nil {
		m.seatHub.mu.Lock()
		m.seatHub.heldPushed[key] = sum
		delete(m.seatHub.dirtySeats, key)
		m.seatHub.mu.Unlock()
		return true
	}
	if isPeerLeaseEnded(err) && b.Assigned {
		m.retireLostSeat(b)
		return false
	}
	m.seatHub.mu.Lock()
	m.seatHub.dirtySeats[key] = true
	m.seatHub.mu.Unlock()
	return false
}

func (m *Manager) syncDirtySeats(ctx context.Context) {
	m.seatHub.mu.Lock()
	dirty := len(m.seatHub.dirtySeats) > 0
	m.seatHub.mu.Unlock()
	if !dirty {
		return
	}
	m.syncChangedSeats(ctx)
}
