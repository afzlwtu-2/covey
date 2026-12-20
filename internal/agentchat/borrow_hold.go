// Holds a Claude or Codex sign-in on one device until the borrower returns it.
package agentchat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const defaultLoanProfile = "~default"

const parkedSignin = ".covey-lent"
const returningSignin = ".covey-returning"

type heldBorrow struct {
	Borrow
	ID         string   `json:"id"`
	Original   [32]byte `json:"original"`
	Credential string   `json:"credential,omitempty"`
	Ready      bool     `json:"ready,omitempty"`
	Assigned   bool     `json:"assigned,omitempty"`
}

func storeBorrowRecord(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return storeBorrowFile(path, data)
}

func storeBorrowFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// Sync both file and directory before acknowledging a change of custody.
	f, err := os.CreateTemp(filepath.Dir(path), ".borrow-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncBorrowDir(filepath.Dir(path))
}

func syncBorrowDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

func moveBorrowFile(from, to string) error {
	if err := unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	return syncBorrowDir(filepath.Dir(to))
}

func lendNameOK(name string) bool {
	return name == defaultLoanProfile || loginNameRE.MatchString(name)
}

func (m *Manager) defaultLoanDir(provider string) string {
	switch loginFamily(provider) {
	case "codex":
		return m.configDir("CODEX_HOME", ".codex")
	case "qwen":
		return m.configDir("QWEN_HOME", ".qwen")
	default:
		if dir := envValue(m.Launcher.environ(), "CLAUDE_SECURESTORAGE_CONFIG_DIR"); dir != "" {
			return dir
		}
		return m.configDir("CLAUDE_CONFIG_DIR", ".claude")
	}
}

func borrowLabel(name string) string {
	if name == defaultLoanProfile {
		return "Default"
	}
	return name
}

func loanID(id string) bool {
	_, err := hex.DecodeString(id)
	return len(id) == 16 && err == nil
}

func (m *Manager) heldBorrowRoot() string {
	return filepath.Join(m.State, "agentchat", "held-borrows")
}

func (m *Manager) heldBorrowDir(b heldBorrow) string {
	return filepath.Join(m.heldBorrowRoot(), b.Provider, b.Local)
}

func (m *Manager) heldBorrow(provider, name string) *heldBorrow {
	provider = loginFamily(provider)
	if !slices.Contains(loanProviders, provider) || !loginNameRE.MatchString(name) {
		return nil
	}
	var b heldBorrow
	readJSON(filepath.Join(m.heldBorrowRoot(), provider, name, "borrow.json"), &b)
	if !loanID(b.ID) || b.Provider != provider || b.Local != name {
		return nil
	}
	return &b
}

func (m *Manager) heldBorrows(provider string) []heldBorrow {
	var out []heldBorrow
	if !slices.Contains(loanProviders, provider) {
		return out
	}
	entries, _ := os.ReadDir(filepath.Join(m.heldBorrowRoot(), provider))
	for _, entry := range entries {
		if b := m.heldBorrow(provider, entry.Name()); b != nil {
			out = append(out, *b)
		}
	}
	return out
}

func (m *Manager) acquireSignin(ctx context.Context, req Borrow) (Borrow, error) {
	m.borrowActionMu.Lock()
	defer m.borrowActionMu.Unlock()
	if !slices.Contains(loanProviders, req.Provider) || !lendNameOK(req.Name) || req.Peer == "" || m.PeerJSON == nil {
		return Borrow{}, fmt.Errorf("%w: select a paired device and a sign-in it lends", ErrBadRequest)
	}
	b := heldBorrow{Borrow: Borrow{Provider: req.Provider, Name: req.Name, Peer: req.Peer, PeerName: m.deviceName(req.Peer)}, ID: newID()}
	b.Local = "borrower-" + b.ID
	if req.Assign {
		// The local name outlives any one lease so saved chats and model choices
		// can use the same sign-in again when the seat comes back.
		id := sha256.Sum256([]byte(req.Peer + "\x00" + req.Provider + "\x00" + req.Name))
		b.Local = fmt.Sprintf("borrower-%x", id[:8])
	}
	for _, old := range m.heldBorrows(req.Provider) {
		if old.Peer == b.Peer && old.Name == b.Name {
			b = old
			break
		}
	}
	b.Force = false
	b.Assign = req.Assign
	return b.Borrow, m.completeBorrow(ctx, b, req.Force)
}

