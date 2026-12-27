// Hub-wide profile registry and coordinator: associates every seat with one profile across all linked devices, syncs profile groups and warm-up switches, and lets the Hub choose which seat-owning device refreshes limits or sends the single 5-hour warm-up ping.
package agentchat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"covey/internal/netgw"
)

// HubProfile is the Hub-wide configuration shared by every seat of one (provider, account)
// profile across all linked Covey devices.
type HubProfile struct {
	Provider    string `json:"provider"`
	Account     string `json:"account"`
	Group       string `json:"group,omitempty"`
	Warmup      *bool  `json:"warmup,omitempty"`
	LastWarmup  int64  `json:"last_warmup,omitempty"`
	WarmupBy    string `json:"warmup_by,omitempty"`
	WarmupError string `json:"warmup_error,omitempty"`
}

// HubProfilesStore is persisted on the Hub in STATE/agentchat/hub-profiles.json.
type HubProfilesStore struct {
	Groups   []string              `json:"groups,omitempty"`
	Profiles map[string]HubProfile `json:"profiles,omitempty"`
	// Deleted are the tombstones of deleted profiles' seats, by seat ID (profile_delete.go).
	Deleted map[string]DeletedSeat `json:"deleted,omitempty"`
	// FreeWiFi is the fleet-wide unmetered Wi-Fi list synced to every linked device.
	FreeWiFi        []string `json:"free_wifi,omitempty"`
	FreeWiFiSet     bool     `json:"free_wifi_set,omitempty"`
	FreeWiFiUpdated int64    `json:"free_wifi_updated,omitempty"`
}

// HubProfileUpdate modifies a profile's shared group or warm-up setting (or adds a custom
// group or updates the fleet-wide unmetered Wi-Fi list) on the Hub so every linked device
// sees the same settings.
type HubProfileUpdate struct {
	Provider        string    `json:"provider,omitempty"`
	Account         string    `json:"account,omitempty"`
	Group           *string   `json:"group,omitempty"`
	Warmup          *bool     `json:"warmup,omitempty"`
	Groups          []string  `json:"groups,omitempty"`
	FreeWiFi        *[]string `json:"free_wifi,omitempty"`
	FreeWiFiUpdated int64     `json:"free_wifi_updated,omitempty"`
}

// hubWarmupResult is returned by a seat-owning device after running a Hub-dispatched warm-up.
type hubWarmupResult struct {
	Warmed   int64            `json:"warmed,omitempty"`
	Windows  []string         `json:"windows,omitempty"`
	Receipts map[string]int64 `json:"receipts,omitempty"`
	Quota    *Quota           `json:"quota,omitempty"`
	By       string           `json:"by,omitempty"`
	ByName   string           `json:"by_name,omitempty"`
}

func profileKey(provider, account string) string {
	acct := strings.TrimSpace(account)
	if acct == "" || acct == defaultLoanProfile {
		acct = "Default"
	}
	return loginFamily(provider) + "/" + strings.ToLower(acct)
}

func (m *Manager) hubProfilesFile() string {
	return filepath.Join(m.State, "agentchat", "hub-profiles.json")
}

func (m *Manager) loadHubProfiles() HubProfilesStore {
	var st HubProfilesStore
	readJSON(m.hubProfilesFile(), &st)
	st.Groups = cleanProfileGroups(st.Groups)
	if st.Profiles == nil {
		st.Profiles = map[string]HubProfile{}
	}
	return st
}

// cleanProfileGroups normalizes group names, drops the legacy "Borrowed Profiles" group,
// and ensures the default Paid/Free groups are present when empty.
func cleanProfileGroups(list []string) []string {
	var filtered []string
	for _, g := range normalizeWorkspaces(list) {
		if strings.EqualFold(g, "Borrowed Profiles") {
			continue
		}
		filtered = append(filtered, g)
	}
	if len(filtered) == 0 {
		return slices.Clone(DefaultProfileGroups)
	}
	return filtered
}

