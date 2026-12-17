// Hub seat assignments move an idle seat between devices and coordinate limits and warm-ups without running a provider on the Hub.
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

func (m *Manager) assignmentHub() bool {
	self := m.selfID()
	return self != "" && m.hubSetting() == self && m.custodyOnly()
}

// Antigravity's existing sign-ins can report limits through their official CLI.
// Keep its existing custody flow until Google confirms portable recovery.
func (m *Manager) assignsSeats(provider string) bool {
	return m.assignmentHub() && provider != "agy" && slices.Contains(loanProviders, provider)
}

type hubSeatRequest struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Lease    string `json:"lease,omitempty"`
}

type hubSeatReading struct {
	Held  bool  `json:"held"`
	Quota Quota `json:"quota"`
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

// releaseForAssignment asks the current holder to stop using this exact lease
// before the ordinary hold transaction can grant the seat to the requester.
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
	return m.PeerJSON(ctx, cur.Holder, http.MethodPost, Prefix+"/seat-hub/release-held",
		hubSeatRequest{Provider: provider, Name: name, Lease: cur.ID}, &struct{}{})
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
	mux.HandleFunc("POST "+Prefix+"/seat-hub/release-held", func(w http.ResponseWriter, r *http.Request) {
		var req hubSeatRequest
		if !decode(w, r, &req) {
			return
		}
		b, err := m.heldByHub(r.Header.Get(PeerHeader), req)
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
		if q.Error == "" {
			_ = m.reportHeldQuota(r.Context(), b, true)
		}
		reply(w, hubSeatReading{Held: true, Quota: q}, nil)
	})
	mux.HandleFunc("POST "+Prefix+"/seat-hub/read-holder", func(w http.ResponseWriter, r *http.Request) {
		var req hubSeatRequest
		if !decode(w, r, &req) {
			return
		}
		if r.Header.Get(PeerHeader) == "" || !m.assignmentHub() || m.PeerJSON == nil ||
			!slices.Contains(loanProviders, req.Provider) || !lendNameOK(req.Name) {
			fail(w, ErrBadRequest)
			return
		}
		cur := m.leases()[leaseKey(req.Provider, req.Name)]
		if !cur.active() {
			send(w, hubSeatReading{})
			return
		}
		if !cur.Persistent || cur.Returning {
			fail(w, ErrBusy)
			return
		}
		req.Lease = cur.ID
		var reading hubSeatReading
		err := m.PeerJSON(r.Context(), cur.Holder, http.MethodPost, Prefix+"/seat-hub/read-held", req, &reading)
		reply(w, reading, err)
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