func (m *Manager) completeBorrow(ctx context.Context, b heldBorrow, force bool) error {
	dir := m.heldBorrowDir(b)
	if _, err := os.Stat(filepath.Join(dir, returningSignin)); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: finish returning this sign-in first", ErrBusy)
	}
	if _, err := os.Stat(filepath.Join(dir, b.credential())); b.credential() != "" && err == nil {
		if b.Ready {
			return nil
		}
		b.Ready = true
		return storeBorrowRecord(filepath.Join(dir, "borrow.json"), b)
	} else if b.credential() != "" && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if b.Ready {
		return errors.New("the borrowed credential file is missing")
	}
	if err := storeBorrowRecord(filepath.Join(dir, "borrow.json"), b); err != nil {
		return err
	}
	if b.Provider == "codex" {
		if err := linkShared(m.sharedCodexHome(), dir); err != nil {
			return err
		}
	}
	path := Prefix + "/signins/" + b.Provider + "/" + b.Name + "/lend"
	ctx, cancel := context.WithTimeout(ctx, lendTakeWait)
	defer cancel()
	var rep LendReply
	if err := m.PeerJSON(ctx, b.Peer, http.MethodPost, path, LendRequest{Action: "hold", Lease: b.ID, Force: force, Assign: b.Assign}, &rep); err != nil {
		return err
	}
	b.Credential = loanFilename(b.Provider, rep.Credential)
	if rep.Lease != b.ID || b.Credential == "" || !validLoanCredential(b.Provider, b.Credential, rep.Credentials) {
		return errors.New("the lender returned an invalid sign-in")
	}
	if b.Provider == "qwen" {
		if err := m.initializeQwenLoan(dir, b.Credential); err != nil {
			return err
		}
	}
	b.Original = sha256.Sum256(rep.Credentials)
	b.Assigned = rep.Assigned
	if b.Assigned {
		if err := storeBorrowRecord(filepath.Join(dir, "assignment.json"), b.Borrow); err != nil {
			return err
		}
	}
	if err := storeBorrowRecord(filepath.Join(dir, "borrow.json"), b); err != nil {
		return err
	}
	m.mergeWarmup(b.Provider, b.Local, rep.Warmup)
	_ = m.setSeat(b.Provider, b.Local, seatMeta{Account: firstNonEmpty(rep.Account, borrowLabel(b.Name)), ID: rep.SeatID, Home: firstNonEmpty(rep.Home, b.Peer)})
	if rep.Known != nil {
		m.seedKnownModels(b.Provider, b.Local, *rep.Known)
	}
	if err := storeBorrowFile(filepath.Join(dir, b.credential()), rep.Credentials); err != nil {
		return err
	}
	b.Ready = true
	if err := storeBorrowRecord(filepath.Join(dir, "borrow.json"), b); err != nil {
		return err
	}
	m.notifyTokenWatch()
	m.wakeKeeper()
	return nil
}

func (m *Manager) returnSignin(ctx context.Context, provider, name string) error {
	return m.releaseSignin(ctx, provider, name, "")
}

