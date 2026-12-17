// A Server Agent (Settings.Role "cloud", where the Seat Hub sits) is custody only: it stores and lends tokens but never runs an agent program or asks a provider anything, because the providers would see a server address and sign the owner out; the device that borrows a seat reads its limits and reports them, and the Hub serves that last reading, marked stale.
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

// ErrCustodyOnly is what a Server Agent answers to anything that would run an agent program
// (a chat, a limits read, a warm-up, a protocol check, a terminal, a sign-in).
var ErrCustodyOnly = fmt.Errorf("%w: this Server Agent only keeps and lends seats; it never runs an agent program or asks a provider anything (the provider would see a server address). Do it on a device and borrow the seat", ErrBadRequest)

// Timings of the quota reports (owner, 2026-12-17).
var (
	// hubQuotaFresh is how old a reported reading may be before the Hub calls it stale.
	hubQuotaFresh = 15 * time.Minute
	// quotaReportEvery is the shortest time between two reports of one borrowed seat; after a
	// refusal (an older lender does not know the action) it waits quotaReportRetry.
	quotaReportEvery = 30 * time.Second
	quotaReportRetry = 5 * time.Minute
)

// custodyOnly reports whether this device is a Server Agent: it keeps and lends seats and runs
// nothing of the providers'.
func (m *Manager) custodyOnly() bool { return m.Settings().ServerAgent() }

// denyProviderRun is the Launcher's veto: no agent program starts on a Server Agent. Every
// place that runs one (chats, limits, warm-ups, checks, terminals, sign-ins, MCP lists, history)
// goes through Launcher.command, so none can slip past the explicit checks.
func (m *Manager) denyProviderRun() error {
	if m.custodyOnly() {
		return ErrCustodyOnly
	}
	return nil
}

// SeatQuota is the last reading a borrower reported for a seat the Hub keeps
// (STATE/agentchat/hub-quotas.json, keyed like leases: agent/name).
type SeatQuota struct {
	// Quota holds the plan, windows, the agent's own text and Updated, when the borrower read it.
	Quota Quota `json:"quota"`
	// By is the reporting device's ID and ByName its name.
	By     string `json:"by,omitempty"`
	ByName string `json:"by_name,omitempty"`
}

func (m *Manager) hubQuotasFile() string {
	return filepath.Join(m.State, "agentchat", "hub-quotas.json")
}

func (m *Manager) seatQuotas() map[string]SeatQuota {
	out := map[string]SeatQuota{}
	readJSON(m.hubQuotasFile(), &out)
	return out
}

// cleanReport keeps only what a reading may carry across devices (never an error, a name or
// another device's runtime state) and bounds its size.
func cleanReport(q Quota, now time.Time) Quota {
	out := Quota{Plan: clipN(q.Plan, 40), Text: clipN(q.Text, 2000), Updated: q.Updated}
	if out.Updated <= 0 || out.Updated > now.Unix()+60 {
		out.Updated = now.Unix()
	}
	for _, l := range q.Limits {
		if len(out.Limits) >= 24 {
			break
		}
		l.Window = clipN(l.Window, 40)
		l.UsedPercent = max(0, min(100, l.UsedPercent))
		l.ResetsAt = max(0, l.ResetsAt)
		out.Limits = append(out.Limits, l)
	}
	return out
}

// storeSeatQuota keeps a borrower's reading of one of this device's seats. A reading with
// nothing in it (a failed read) is dropped, so the last good one stays; an older reading never
// replaces a newer one.
func (m *Manager) storeSeatQuota(provider, name, by, byName string, q Quota) error {
	if !slices.Contains(loanProviders, loginFamily(provider)) || !lendNameOK(name) {
		return fmt.Errorf("%w: invalid sign-in", ErrBadRequest)
	}
	q = cleanReport(q, time.Now())
	if len(q.Limits) == 0 && q.Plan == "" && q.Text == "" {
		return nil
	}
	key := leaseKey(provider, name)
	m.seatHub.qmu.Lock()
	defer m.seatHub.qmu.Unlock()
	all := m.seatQuotas()
	if old, ok := all[key]; ok {
		if old.Quota.Updated > q.Updated {
			return nil
		}
		if q.Plan == "" {
			q.Plan = old.Quota.Plan // a window report from a chat carries no plan
		}
	}
	all[key] = SeatQuota{Quota: q, By: by, ByName: byName}
	return storeBorrowRecord(m.hubQuotasFile(), all)
}