func (m *Manager) hubProfileOf(provider, account string) HubProfile {
	m.seatHub.pmu.Lock()
	defer m.seatHub.pmu.Unlock()
	return m.loadHubProfiles().Profiles[profileKey(provider, account)]
}

func (m *Manager) saveHubProfileUpdate(req HubProfileUpdate) (HubProfilesStore, error) {
	m.seatHub.pmu.Lock()
	defer m.seatHub.pmu.Unlock()
	st := m.loadHubProfiles()
	if len(req.Groups) > 0 {
		st.Groups = cleanProfileGroups(req.Groups)
	}
	if req.FreeWiFi != nil {
		clean := make([]string, 0, len(*req.FreeWiFi))
		for _, raw := range *req.FreeWiFi {
			n := strings.TrimSpace(raw)
			if n == "" || len(n) > 64 {
				return HubProfilesStore{}, fmt.Errorf("%w: a Wi-Fi name must be 1–64 characters", ErrBadRequest)
			}
			if !slices.Contains(clean, n) {
				clean = append(clean, n)
			}
		}
		updAt := req.FreeWiFiUpdated
		if updAt == 0 {
			updAt = time.Now().UnixMilli()
		}
		if !st.FreeWiFiSet || updAt >= st.FreeWiFiUpdated {
			st.FreeWiFi = clean
			st.FreeWiFiSet = true
			st.FreeWiFiUpdated = updAt
		}
	}
	if strings.TrimSpace(req.Provider) != "" {
		fam := loginFamily(req.Provider)
		acct := strings.TrimSpace(req.Account)
		if acct == "" || acct == defaultLoanProfile {
			acct = "Default"
		}
		key := profileKey(fam, acct)
		p := st.Profiles[key]
		p.Provider = fam
		if p.Account == "" {
			p.Account = acct
		}
		if req.Group != nil {
			g := strings.TrimSpace(*req.Group)
			if len(g) > 40 {
				return HubProfilesStore{}, fmt.Errorf("%w: group name is too long", ErrBadRequest)
			}
			if strings.EqualFold(g, "Borrowed Profiles") {
				g = ""
			}
			if g != "" {
				found := false
				for _, existing := range st.Groups {
					if strings.EqualFold(existing, g) {
						g = existing
						found = true
						break
					}
				}
				if !found {
					st.Groups = append(st.Groups, g)
				}
			}
			p.Group = g
		}
		if req.Warmup != nil {
			v := *req.Warmup
			p.Warmup = &v
		}
		st.Profiles[key] = p
	}
	if err := os.MkdirAll(filepath.Dir(m.hubProfilesFile()), 0o700); err != nil {
		return HubProfilesStore{}, err
	}
	if err := storeBorrowRecord(m.hubProfilesFile(), st); err != nil {
		return HubProfilesStore{}, err
	}
	return st, nil
}

func (m *Manager) recordHubProfileWarmup(provider, account, byName, errMsg string, at int64) {
	m.seatHub.pmu.Lock()
	defer m.seatHub.pmu.Unlock()
	st := m.loadHubProfiles()
	key := profileKey(provider, account)
	p := st.Profiles[key]
	p.Provider = loginFamily(provider)
	if p.Account == "" {
		p.Account = firstNonEmpty(strings.TrimSpace(account), "Default")
	}
	if at > 0 {
		p.LastWarmup = at
	}
	if byName != "" {
		p.WarmupBy = byName
	}
	p.WarmupError = clipN(errMsg, 300)
	st.Profiles[key] = p
	_ = os.MkdirAll(filepath.Dir(m.hubProfilesFile()), 0o700)
	_ = storeBorrowRecord(m.hubProfilesFile(), st)
}