func (m *Manager) releaseSignin(ctx context.Context, provider, name, expected string) error {
	m.borrowActionMu.Lock()
	defer m.borrowActionMu.Unlock()
	b := m.heldBorrow(provider, name)
	if expected != "" && (b == nil || b.ID != expected) {
		return ErrConflict
	}
	if b == nil || m.PeerJSON == nil {
		return fmt.Errorf("%w: no such borrowed sign-in", ErrBadRequest)
	}
	dir := m.heldBorrowDir(*b)
	current := filepath.Join(dir, b.credential())
	if b.credential() == "" {
		current = filepath.Join(dir, ".no-credential")
	}
	parked := filepath.Join(dir, returningSignin)
	if b.Assigned {
		if err := m.parkIdleSeatChats(*b); err != nil {
			return err
		}
	}
	if m.signinBusy(provider, name, dir) {
		return fmt.Errorf("%w: close chats and terminal agents using this sign-in before returning it", ErrBusy)
	}
	if provider == "agy" {
		if err := m.retireAgyLoanKeyring(name); err != nil {
			return err
		}
	}
	if _, err := os.Lstat(parked); errors.Is(err, os.ErrNotExist) {
		if err := moveBorrowFile(current, parked); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if b.Ready {
				return errors.New("the borrowed credential file is missing")
			}
			// A lost take response can leave a pending record without local credentials.
			// Return the lender's parked original by the same request ID.
		}
	} else if err != nil {
		return err
	}
	if selection := m.terminalChoice(); selection[b.Provider] == b.Local {
		delete(selection, b.Provider)
		if err := storeBorrowRecord(m.terminalFile(), selection); err != nil {
			return err
		}
		if err := m.writeTerminalEnv(selection); err != nil {
			return err
		}
	}
	data, err := readLoanCredential(parked)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(data) != 0 {
		if cleaned, ok := cleanLoanCredential(b.Provider, b.credential(), data); ok {
			data = cleaned
		}
	}
	if sha256.Sum256(data) == b.Original {
		data = nil
	}
	reply := LendReply{}
	path := Prefix + "/signins/" + b.Provider + "/" + b.Name + "/lend"
	ctx, cancel := context.WithTimeout(ctx, lendTakeWait)
	defer cancel()
	err = m.PeerJSON(ctx, b.Peer, http.MethodPost, path, LendRequest{
		Action: "release-hold", Lease: b.ID, Credentials: data, Warmup: m.warmupReceipts(provider, name),
		Quota: m.localQuota(provider, name),
	}, &reply)
	if err != nil {
		return err
	}
	// Keep the local account directory in place for any saved file paths, but clear its login.
	if err := os.Remove(parked); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_ = m.setSeat(provider, name, seatMeta{})
	err = os.Remove(filepath.Join(dir, "borrow.json"))
	m.notifyTokenWatch()
	return err
}