// dropSeatQuota forgets a seat's reading (the seat left this device).
func (m *Manager) dropSeatQuota(provider, name string) {
	key := leaseKey(provider, name)
	m.seatHub.qmu.Lock()
	defer m.seatHub.qmu.Unlock()
	all := m.seatQuotas()
	if _, ok := all[key]; ok {
		delete(all, key)
		_ = storeBorrowRecord(m.hubQuotasFile(), all)
	}
}

// custodyQuota is what a Server Agent serves as a seat's limits: the last reading a borrower
// reported, marked stale when it is old or missing. It never reads and never carries an error,
// so a seat is never "not signed in" only because no program here could read it.
func (m *Manager) custodyQuota(provider, account string) Quota {
	name := provider
	if p, err := m.provider(provider); err == nil {
		name = p.Name
	}
	if account != "" {
		name += " · " + account
	}
	q := Quota{Provider: provider, Account: account, Name: name, Stale: true}
	rep, ok := m.profileQuota(provider, account)
	if !ok {
		return q
	}
	q.Plan, q.Text, q.Updated = rep.Quota.Plan, rep.Quota.Text, rep.Quota.Updated
	q.Limits = slices.Clone(rep.Quota.Limits)
	q.ReportedBy, q.ReportedByName = rep.By, rep.ByName
	q.Stale = time.Since(time.Unix(q.Updated, 0)) > hubQuotaFresh
	return q
}

func (m *Manager) profileQuota(provider, account string) (SeatQuota, bool) {
	key := leaseKey(provider, account)
	metas := m.seatMetas()
	readings := m.seatQuotas()
	rep, found := readings[key]
	prefix := loginFamily(provider) + "/"
	label := firstNonEmpty(metas[key].Account, strings.TrimPrefix(key, prefix))
	for other, reading := range readings {
		if !strings.HasPrefix(other, prefix) ||
			!strings.EqualFold(label, firstNonEmpty(metas[other].Account, strings.TrimPrefix(other, prefix))) {
			continue
		}
		if !found || reading.Quota.Updated > rep.Quota.Updated {
			rep, found = reading, true
		}
	}
	return rep, found
}

// custodyPlan is the plan of a seat's last reported reading.
func (m *Manager) custodyPlan(provider, account string) string {
	rep, _ := m.profileQuota(provider, account)
	return rep.Quota.Plan
}

// localQuota is the last limits reading this device holds for a sign-in (a borrowed seat's
// local name, or its own), ready to report: nil when there is none with anything in it.
func (m *Manager) localQuota(provider, local string) *Quota {
	m.quotaMu.Lock()
	q, ok := m.quotas[accountKey(provider, local)]
	m.quotaMu.Unlock()
	if !ok || q.Updated <= 0 || len(q.Limits) == 0 && q.Plan == "" && q.Text == "" {
		return nil
	}
	q.Error = "" // a failed later read keeps the last good windows: report those
	return &q
}

// quotaMark is what this device last sent a lender about one borrowed seat.
type quotaMark struct {
	at      time.Time
	updated int64
	failed  bool
}

// reportHeldQuota tells a borrowed seat's lender the limits this device read for it (the Hub
// cannot read them itself). It sends only a newer reading, at most once per quotaReportEvery;
// force skips that wait.
func (m *Manager) reportHeldQuota(ctx context.Context, b heldBorrow, force bool) error {
	q := m.localQuota(b.Provider, b.Local)
	if q == nil || m.PeerJSON == nil {
		return nil
	}
	key := leaseKey(b.Provider, b.Local)
	m.seatHub.mu.Lock()
	if m.seatHub.quotaSent == nil {
		m.seatHub.quotaSent = map[string]quotaMark{}
	}
	mark := m.seatHub.quotaSent[key]
	wait := quotaReportEvery
	if mark.failed {
		wait = quotaReportRetry
	}
	if q.Updated <= mark.updated && !mark.failed || !force && time.Since(mark.at) < wait {
		m.seatHub.mu.Unlock()
		return nil
	}
	m.seatHub.mu.Unlock()
	path := Prefix + "/signins/" + b.Provider + "/" + b.Name + "/lend"
	c, cancel := context.WithTimeout(ctx, lendTakeWait)
	defer cancel()
	err := m.PeerJSON(c, b.Peer, http.MethodPost, path, LendRequest{Action: "report-quota", Lease: b.ID, Quota: q}, &LendReply{})
	m.seatHub.mu.Lock()
	m.seatHub.quotaSent[key] = quotaMark{at: time.Now(), updated: max(mark.updated, ifOK(err == nil, q.Updated)), failed: err != nil}
	m.seatHub.mu.Unlock()
	return err
}

