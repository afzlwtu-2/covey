// Seats: several sign-ins of one agent account (each with its own refresh token) are grouped under the account whose limits they share, so one seat can be lent while the others stay; STATE/agentchat/seats.json names each sign-in's account, and a server agent (Settings.Role) lends every seat it keeps.
package agentchat

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// RoleServer marks a server agent (owner, 2026-12-16): a Covey agent without a UI on an
// always-on machine that may also run the relay and be the Seat Hub. Since 2026-12-17 it is
// custody only (hub_custody.go): it keeps and lends every seat, but never runs an agent
// program (chats, terminals, sign-ins, limit reads, warm-ups, protocol checks) or asks a
// provider anything, because the providers would see a server address and sign the owner out.
// The device that borrows a seat reads its limits and refreshes its tokens, then reports both.
// The stored value stays "cloud", what installs before then wrote, so older binaries still
// load it; "server" is accepted as a synonym.
const RoleServer = "cloud"

// roleServerAlias is the readable spelling of RoleServer that SaveSettings stores as RoleServer.
const roleServerAlias = "server"

// ServerAgent reports whether these settings make the device a server agent.
func (s Settings) ServerAgent() bool { return s.Role == RoleServer || s.Role == roleServerAlias }

// seatMeta is what Covey remembers about one sign-in as a seat of an account.
type seatMeta struct {
	// Account is the account this sign-in is a seat of ("" means its own name).
	Account string `json:"account,omitempty"`
	// ID names the seat across devices (16 hex digits); it travels with the seat.
	ID string `json:"id,omitempty"`
	// Home is the device ID the seat returns to by default ("" is this device).
	Home string `json:"home,omitempty"`
}

func (m *Manager) seatsFile() string { return filepath.Join(m.State, "agentchat", "seats.json") }

// seatMetas reads every sign-in's seat record, keyed like leases (agent/name, ~default).
func (m *Manager) seatMetas() map[string]seatMeta {
	out := map[string]seatMeta{}
	readJSON(m.seatsFile(), &out)
	return out
}

// setSeat records (or with a zero meta, forgets) a sign-in's seat record.
func (m *Manager) setSeat(provider, name string, meta seatMeta) error {
	m.seatMu.Lock()
	defer m.seatMu.Unlock()
	all := m.seatMetas()
	key := leaseKey(provider, name)
	if meta == (seatMeta{}) {
		if _, ok := all[key]; !ok {
			return nil
		}
		delete(all, key)
	} else {
		if meta.ID == "" {
			meta.ID = all[key].ID
		}
		if meta.ID == "" {
			meta.ID = newID()
		}
		all[key] = meta
	}
	if err := os.MkdirAll(filepath.Dir(m.seatsFile()), 0o700); err != nil {
		return err
	}
	return storeBorrowRecord(m.seatsFile(), all)
}

// seatLabel is the account a listed sign-in is a seat of.
func seatLabel(a Account, meta seatMeta) string {
	if l := strings.TrimSpace(meta.Account); l != "" {
		return l
	}
	if a.SourceAccount != "" {
		if a.SourceAccount == defaultLoanProfile {
			return "Default"
		}
		return a.SourceAccount
	}
	if a.Account == "" {
		return "Default"
	}
	return a.Account
}

// numberSeats fills each account's seat label, number and count: seats of one account are
// numbered by name, the sign-in named like the account first.
func (m *Manager) numberSeats(out []Account) {
	metas := m.seatMetas()
	groups := map[string][]int{}
	for i := range out {
		meta := metas[leaseKey(out[i].Provider, out[i].Account)]
		out[i].SeatAccount = seatLabel(out[i], meta)
		out[i].SeatID = meta.ID
		k := loginFamily(out[i].Provider) + "/" + strings.ToLower(out[i].SeatAccount)
		groups[k] = append(groups[k], i)
	}
	for _, idx := range groups {
		sort.SliceStable(idx, func(x, y int) bool {
			a, b := out[idx[x]], out[idx[y]]
			if (a.Account == a.SeatAccount) != (b.Account == b.SeatAccount) {
				return a.Account == a.SeatAccount
			}
			return a.Account < b.Account
		})
		for n, i := range idx {
			out[i].Seat = n + 1
			out[i].Seats = len(idx)
		}
	}
}

// nextSeatName picks the name for another seat of account: "gymfi-2", "gymfi-3"…
func (m *Manager) nextSeatName(provider, account string) (string, error) {
	raw := strings.TrimSpace(account)
	var clean strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '@' || r == '-' {
			clean.WriteRune(r)
		} else {
			clean.WriteByte('-')
		}
	}
	base := strings.Trim(clean.String(), "-")
	if base == "" || strings.EqualFold(base, "Default") {
		base = loginFamily(provider)
	}
	if len(base) > 44 {
		base = base[:44]
	}
	for n := 2; n < 100; n++ {
		name := base + "-" + strconv.Itoa(n)
		if !loginNameRE.MatchString(name) {
			return "", fmt.Errorf("%w: %q cannot name a seat", ErrBadRequest, account)
		}
		if m.isCoveySignin(provider, name) || m.login(provider, name) != nil || m.borrowed(provider, name) != nil {
			continue
		}
		if _, ok := m.seatMetas()[leaseKey(provider, name)]; ok && m.signinPending(provider, name) {
			continue
		}
		return name, nil
	}
	return "", errors.New("too many seats for this account")
}

// signinPending reports a sign-in in progress under that name.
func (m *Manager) signinPending(provider, name string) bool {
	m.agyLoginMu.Lock()
	defer m.agyLoginMu.Unlock()
	for _, r := range m.agyLogins {
		if r.Account == name && r.Provider == provider {
			return true
		}
	}
	return false
}

// StartSeat signs in another seat of an existing account: a new sign-in (its own refresh
// token) that shares the account's limits, so one seat can be lent while another stays.
func (m *Manager) StartSeat(ctxSignin func(name string) (AgyLogin, error), provider, of string) (AgyLogin, error) {
	if err := m.denyProviderRun(); err != nil {
		return AgyLogin{}, err
	}
	label := strings.TrimSpace(of)
	if meta := m.seatMetas()[leaseKey(provider, of)]; meta.Account != "" {
		label = meta.Account
	}
	if label == "" {
		label = "Default"
	}
	name, err := m.nextSeatName(provider, label)
	if err != nil {
		return AgyLogin{}, err
	}
	if err := m.setSeat(provider, name, seatMeta{Account: label}); err != nil {
		return AgyLogin{}, err
	}
	l, err := ctxSignin(name)
	if err != nil {
		_ = m.setSeat(provider, name, seatMeta{})
	}
	return l, err
}