// hubProfileSeats returns all seat names on the Hub that belong to (provider, account).
func (m *Manager) hubProfileSeats(provider, seatName, account string) (string, []string) {
	fam := loginFamily(provider)
	metas := m.seatMetas()
	label := strings.TrimSpace(account)
	if label == "" {
		if meta, ok := metas[leaseKey(fam, seatName)]; ok && strings.TrimSpace(meta.Account) != "" {
			label = meta.Account
		} else {
			label = borrowLabel(seatName)
		}
	}
	var names []string
	seen := map[string]bool{}
	add := func(n string) {
		if n == "" || seen[n] {
			return
		}
		seen[n] = true
		names = append(names, n)
	}
	for _, n := range m.coveySignins(fam) {
		meta := metas[leaseKey(fam, n)]
		if strings.EqualFold(firstNonEmpty(meta.Account, n), label) {
			add(n)
		}
	}
	for key, l := range m.leases() {
		if !l.active() {
			continue
		}
		f, n, ok := strings.Cut(key, "/")
		if !ok || f != fam || n == defaultLoanProfile {
			continue
		}
		meta := metas[key]
		if strings.EqualFold(firstNonEmpty(meta.Account, n), label) {
			add(n)
		}
	}
	if seatName != "" && seatName != defaultLoanProfile {
		add(seatName)
	}
	sort.Strings(names)
	return label, names
}

type seatCandidate struct {
	name   string
	holder string
	lease  string
}

// rankProfileHolders orders devices that currently own a seat of a profile:
// preferredRequester first (if non-empty), then computers (by device ID), then phones (by device ID).
func (m *Manager) rankProfileHolders(provider string, seats []string, preferredRequester string) (held []seatCandidate, freeSeat string) {
	fam := loginFamily(provider)
	leases := m.leases()
	for _, n := range seats {
		l := leases[leaseKey(fam, n)]
		if l.active() {
			if !l.Returning && l.Persistent {
				held = append(held, seatCandidate{name: n, holder: l.Holder, lease: l.ID})
			}
			continue
		}
		if freeSeat == "" && m.canOfferLoan(fam, n) {
			freeSeat = n
		}
	}
	isPhone := func(id string) bool { return m.PeerKnownOS != nil && m.PeerKnownOS(id) == "android" }
	sort.SliceStable(held, func(i, j int) bool {
		a, b := held[i], held[j]
		if preferredRequester != "" && (a.holder == preferredRequester) != (b.holder == preferredRequester) {
			return a.holder == preferredRequester
		}
		ap, bp := isPhone(a.holder), isPhone(b.holder)
		if ap != bp {
			return !ap // computers before phones
		}
		if a.holder != b.holder {
			return a.holder < b.holder
		}
		return a.name < b.name
	})
	return held, freeSeat
}

func (m *Manager) hubRefreshProfile(ctx context.Context, provider, seatName, account, requester string) (hubSeatReading, error) {
	return m.readHubProfile(ctx, provider, seatName, account, requester, false)
}