func ifOK(ok bool, v int64) int64 {
	if ok {
		return v
	}
	return 0
}

// RefreshSeatQuota reads one of the Hub's seats the only way it can be read: this device
// borrows it (peer defaults to the Hub), reads its limits with its own agent program, reports
// them to the Hub and, when this call borrowed the seat, gives it back with the refreshed
// tokens. A seat this device already borrows is read and kept.
func (m *Manager) RefreshSeatQuota(ctx context.Context, provider, name, peer string) (Quota, error) {
	return m.refreshSeatQuota(ctx, provider, name, peer, false)
}

func (m *Manager) refreshSeatQuota(ctx context.Context, provider, name, peer string, askHolder bool) (Quota, error) {
	if err := m.denyProviderRun(); err != nil {
		return Quota{}, err
	}
	provider = loginFamily(provider)
	if peer == "" {
		peer = m.hubID()
	}
	if peer == "" || peer == m.selfID() || m.PeerJSON == nil {
		return Quota{}, fmt.Errorf("%w: the seat is on another device; choose the Hub or the device that keeps it", ErrBadRequest)
	}
	if !slices.Contains(loanProviders, provider) || !lendNameOK(name) {
		return Quota{}, fmt.Errorf("%w: choose a sign-in the device lends", ErrBadRequest)
	}
	local, borrowedHere := "", false
	for _, b := range m.heldBorrows(provider) {
		if b.Peer == peer && b.Name == name {
			local = b.Local
		}
	}
	if local == "" {
		if askHolder {
			var reading hubSeatReading
			err := m.PeerJSON(ctx, peer, http.MethodPost, Prefix+"/seat-hub/read-holder",
				hubSeatRequest{Provider: provider, Name: name}, &reading)
			if err != nil {
				return reading.Quota, err
			}
			if reading.Held {
				// Either an online owning device refreshed limits, or all owners are offline
				// and the Hub returned the last reported limits cleanly without disturbing them.
				return reading.Quota, nil
			}
			if reading.FreeSeat != "" {
				name = reading.FreeSeat
			}
		}
		loan, err := m.acquireSignin(ctx, Borrow{Provider: provider, Name: name, Peer: peer})
		if err != nil {
			return Quota{}, err
		}
		local, borrowedHere = loan.Local, true
	}
	b := m.heldBorrow(provider, local)
	if b == nil || !b.Ready {
		return Quota{}, fmt.Errorf("%w: finish borrowing this seat first", ErrBusy)
	}
	q := m.accountQuotaAge(ctx, provider, local, 0)
	if q.Error == "" {
		_ = m.reportHeldQuota(ctx, *b, true)
	}
	if borrowedHere {
		// Back at once, with whatever tokens the read refreshed; if that fails the idle rule
		// returns it.
		_ = m.returnSignin(ctx, provider, local)
	}
	q.Account = ""
	return q, nil
}

func (m *Manager) custodyRoutes(mux *http.ServeMux) {
	m.assignmentRoutes(mux)
	// A fresh reading of a seat another device keeps (the Hub): this device borrows it, reads
	// it, reports it and gives it back. Local only: the borrowing is this device's.
	mux.HandleFunc("POST "+Prefix+"/seat-hub/quota", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		var req struct {
			Provider  string `json:"provider"`
			Name      string `json:"name"`
			Peer      string `json:"peer,omitempty"`
			AskHolder bool   `json:"ask_holder,omitempty"`
		}
		if !decode(w, r, &req) {
			return
		}
		q, err := m.refreshSeatQuota(r.Context(), req.Provider, req.Name, req.Peer, req.AskHolder)
		reply(w, q, err)
	})
}