func (m *Manager) holdLend(provider, name, peer, peerName string, req LendRequest) (LendReply, error) {
	if !slices.Contains(loanProviders, provider) || !lendNameOK(name) || !loanID(req.Lease) {
		return LendReply{}, fmt.Errorf("%w: invalid sign-in or loan", ErrBadRequest)
	}
	m.lendMu.Lock()
	defer m.lendMu.Unlock()
	key := leaseKey(provider, name)
	leases := m.leases()
	cur := leases[key]
	if name == defaultLoanProfile {
		name = ""
	}
	dir := m.loanDir(provider, name)
	if cur.Persistent && cur.OwnerDir != "" {
		dir = cur.OwnerDir
	}
	if dir == "" || provider == "agy" && name == "" {
		return LendReply{}, fmt.Errorf("%w: select a lendable profile", ErrBadRequest)
	}
	receipt := filepath.Join(filepath.Dir(m.leasesFile()), "returned", req.Lease+".json")
	var returned Lease
	readJSON(receipt, &returned)
	if returned.Holder == peer && returned.ID == req.Lease && returned.Key == key {
		if req.Action == "give" && returned.Given {
			meta := m.seatMetas()[key]
			return LendReply{Account: firstNonEmpty(meta.Account, name), SeatID: meta.ID}, nil
		}
		if req.Action == "release-hold" && !returned.Given {
			if cur.ID == returned.ID {
				delete(leases, key)
				return LendReply{}, storeBorrowRecord(m.leasesFile(), leases)
			}
			return LendReply{}, nil
		}
		return LendReply{}, ErrConflict
	}
	same := cur.Persistent && cur.Holder == peer && cur.ID == req.Lease
	file := loanFilename(provider, cur.Credential)
	if !same {
		file = m.selectedLoanFile(provider, dir)
	}
	cred, parked := ownerLoanPaths(provider, dir, file)
	if req.Action == "hold" {
		if cur.active() && !same {
			return LendReply{}, fmt.Errorf("%w: this sign-in is lent to %s", ErrBusy, firstNonEmpty(cur.HolderName, cur.Holder))
		}
		if !same {
			if !m.canLend(provider, name) || file == "" {
				return LendReply{}, fmt.Errorf("%w: this device does not lend %s", ErrBadRequest, key)
			}
			// This check runs inside lendMu, including starting (not yet live) Covey agents.
			if m.signinBusyLocked(provider, name, dir) {
				// A seat in an open chat's sign-ins stays here, even when forced.
				if title := m.chatUsingSignin(provider, name); title != "" {
					return LendReply{}, fmt.Errorf("%w: a chat on %s uses this seat (%s)", ErrBusy, m.deviceNameSelf(), title)
				}
				if !req.Force {
					return LendReply{}, fmt.Errorf("%w: close chats and terminal agents using this sign-in on the lending device", ErrBusy)
				}
				m.lendMu.Unlock()
				m.forceStopSignin(provider, name, dir)
				m.lendMu.Lock()
				leases = m.leases()
				cur = leases[key]
				if cur.active() && !(cur.Persistent && cur.Holder == peer && cur.ID == req.Lease) {
					return LendReply{}, fmt.Errorf("%w: this sign-in is lent to %s", ErrBusy, firstNonEmpty(cur.HolderName, cur.Holder))
				}
				if m.signinBusyLocked(provider, name, dir) {
					return LendReply{}, fmt.Errorf("%w: could not stop chats or terminal agents using this sign-in on the lending device", ErrBusy)
				}
			}
			if provider == "agy" {
				if m.agyLoanOnDesktop(name) {
					return LendReply{}, fmt.Errorf("%w: the desktop keyring also uses this Antigravity sign-in; switch it to another account first", ErrBusy)
				}
				if err := m.retireAgyLoanKeyring(name); err != nil {
					return LendReply{}, err
				}
			}
			data, err := readLoanCredential(cred)
			if err != nil {
				return LendReply{}, err
			}
			if !validLoanCredential(provider, file, data) {
				return LendReply{}, errors.New("this profile does not hold a supported OAuth sign-in")
			}
			cur = Lease{ID: req.Lease, Key: key, Holder: peer, HolderName: peerName, Since: time.Now().Unix(), Persistent: true, Credential: file, OwnerDir: dir,
				Assigned: req.Assign && m.assignsSeats(provider)}
			if cur.Assigned {
				meta := m.seatMetas()[key]
				if meta.Home == "" {
					meta.Home = peer
					if err := m.setSeat(provider, name, meta); err != nil {
						return LendReply{}, err
					}
				}
			}
			leases[key] = cur
			if err := storeBorrowRecord(m.leasesFile(), leases); err != nil {
				return LendReply{}, err
			}
		}
		if cur.Returning {
			return LendReply{}, fmt.Errorf("%w: this sign-in is being returned", ErrBusy)
		}
		if _, err := os.Lstat(parked); errors.Is(err, os.ErrNotExist) {
			if err := moveBorrowFile(cred, parked); err != nil {
				return LendReply{}, err
			}
		} else if err != nil {
			return LendReply{}, err
		}
		data, sealed, err := m.readRecovery(parked)
		if err == nil {
			if cur.Assigned && !sealed {
				if err := m.writeRecovery(parked, data); err != nil {
					return LendReply{}, err
				}
			}
			if cleaned, ok := cleanLoanCredential(provider, file, data); ok {
				data = cleaned
			}
		}
		meta := m.seatMetas()[key]
		return LendReply{Lease: cur.ID, Credentials: data, Credential: file, Warmup: m.warmupReceipts(provider, name),
			Known: m.knownForAccount(provider, name), Account: firstNonEmpty(meta.Account, name), SeatID: meta.ID, Home: meta.Home, Assigned: cur.Assigned}, err
	}
	if req.Action == "warmup-claim" {
		if !same || cur.Returning || !cur.Assigned {
			return LendReply{}, ErrConflict
		}
		return m.claimHubWarmup(provider, name, req.Window)
	}
	if req.Action == "sync-hold" || req.Action == "report-quota" {
		if !same || cur.Returning {
			return LendReply{}, fmt.Errorf("%w: the loan of %s has ended", ErrConflict, key)
		}
		if req.Quota != nil {
			if err := m.storeSeatQuota(provider, name, peer, peerName, *req.Quota); err != nil {
				return LendReply{}, err
			}
		}
		if cur.Assigned && len(req.Warmup) != 0 {
			if err := m.recordHubWarmup(provider, name, req.Warmup); err != nil {
				return LendReply{}, err
			}
		}
		if req.Action == "report-quota" {
			return LendReply{}, nil
		}
		return LendReply{}, m.syncHold(provider, name, parked, file, cur.Assigned, req)
	}
	if req.Action == "give" {
		if !same {
			return LendReply{}, fmt.Errorf("%w: the loan of %s has ended", ErrConflict, key)
		}
		if cur.Returning {
			return LendReply{}, fmt.Errorf("%w: this sign-in is being returned", ErrBusy)
		}
		return m.giveLend(provider, name, key, peer, cur, receipt, leases)
	}
	if !same {
		if len(req.Credentials) != 0 {
			return LendReply{}, ErrConflict
		}
		// An interrupted request may not have reached the lender. Record the
		// cancellation so a retry cannot acquire it after the borrower leaves.
		return LendReply{}, storeBorrowRecord(receipt, Lease{ID: req.Lease, Holder: peer, Key: key})
	}
	if len(req.Credentials) != 0 && !validLoanCredential(provider, file, req.Credentials) {
		return LendReply{}, fmt.Errorf("%w: invalid returned sign-in file", ErrBadRequest)
	}
	if req.Quota != nil {
		_ = m.storeSeatQuota(provider, name, peer, peerName, *req.Quota)
	}
	if !cur.Returning {
		if _, err := os.Lstat(parked); err == nil && len(req.Credentials) != 0 {
			write := storeBorrowFile
			if cur.Assigned {
				write = m.writeRecovery
			}
			if err := write(parked, req.Credentials); err != nil {
				return LendReply{}, err
			}
		}
		cur.Returning = true
		leases[key] = cur
		if err := storeBorrowRecord(m.leasesFile(), leases); err != nil {
			return LendReply{}, err
		}
	}
	if _, err := os.Lstat(parked); err == nil {
		if err := m.restoreRecovery(parked, cred); err != nil {
			return LendReply{}, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return LendReply{}, err
	}
	if _, err := readLoanCredential(cred); err != nil {
		return LendReply{}, err
	}
	m.mergeWarmup(provider, name, req.Warmup)
	if err := storeBorrowRecord(receipt, cur); err != nil {
		return LendReply{}, err
	}
	delete(leases, key)
	err := storeBorrowRecord(m.leasesFile(), leases)
	m.wakeKeeper()
	return LendReply{}, err
}

func readLoanCredential(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 256<<10 {
		return nil, errors.New("sign-in file must be a regular file no larger than 256 KiB")
	}
	data, err := os.ReadFile(path)
	if err == nil && !json.Valid(data) {
		err = errors.New("invalid sign-in file")
	}
	return data, err
}

func (m *Manager) signinBusy(provider, name, dir string) bool {
	m.lendMu.Lock()
	defer m.lendMu.Unlock()
	return m.signinBusyLocked(provider, name, dir)
}

func (m *Manager) signinBusyLocked(provider, name, dir string) bool {
	return m.signinRuns[dir] != 0 || m.localUse(provider, name) != "" || processUsesSignin(provider, dir, name == "")
}

// forceStopSignin stops live or starting Covey chats and unmanaged terminal agent processes
// holding a sign-in so an explicitly confirmed force-borrow from a paired device can proceed.
func (m *Manager) forceStopSignin(provider, name, dir string) {
	stopChats := func() {
		var ids []string
		m.mu.Lock()
		for id, s := range m.sessions {
			info := s.Info()
			if (info.Live || info.Status == StatusStarting) &&
				loginFamily(info.Provider) == loginFamily(provider) &&
				info.Account == name {
				ids = append(ids, id)
			}
		}
		m.mu.Unlock()
		for _, id := range ids {
			_ = m.Stop(id)
		}
	}
	stopChats()
	for _, pid := range signinProcessPIDsForProvider(provider, dir, name == "") {
		_ = unix.Kill(pid, unix.SIGTERM)
	}
	deadline := time.Now().Add(3 * time.Second)
	killAt := time.Now().Add(1500 * time.Millisecond)
	killed := false
	for time.Now().Before(deadline) {
		if !m.signinBusy(provider, name, dir) {
			return
		}
		stopChats()
		if !killed && time.Now().After(killAt) {
			killed = true
			for _, pid := range signinProcessPIDsForProvider(provider, dir, name == "") {
				_ = unix.Kill(pid, unix.SIGKILL)
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func signinProcessPIDsForProvider(provider, dir string, defaultProfile bool) []int {
	key, fromHome := "CODEX_HOME", ".codex"
	switch loginFamily(provider) {
	case "agy":
		return nil // The private bus address is checked as the keyring is retired.
	case "qwen":
		key, fromHome = "QWEN_HOME", ".qwen"
	case "claude":
		key, fromHome = "CLAUDE_SECURESTORAGE_CONFIG_DIR", ".claude"
	}
	return scanSigninProcessPIDs(provider, key, dir, fromHome, defaultProfile)
}

// Check unmanaged terminal processes owned by this UID. Shells can retain the
// environment after returning a sign-in, so only provider processes count.
func processUsesSignin(provider, dir string, defaultProfile bool) bool {
	return len(signinProcessPIDsForProvider(provider, dir, defaultProfile)) > 0
}

func userProcessHasEnv(provider, key, value string) bool {
	return len(scanSigninProcessPIDs(provider, key, value, "", false)) > 0
}

func scanSigninProcessPIDs(provider, key, dir, fromHome string, defaultProfile bool) []int {
	self := os.Getpid()
	key += "="
	processes, _ := os.ReadDir("/proc")
	var pids []int
	for _, p := range processes {
		pid, err := strconv.Atoi(p.Name())
		if err != nil || pid == self {
			continue
		}
		base := filepath.Join("/proc", p.Name())
		comm, _ := os.ReadFile(filepath.Join(base, "comm"))
		if n := strings.TrimSpace(string(comm)); !strings.Contains(n, loginFamily(provider)) {
			if n != "node" && n != "bun" {
				continue
			}
			args, _ := os.ReadFile(filepath.Join(base, "cmdline"))
			if !bytes.Contains(args, []byte(loginFamily(provider))) {
				continue
			}
		}
		env, _ := os.ReadFile(filepath.Join(base, "environ"))
		agentDir, config, home := "", "", ""
		for value := range bytes.SplitSeq(env, []byte{0}) {
			envVar := string(value)
			if value, found := strings.CutPrefix(envVar, key); found {
				agentDir = value
			}
			if value, found := strings.CutPrefix(envVar, "HOME="); found {
				home = value
			}
			if value, found := strings.CutPrefix(envVar, "CLAUDE_CONFIG_DIR="); found && fromHome == ".claude" {
				config = value
			}
		}
		if defaultProfile && home != "" {
			agentDir = firstNonEmpty(agentDir, config, filepath.Join(home, fromHome))
		}
		if agentDir != "" && (agentDir == dir || filepath.Clean(agentDir) == dir) {
			pids = append(pids, pid)
		}
	}
	return pids
}

func (m *Manager) pinSigninLocked(dir string) func() {
	if m.signinRuns == nil {
		m.signinRuns = map[string]int{}
	}
	m.signinRuns[dir]++
	return func() {
		m.lendMu.Lock()
		defer m.lendMu.Unlock()
		m.signinRuns[dir]--
		if m.signinRuns[dir] == 0 {
			delete(m.signinRuns, dir)
		}
	}
}

type tokenExpiry struct {
	Access  int64 `json:"access_expires_at,omitempty"`
	Refresh int64 `json:"refresh_expires_at,omitempty"`
}

func expiryOf(provider string, data []byte) tokenExpiry {
	if provider == "qwen" || provider == "agy" {
		return expiryOfPortableSignin(provider, data)
	}
	var doc struct {
		Claude struct {
			Access         string `json:"accessToken"`
			Refresh        string `json:"refreshToken"`
			Expires        int64  `json:"expiresAt"`
			RefreshExpires int64  `json:"refreshTokenExpiresAt"`
		} `json:"claudeAiOauth"`
		Codex struct {
			Access         string `json:"access_token"`
			Refresh        string `json:"refresh_token"`
			AccessExpires  int64  `json:"access_token_expires_at"`
			RefreshExpires int64  `json:"refresh_token_expires_at"`
		} `json:"tokens"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return tokenExpiry{}
	}
	if provider == "claude" {
		return tokenExpiry{firstExpiry(doc.Claude.Expires, doc.Claude.Access), firstExpiry(doc.Claude.RefreshExpires, doc.Claude.Refresh)}
	}
	return tokenExpiry{firstExpiry(doc.Codex.AccessExpires, doc.Codex.Access), firstExpiry(doc.Codex.RefreshExpires, doc.Codex.Refresh)}
}

func validBorrowOAuth(provider string, data []byte) bool {
	var doc struct {
		Claude struct {
			Access string `json:"accessToken"`
		} `json:"claudeAiOauth"`
		Codex struct {
			Access string `json:"access_token"`
		} `json:"tokens"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return false
	}
	return provider == "claude" && doc.Claude.Access != "" || provider == "codex" && doc.Codex.Access != ""
}

func firstExpiry(expiry int64, token string) int64 {
	if expiry >= 1e12 {
		return expiry / 1000
	}
	if expiry > 0 {
		return expiry
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return 0
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return 0
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	_ = json.Unmarshal(payload, &claims)
	return max(0, claims.Exp)
}

func (m *Manager) warmupReceipts(provider, account string) map[string]int64 {
	if st := m.keeperState()[accountKey(provider, account)]; st != nil {
		return st.Receipts
	}
	return nil
}

func (m *Manager) mergeWarmup(provider, account string, incoming map[string]int64) {
	now := time.Now().Unix()
	for window, until := range incoming {
		if strings.HasPrefix(window, "5h") && len(window) < 32 && until > now && until <= now+5*3600 {
			m.editKeeper(accountKey(provider, account), func(s *keepState) { s.Receipts[window] = max(s.Receipts[window], until) })
		}
	}
}

func (m *Manager) holdBorrowRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+Prefix+"/borrow/signin", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		var req Borrow
		if decode(w, r, &req) {
			b, err := m.acquireSignin(r.Context(), req)
			reply(w, b, err)
		}
	})
	// Seats (seat_move.go): move one of this device's sign-ins to another device, keep a
	// borrowed one, hand a borrowed one to a third device, cancel a move, receive one.
	mux.HandleFunc("POST "+Prefix+"/seats/move", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		var req struct {
			Provider string `json:"provider"`
			Name     string `json:"name"`
			To       string `json:"to"`
			Cancel   bool   `json:"cancel,omitempty"`
			Borrowed bool   `json:"borrowed,omitempty"` // a borrowed seat: return it to To
			Keep     bool   `json:"keep,omitempty"`     // a borrowed seat: keep it here
		}
		if !decode(w, r, &req) {
			return
		}
		switch {
		case req.Cancel:
			reply(w, map[string]string{"status": "cancelled"}, m.CancelMove(r.Context(), req.Provider, req.Name))
		case req.Keep:
			name, err := m.KeepSeat(r.Context(), req.Provider, req.Name)
			reply(w, SeatReceipt{Name: name}, err)
		case req.Borrowed:
			rc, err := m.ReturnSeatTo(r.Context(), req.Provider, req.Name, req.To)
			reply(w, rc, err)
		default:
			rc, err := m.MoveSeat(r.Context(), req.Provider, req.Name, req.To)
			reply(w, rc, err)
		}
	})
	mux.HandleFunc("POST "+Prefix+"/seats/receive", func(w http.ResponseWriter, r *http.Request) {
		var req SeatTransfer
		if decode(w, r, &req) {
			rc, err := m.ReceiveSeat(r.Header.Get(PeerHeader), req)
			reply(w, rc, err)
		}
	})
	mux.HandleFunc("DELETE "+Prefix+"/borrow/signin/{provider}/{account}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		reply(w, map[string]string{"status": "returned"}, m.returnSignin(r.Context(), r.PathValue("provider"), r.PathValue("account")))
	})
}

func (m *Manager) signinExpiry(provider, dir, name string) tokenExpiry {
	data, _ := readLoanCredential(filepath.Join(dir, name))
	return expiryOf(provider, data)
}

func (m *Manager) heldBorrowEnv(b heldBorrow) (map[string]string, error) {
	dir := m.heldBorrowDir(b)
	if !b.Ready || !fileExists(filepath.Join(dir, b.credential())) || fileExists(filepath.Join(dir, returningSignin)) {
		return nil, fmt.Errorf("%w: complete or return this borrowed sign-in in Accounts", ErrBusy)
	}
	switch b.Provider {
	case "codex":
		return map[string]string{"CODEX_HOME": dir, "CODEX_SQLITE_HOME": m.sharedCodexHome()}, nil
	case "qwen":
		return map[string]string{"QWEN_HOME": dir}, nil
	case "agy":
		return nil, fmt.Errorf("%w: open an Antigravity chat to use its private keyring", ErrBadRequest)
	default:
		return map[string]string{"CLAUDE_SECURESTORAGE_CONFIG_DIR": dir}, nil
	}
}

func (m *Manager) prepareHeldBorrow(ctx context.Context, p Provider, b heldBorrow) (Provider, func(), error) {
	m.borrowActionMu.Lock()
	defer m.borrowActionMu.Unlock()
	noop := func() {}
	if b.Provider == "agy" {
		if !b.Ready || !fileExists(filepath.Join(m.heldBorrowDir(b), b.credential())) {
			return p, noop, fmt.Errorf("%w: complete the borrowed Antigravity sign-in first", ErrBusy)
		}
		env, hold, err := m.agyAccountEnv(ctx, b.Local)
		if err != nil {
			return p, noop, err
		}
		p.Env = withEnv(p.Env, env)
		p.hold = hold
		return p, noop, nil
	}
	env, err := m.heldBorrowEnv(b)
	if err != nil {
		return p, noop, err
	}
	m.lendMu.Lock()
	p.hold = m.pinSigninLocked(m.heldBorrowDir(b))
	m.lendMu.Unlock()
	if b.Provider == "qwen" {
		// Pin the checked-out login even when a project declares a different auth type.
		p.Command = append(slices.Clone(p.Command), "--auth-type", qwenLoanKind(b.credential()))
		p.Terminal = append(slices.Clone(p.Terminal), "--auth-type", qwenLoanKind(b.credential()))
	}
	return m.withSigninEnv(p, env), noop, nil
}

func fileExists(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode().IsRegular()
}