// A scheduled read near a reset first tries awake seat owners. If none can
// answer, the usual relay dial sends an FCM wake to the phone's registered token.
func (m *Manager) readHubProfile(ctx context.Context, provider, seatName, account, requester string, scheduled bool) (hubSeatReading, error) {
	fam := loginFamily(provider)
	label, seats := m.hubProfileSeats(fam, seatName, account)
	held, freeSeat := m.rankProfileHolders(fam, seats, requester)
	if len(held) == 0 {
		q := m.custodyQuota(fam, firstNonEmpty(seatName, label))
		return hubSeatReading{Held: false, FreeSeat: freeSeat, Quota: q}, nil
	}
	var lastErr error
	read := func(ctx context.Context, c seatCandidate) (hubSeatReading, error) {
		req := hubSeatRequest{Provider: fam, Name: c.name, Lease: c.lease}
		var reading hubSeatReading
		wait := 25 * time.Second
		// Allow for the relay's FCM wake, reconnection, and the provider's CLI read.
		if scheduled {
			wait = 2 * time.Minute
		}
		probeCtx, cancel := context.WithTimeout(ctx, wait)
		err := m.PeerJSON(probeCtx, c.holder, http.MethodPost, Prefix+"/seat-hub/read-held", req, &reading)
		cancel()
		if err == nil && reading.Held {
			if reading.Quota.Error == "" && (len(reading.Quota.Limits) > 0 || reading.Quota.Plan != "" || reading.Quota.Text != "") {
				_ = m.storeSeatQuota(fam, c.name, c.holder, firstNonEmpty(reading.ByName, m.deviceName(c.holder)), reading.Quota)
			}
			reading.By = firstNonEmpty(reading.By, c.holder)
			reading.ByName = firstNonEmpty(reading.ByName, m.deviceName(c.holder))
			return reading, nil
		}
		return hubSeatReading{}, err
	}
	for _, c := range held {
		readCtx := ctx
		if scheduled {
			readCtx = netgw.NoPushWake(ctx)
		}
		reading, err := read(readCtx, c)
		if err == nil && reading.Held && (!scheduled || reading.Quota.Error == "" && len(reading.Quota.Limits) > 0) {
			return reading, nil
		}
		lastErr = err
	}
	if scheduled {
		for _, c := range held {
			if m.PeerKnownOS != nil {
				if os := m.PeerKnownOS(c.holder); os != "" && os != "android" {
					continue
				}
			}
			reading, err := read(ctx, c)
			if err == nil && reading.Held && reading.Quota.Error == "" && len(reading.Quota.Limits) > 0 {
				return reading, nil
			}
			lastErr = err
		}
	}
	// All owning devices were unreachable/offline: return the last reported limits cleanly
	// so non-owning devices still see the last known limits, who read them and reset times.
	q := m.custodyQuota(fam, firstNonEmpty(seatName, label))
	if q.Updated > 0 || len(q.Limits) > 0 {
		return hubSeatReading{Held: true, Offline: true, Quota: q}, nil
	}
	if freeSeat != "" {
		return hubSeatReading{Held: false, FreeSeat: freeSeat, Quota: q}, nil
	}
	if lastErr != nil {
		return hubSeatReading{Held: true, Offline: true, Quota: q}, lastErr
	}
	return hubSeatReading{Held: true, Offline: true, Quota: q}, nil
}

// hubWarmupProfile lets the Hub pick ONE online seat-owning device of a profile to run the
// 5-hour warm-up ping (triggered either by the Hub scheduler or by any device's Warm-up now).
func (m *Manager) hubWarmupProfile(ctx context.Context, provider, seatName, account, window string, manual bool) (hubWarmupResult, error) {
	fam := loginFamily(provider)
	if !warmable(fam) {
		return hubWarmupResult{}, fmt.Errorf("%w: %s has no 5-hour window to warm up", ErrBadRequest, fam)
	}
	if m.PeerJSON == nil {
		return hubWarmupResult{}, fmt.Errorf("%w: no paired devices available", ErrBusy)
	}
	label, seats := m.hubProfileSeats(fam, seatName, account)
	held, _ := m.rankProfileHolders(fam, seats, "")
	if len(held) == 0 {
		return hubWarmupResult{}, fmt.Errorf("%w: no device currently owns a seat of %s · %s", ErrBusy, fam, label)
	}
	repSeat := held[0].name
	if window != "" {
		m.lendMu.Lock()
		claim, err := m.claimHubWarmup(fam, repSeat, window)
		m.lendMu.Unlock()
		if err != nil {
			return hubWarmupResult{}, err
		}
		if !claim.WarmupGranted {
			return hubWarmupResult{}, fmt.Errorf("%w: this profile's 5-hour window is already covered", ErrBusy)
		}
	}
	var lastErr error
	for _, c := range held {
		req := hubSeatRequest{Provider: fam, Name: c.name, Lease: c.lease, Window: window}
		var res hubWarmupResult
		callCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		err := m.PeerJSON(callCtx, c.holder, http.MethodPost, Prefix+"/seat-hub/run-warmup", req, &res)
		cancel()
		if err == nil {
			if res.Quota != nil && res.Quota.Error == "" {
				_ = m.storeSeatQuota(fam, c.name, c.holder, firstNonEmpty(res.ByName, m.deviceName(c.holder)), *res.Quota)
			}
			if len(res.Receipts) > 0 {
				m.lendMu.Lock()
				_ = m.recordHubWarmup(fam, c.name, res.Receipts)
				m.lendMu.Unlock()
			}
			m.recordHubProfileWarmup(fam, label, firstNonEmpty(res.ByName, m.deviceName(c.holder)), "", firstNonZero(res.Warmed, time.Now().Unix()))
			return res, nil
		}
		lastErr = err
		// If a chat is busy on this profile, don't ping another seat of the same profile.
		if isPeerBusy(err) && strings.Contains(strings.ToLower(err.Error()), "chat is already using") {
			break
		}
	}
	if window != "" {
		m.releaseHubWarmupClaim(fam, repSeat, window)
	}
	if !manual && lastErr != nil {
		m.recordHubProfileWarmup(fam, label, "", warmupErrorLine(lastErr.Error()), 0)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("%w: no owning device could warm up %s · %s", ErrBusy, fam, label)
	}
	return hubWarmupResult{}, lastErr
}

// runHubDispatchedWarmup executes a Hub-chosen 5-hour warm-up on this device's owned seat.
func (m *Manager) runHubDispatchedWarmup(ctx context.Context, b heldBorrow, window string) (hubWarmupResult, error) {
	if err := m.denyProviderRun(); err != nil {
		return hubWarmupResult{}, err
	}
	set := m.Settings()
	// The Hub selects one owner for an assigned profile. The Android default
	// disables local autonomous pings, but an explicit off also declines Hub pings.
	if window != "" && set.Warmups != nil && !*set.Warmups {
		return hubWarmupResult{}, fmt.Errorf("%w: warm-ups are disabled on this device", ErrBadRequest)
	}
	p, err := m.provider(b.Provider)
	if err != nil {
		return hubWarmupResult{}, err
	}
	meta := m.seatMetas()[leaseKey(b.Provider, b.Local)]
	acct := Account{Provider: b.Provider, Account: b.Local, SeatAccount: firstNonEmpty(meta.Account, borrowLabel(b.Name))}
	if m.profileWorking(acct) {
		return hubWarmupResult{}, fmt.Errorf("%w: a chat is already using this profile", ErrBusy)
	}
	q := m.accountQuotaAge(ctx, b.Provider, b.Local, 0)
	if q.Error != "" {
		return hubWarmupResult{}, errors.New(q.Error)
	}
	now := time.Now().Unix()
	var targets []string
	for _, l := range q.Limits {
		if !strings.HasPrefix(l.Window, "5h") || windowStarted(l, now) || windowBlocked(l, q.Limits, now) {
			continue
		}
		if window != "" && l.Window != window {
			continue
		}
		targets = append(targets, l.Window)
	}
	if len(targets) == 0 {
		return hubWarmupResult{}, fmt.Errorf("%w: no free 5-hour window to start", ErrBadRequest)
	}
	receipts := map[string]int64{}
	var latest Quota
	for _, w := range targets {
		if err := m.ping(ctx, p, b.Local, w, set); err != nil {
			return hubWarmupResult{}, err
		}
		latest = m.accountQuotaAge(ctx, b.Provider, b.Local, 0)
		now = time.Now().Unix()
		until := now + 5*3600
		for _, l := range latest.Limits {
			if l.Window == w && l.ResetsAt > now {
				until = l.ResetsAt
			}
		}
		receipts[w] = until
		key := accountKey(b.Provider, b.Local)
		m.editKeeper(key, func(ks *keepState) {
			ks.WarmupError = ""
			ks.Warmed = now
			ks.Receipts[w] = until
			ks.Limits = latest.Limits
		})
	}
	m.syncHeldSeat(ctx, b)
	_ = m.reportHeldQuota(ctx, b, true)
	return hubWarmupResult{
		Warmed:   time.Now().Unix(),
		Windows:  targets,
		Receipts: receipts,
		Quota:    &latest,
		By:       m.selfID(),
		ByName:   m.deviceNameSelf(),
	}, nil
}

// hubWarmupTick runs on a custody-only assignment Hub: it checks every Hub profile once per
// profile (never once per seat), refreshes stale limits on the Hub's chosen owning device,
// and dispatches at most ONE 5-hour warm-up ping per profile to the highest-priority online
// owning device (computers before phones). The Hub itself never runs any agent CLI.
func (m *Manager) hubWarmupTick(ctx context.Context) time.Duration {
	if !m.assignmentHub() || m.PeerJSON == nil {
		return 15 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	now := time.Now().Unix()
	next := int64(0)
	metas := m.seatMetas()
	leases := m.leases()
	profiles := m.loadHubProfiles().Profiles

	type profInfo struct {
		provider string
		account  string
		repSeat  string
	}
	seen := map[string]profInfo{}
	for key, l := range leases {
		if !l.active() || !l.Persistent || l.Returning {
			continue
		}
		fam, name, ok := strings.Cut(key, "/")
		if !ok || !warmable(fam) || name == defaultLoanProfile {
			continue
		}
		acct := firstNonEmpty(metas[key].Account, name)
		pk := profileKey(fam, acct)
		if _, exists := seen[pk]; !exists {
			seen[pk] = profInfo{provider: fam, account: acct, repSeat: name}
		}
	}
	for pk, pi := range seen {
		hp := profiles[pk]
		// Warm-up defaults to on for Hub profiles unless explicitly turned off.
		if hp.Warmup != nil && !*hp.Warmup {
			continue
		}
		q := m.custodyQuota(pi.provider, pi.repSeat)
		needsRead := len(q.Limits) == 0 || q.Stale
		resetDue := len(q.Limits) == 0
		for _, l := range q.Limits {
			if !strings.HasPrefix(l.Window, "5h") {
				continue
			}
			if l.ResetsAt > now && (next == 0 || l.ResetsAt < next) {
				next = l.ResetsAt
			}
			if l.ResetsAt > 0 && l.ResetsAt <= now {
				needsRead = true
				resetDue = true
			}
		}
		if needsRead {
			readCtx := ctx
			if !resetDue {
				readCtx = netgw.NoPushWake(ctx)
			}
			reading, err := m.readHubProfile(readCtx, pi.provider, pi.repSeat, pi.account, "", resetDue)
			if err != nil || reading.Offline || reading.Quota.Error != "" || len(reading.Quota.Limits) == 0 {
				continue
			}
			q = reading.Quota
		}
		now = time.Now().Unix()
		_, receipts, _ := m.hubWarmups(pi.provider, pi.repSeat)
		for _, l := range q.Limits {
			if !strings.HasPrefix(l.Window, "5h") {
				continue
			}
			if l.ResetsAt > now && (next == 0 || l.ResetsAt < next) {
				next = l.ResetsAt
			}
			if windowStarted(l, now) || windowBlocked(l, q.Limits, now) {
				continue
			}
			if receipts[l.Window] > now {
				continue
			}
			if res, err := m.hubWarmupProfile(ctx, pi.provider, pi.repSeat, pi.account, l.Window, false); err == nil && res.Quota != nil {
				for _, rl := range res.Quota.Limits {
					if rl.ResetsAt > now && (next == 0 || rl.ResetsAt < next) {
						next = rl.ResetsAt
					}
				}
			}
		}
	}
	wait := 15 * time.Minute
	if next > 0 {
		wait = time.Until(time.Unix(next+45, 0))
	}
	return min(max(wait, 3*time.Minute), 15*time.Minute)
}

// recoveryExpiry extracts access/refresh token expiry times from a Hub's parked (possibly
// encrypted) recovery copy without exposing the secret bytes.
func (m *Manager) recoveryExpiry(provider, parked string) tokenExpiry {
	data, _, err := m.readRecovery(parked)
	if err != nil || len(data) == 0 {
		return tokenExpiry{}
	}
	return expiryOf(provider, data)
}

// cachedHubProfile returns the Hub's profile metadata cached on this device (either directly
// on the Hub or last synced from the Hub onto a client device).
func (m *Manager) cachedHubProfile(provider, account string) (HubProfile, bool) {
	key := profileKey(provider, account)
	m.seatHub.pmu.Lock()
	defer m.seatHub.pmu.Unlock()
	if m.assignmentHub() {
		p, ok := m.loadHubProfiles().Profiles[key]
		return p, ok
	}
	p, ok := m.seatHub.profiles.Profiles[key]
	return p, ok
}

// syncHubProfileGroups pulls the Hub's canonical profile groups and per-profile settings onto
// a client device (at most once per 5 minutes unless forced) so custom groups, Paid/Free
// workspaces and Hub warm-up state stay consistent across all linked devices.
func (m *Manager) syncHubProfileGroups(ctx context.Context) {
	if !m.onHubPolicy() || m.PeerJSON == nil {
		return
	}
	hub := m.hubID()
	if hub == "" {
		return
	}
	m.seatHub.pmu.Lock()
	recent := !m.seatHub.profilesSynced.IsZero() && time.Since(m.seatHub.profilesSynced) < 5*time.Minute
	m.seatHub.pmu.Unlock()
	if recent {
		return
	}
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var st HubProfilesStore
	if err := m.PeerJSON(c, hub, http.MethodGet, Prefix+"/seat-hub/profiles", nil, &st); err != nil {
		return
	}
	st.Groups = cleanProfileGroups(st.Groups)
	if st.Profiles == nil {
		st.Profiles = map[string]HubProfile{}
	}
	m.seatHub.pmu.Lock()
	m.seatHub.profiles = st
	m.seatHub.profilesSynced = time.Now()
	m.seatHub.pmu.Unlock()
	// A profile deleted on any device while this one was away goes here too.
	m.applyTombstones(st.Deleted)
	// Persist canonical group names locally without echoing back to the Hub.
	cur := m.ProfileGroups()
	if !slices.Equal(cur, st.Groups) {
		s := m.Settings()
		s.ProfileGroups = st.Groups
		_ = m.SaveSettings(s)
	}
	// Sync fleet-wide unmetered Wi-Fi list when enabled in Settings → Sync: pull newer Hub
	// settings, or seed the Hub once if this device has a list and the Hub does not yet.
	if m.ServerSyncConfig().UnmeteredWiFiOn() {
		if st.FreeWiFiSet {
			if m.OnFreeWiFiSync != nil {
				m.OnFreeWiFiSync(slices.Clone(st.FreeWiFi), st.FreeWiFiUpdated)
			}
		} else if m.GetFreeWiFi != nil {
			if local, upd := m.GetFreeWiFi(); len(local) > 0 {
				if upd == 0 {
					upd = time.Now().UnixMilli()
				}
				go m.pushHubProfile(context.Background(), HubProfileUpdate{FreeWiFi: &local, FreeWiFiUpdated: upd})
			}
		}
	}
}

// SyncFreeWiFiUpdate propagates a local unmetered Wi-Fi change to the Seat Hub (or stores it
// directly when this device is the Hub) so all linked devices share the same list.
func (m *Manager) SyncFreeWiFiUpdate(list []string, updated int64) {
	cp := slices.Clone(list)
	if cp == nil {
		cp = []string{}
	}
	if updated == 0 {
		updated = time.Now().UnixMilli()
	}
	if m.assignmentHub() || m.Settings().ServerAgent() {
		_, _ = m.saveHubProfileUpdate(HubProfileUpdate{FreeWiFi: &cp, FreeWiFiUpdated: updated})
		return
	}
	if !m.ServerSyncConfig().UnmeteredWiFiOn() {
		return
	}
	go m.pushHubProfile(context.Background(), HubProfileUpdate{FreeWiFi: &cp, FreeWiFiUpdated: updated})
}

// pushHubProfile forwards a profile group or warm-up change from a client device to the Hub
// and refreshes this device's cached copy of HubProfilesStore from the Hub's response.
func (m *Manager) pushHubProfile(ctx context.Context, upd HubProfileUpdate) {
	if !m.onHubPolicy() || m.PeerJSON == nil {
		return
	}
	hub := m.hubID()
	if hub == "" {
		return
	}
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var st HubProfilesStore
	if err := m.PeerJSON(c, hub, http.MethodPost, Prefix+"/seat-hub/profile", upd, &st); err == nil {
		st.Groups = cleanProfileGroups(st.Groups)
		if st.Profiles == nil {
			st.Profiles = map[string]HubProfile{}
		}
		m.seatHub.pmu.Lock()
		m.seatHub.profiles = st
		m.seatHub.profilesSynced = time.Now()
		m.seatHub.pmu.Unlock()
	}
}

func (m *Manager) profileRoutes(mux *http.ServeMux) {
	m.profileDeleteRoutes(mux)
	m.seatDeleteRoutes(mux)
	mux.HandleFunc("GET "+Prefix+"/seat-hub/profiles", func(w http.ResponseWriter, r *http.Request) {
		m.seatHub.pmu.Lock()
		st := m.loadHubProfiles()
		m.seatHub.pmu.Unlock()
		send(w, st)
	})
	mux.HandleFunc("POST "+Prefix+"/seat-hub/profile", func(w http.ResponseWriter, r *http.Request) {
		var req HubProfileUpdate
		if !decode(w, r, &req) {
			return
		}
		st, err := m.saveHubProfileUpdate(req)
		if err == nil && req.FreeWiFi != nil && st.FreeWiFiSet && m.OnFreeWiFiSync != nil {
			m.OnFreeWiFiSync(slices.Clone(st.FreeWiFi), st.FreeWiFiUpdated)
		}
		reply(w, st, err)
	})
	mux.HandleFunc("POST "+Prefix+"/seat-hub/refresh-profile", func(w http.ResponseWriter, r *http.Request) {
		var req hubSeatRequest
		if !decode(w, r, &req) {
			return
		}
		requester := r.Header.Get(PeerHeader)
		if !m.assignmentHub() || m.PeerJSON == nil || !slices.Contains(loanProviders, loginFamily(req.Provider)) {
			fail(w, ErrBadRequest)
			return
		}
		reading, err := m.hubRefreshProfile(r.Context(), req.Provider, req.Name, req.Account, requester)
		reply(w, reading, err)
	})
	mux.HandleFunc("POST "+Prefix+"/seat-hub/warmup-profile", func(w http.ResponseWriter, r *http.Request) {
		var req hubSeatRequest
		if !decode(w, r, &req) {
			return
		}
		if m.assignmentHub() {
			res, err := m.hubWarmupProfile(r.Context(), req.Provider, req.Name, req.Account, req.Window, true)
			reply(w, res, err)
			return
		}
		// Local device forwarding to Hub so any linked device can trigger a profile warm-up.
		hub := m.hubID()
		if hub == "" || hub == m.selfID() || m.PeerJSON == nil {
			fail(w, fmt.Errorf("%w: no seat Hub is configured", ErrBadRequest))
			return
		}
		var res hubWarmupResult
		err := m.PeerJSON(r.Context(), hub, http.MethodPost, Prefix+"/seat-hub/warmup-profile", req, &res)
		reply(w, res, err)
	})
}

func firstNonZero(vals ...int64) int64 {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}
