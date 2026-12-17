// Moving seats between the owner's devices: the holder parks its copy, the receiver installs the seat as its own sign-in and becomes its home, and only the receiver's answer lets the giver forget it; a borrower can also keep a borrowed seat (the lender forgets it) or hand it to a third device.
package agentchat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// movableProviders are the agents whose Covey-held sign-ins can move: their whole sign-in is
// one portable file (Claude Code, Codex, Qwen: credentials; Antigravity: its private keyring).
var movableProviders = []string{"claude", "codex", "qwen", "agy"}

// SeatTransfer carries one seat to a device that becomes its holder and home.
type SeatTransfer struct {
	Transfer    string `json:"transfer"` // 16 hex digits, the same on every retry
	Provider    string `json:"provider"`
	Name        string `json:"name"`              // the sign-in's name on the giver
	Account     string `json:"account,omitempty"` // the account it is a seat of
	SeatID      string `json:"seat_id,omitempty"`
	Credential  string `json:"credential,omitempty"` // the file's format name
	Credentials []byte `json:"credentials,omitempty"`
	// Lend is always true: older receivers then keep the seat lendable (their per-seat lend
	// list); since 2026-12-16 every signed-in seat is lendable and receivers ignore it.
	Lend   bool             `json:"lend,omitempty"`
	Warmup map[string]int64 `json:"warmup,omitempty"`
	Known  *KnownModels     `json:"known,omitempty"`
	// Quota is the last limits reading of the seat (a Hub that cannot read keeps it).
	Quota *Quota `json:"quota,omitempty"`
	// Abort asks the receiver to refuse this transfer from now on, or to say it has it.
	Abort bool `json:"abort,omitempty"`
}

// SeatReceipt is the receiver's answer: the name it keeps the seat under, or that it refused.
type SeatReceipt struct {
	Name    string `json:"name,omitempty"`
	Aborted bool   `json:"aborted,omitempty"`
}

// pendingMove is a seat this device parked while it moves to another device.
type pendingMove struct {
	SeatTransfer
	To      string `json:"to"`
	ToName  string `json:"to_name,omitempty"`
	Started int64  `json:"started"`
	Error   string `json:"error,omitempty"`
}

func (m *Manager) movesFile() string { return filepath.Join(m.State, "agentchat", "seat-moves.json") }

func (m *Manager) pendingMoves() map[string]pendingMove {
	out := map[string]pendingMove{}
	readJSON(m.movesFile(), &out)
	return out
}

func (m *Manager) storeMove(key string, p *pendingMove) error {
	all := m.pendingMoves()
	if p == nil {
		delete(all, key)
	} else {
		all[key] = *p
	}
	return storeBorrowRecord(m.movesFile(), all)
}

func (m *Manager) receiptFile(transfer string) string {
	return filepath.Join(m.State, "agentchat", "seat-receipts", transfer+".json")
}

// refused reports whether a device answered no (its state is unchanged), as opposed to a lost
// connection or a failure that may have happened after it stored the seat.
func refused(err error) bool {
	var s interface{ HTTPStatus() int }
	if errors.As(err, &s) {
		return s.HTTPStatus() >= 400 && s.HTTPStatus() < 500
	}
	return errors.Is(err, ErrBadRequest) || errors.Is(err, ErrBusy) || errors.Is(err, ErrConflict)
}

// seatPaths are the live and parked files of a Covey-held sign-in, and its credential format.
func (m *Manager) seatPaths(provider, name string) (cred, parked, file string) {
	dir := m.loanDir(provider, name)
	file = m.selectedLoanFile(provider, dir)
	if file == "" && provider == "qwen" {
		file = qwenOAuthFile
	}
	cred, parked = ownerLoanPaths(provider, dir, file)
	return cred, parked, file
}

// MoveSeat hands one of this device's own sign-ins to another of the owner's devices, which
// becomes its holder and home. Until that device answers, the seat stays parked here (unused)
// and the move is retried; a definite refusal puts it back.
func (m *Manager) MoveSeat(ctx context.Context, provider, name, to string) (SeatReceipt, error) {
	if m.PeerJSON == nil || to == "" {
		return SeatReceipt{}, fmt.Errorf("%w: choose a paired device", ErrBadRequest)
	}
	if m.DeviceID != nil && to == m.DeviceID() {
		return SeatReceipt{}, fmt.Errorf("%w: the seat is already on this device", ErrBadRequest)
	}
	if !slices.Contains(movableProviders, provider) || name == "" || !m.isCoveySignin(provider, name) {
		return SeatReceipt{}, fmt.Errorf("%w: only Claude Code, Codex, Qwen and Antigravity sign-ins Covey holds can move", ErrBadRequest)
	}
	m.borrowActionMu.Lock()
	defer m.borrowActionMu.Unlock()
	key := leaseKey(provider, name)
	p, ok := m.pendingMoves()[key]
	if ok && p.To != to {
		return SeatReceipt{}, fmt.Errorf("%w: this seat is moving to %s; wait for it or cancel that move", ErrBusy, firstNonEmpty(p.ToName, p.To))
	}
	if !ok {
		var err error
		if p, err = m.parkForMove(provider, name, to); err != nil {
			return SeatReceipt{}, err
		}
	}
	return m.sendMove(ctx, key, p)
}

// parkForMove records the move and parks the seat so nothing here uses it meanwhile.
func (m *Manager) parkForMove(provider, name, to string) (pendingMove, error) {
	m.lendMu.Lock()
	defer m.lendMu.Unlock()
	key := leaseKey(provider, name)
	if l := m.leases()[key]; l.active() {
		return pendingMove{}, fmt.Errorf("%w: this seat is lent to %s; it moves after it comes back", ErrBusy, firstNonEmpty(l.HolderName, l.Holder))
	}
	dir := m.loanDir(provider, name)
	if m.signinBusyLocked(provider, name, dir) {
		return pendingMove{}, fmt.Errorf("%w: close chats and terminal agents using this seat first", ErrBusy)
	}
	if provider == "agy" {
		if err := m.clearDesktopAgyLoan(name); err != nil {
			return pendingMove{}, err
		}
		if err := m.retireAgyLoanKeyring(name); err != nil {
			return pendingMove{}, err
		}
	}
	cred, parked, file := m.seatPaths(provider, name)
	data, err := readLoanCredential(cred)
	if err != nil {
		return pendingMove{}, err
	}
	if !validLoanCredential(provider, file, data) {
		return pendingMove{}, errors.New("this sign-in holds no credentials Covey can move")
	}
	meta := m.seatMetas()[key]
	p := pendingMove{
		SeatTransfer: SeatTransfer{
			Transfer: newID(), Provider: provider, Name: name, Account: firstNonEmpty(meta.Account, name),
			SeatID: firstNonEmpty(meta.ID, newID()), Credential: file, Lend: true,
		},
		To: to, Started: time.Now().Unix(),
	}
	if m.PeerName != nil {
		p.ToName = m.PeerName(to)
	}
	// Record first: after a crash the parked file is explained by this record.
	if err := m.storeMove(key, &p); err != nil {
		return pendingMove{}, err
	}
	if err := moveBorrowFile(cred, parked); err != nil {
		_ = m.storeMove(key, nil)
		return pendingMove{}, err
	}
	return p, nil
}

// sendMove offers a parked seat to its receiver and settles the move by the answer.
func (m *Manager) sendMove(ctx context.Context, key string, p pendingMove) (SeatReceipt, error) {
	cred, parked, file := m.seatPaths(p.Provider, p.Name)
	data, err := readLoanCredential(parked)
	if err != nil {
		return SeatReceipt{}, fmt.Errorf("the parked seat is missing: %w", err)
	}
	if cleaned, ok := cleanLoanCredential(p.Provider, file, data); ok {
		data = cleaned
	}
	req := p.SeatTransfer
	req.Credentials = data
	req.Warmup = m.warmupReceipts(p.Provider, p.Name)
	req.Known = m.knownForAccount(p.Provider, p.Name)
	req.Quota = m.localQuota(p.Provider, p.Name)
	ctx, cancel := context.WithTimeout(ctx, lendTakeWait)
	defer cancel()
	var rc SeatReceipt
	err = m.PeerJSON(ctx, p.To, http.MethodPost, Prefix+"/seats/receive", req, &rc)
	switch {
	case err == nil && !rc.Aborted:
		return rc, m.forgetMovedSeat(key, p)
	case err == nil || refused(err):
		// The receiver refused, or this move was cancelled there: the seat stays here.
		if e := moveBorrowFile(parked, cred); e != nil {
			return SeatReceipt{}, e
		}
		_ = m.storeMove(key, nil)
		if err == nil {
			err = fmt.Errorf("%w: %s refused this seat", ErrConflict, firstNonEmpty(p.ToName, p.To))
		}
		return SeatReceipt{}, err
	default:
		p.Error = err.Error()
		_ = m.storeMove(key, &p)
		return SeatReceipt{}, fmt.Errorf("the seat waits to move to %s and is not used here meanwhile; Covey retries when it answers: %w",
			firstNonEmpty(p.ToName, p.To), err)
	}
}

// forgetMovedSeat removes a seat that another device now holds.
func (m *Manager) forgetMovedSeat(key string, p pendingMove) error {
	_, parked, _ := m.seatPaths(p.Provider, p.Name)
	if err := os.Remove(parked); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if p.Provider != "agy" {
		// Only the credentials and links to the shared agent folder live there.
		_ = os.RemoveAll(m.signinDir(p.Provider, p.Name))
	}
	_ = m.setSeat(p.Provider, p.Name, seatMeta{})
	m.dropSeatQuota(p.Provider, p.Name)
	if err := m.dropSeatSettings(p.Provider, p.Name); err != nil {
		return err
	}
	return m.storeMove(key, nil)
}

// dropSeatSettings clears a seat that left as the terminal's sign-in.
func (m *Manager) dropSeatSettings(provider, name string) error {
	if selection := m.terminalChoice(); selection[loginFamily(provider)] == name && name != "" {
		delete(selection, loginFamily(provider))
		if err := storeBorrowRecord(m.terminalFile(), selection); err != nil {
			return err
		}
		return m.writeTerminalEnv(selection)
	}
	return nil
}

// CancelMove asks the receiver whether it got the seat: if it did, the move ends; if it did
// not, it refuses this transfer from now on and the seat comes back into use here.
func (m *Manager) CancelMove(ctx context.Context, provider, name string) error {
	m.borrowActionMu.Lock()
	defer m.borrowActionMu.Unlock()
	key := leaseKey(provider, name)
	p, ok := m.pendingMoves()[key]
	if !ok || m.PeerJSON == nil {
		return fmt.Errorf("%w: this seat is not moving", ErrBadRequest)
	}
	ctx, cancel := context.WithTimeout(ctx, lendTakeWait)
	defer cancel()
	var rc SeatReceipt
	req := SeatTransfer{Transfer: p.Transfer, Provider: p.Provider, Name: p.Name, Abort: true}
	if err := m.PeerJSON(ctx, p.To, http.MethodPost, Prefix+"/seats/receive", req, &rc); err != nil {
		return fmt.Errorf("could not reach %s to cancel; the seat stays parked until it answers: %w", firstNonEmpty(p.ToName, p.To), err)
	}
	if !rc.Aborted {
		return m.forgetMovedSeat(key, p)
	}
	cred, parked, _ := m.seatPaths(p.Provider, p.Name)
	if err := moveBorrowFile(parked, cred); err != nil {
		return err
	}
	return m.storeMove(key, nil)
}

// retryMoves offers every parked seat to its receiver again (from the borrow ticker).
func (m *Manager) retryMoves(ctx context.Context) {
	for key, p := range m.pendingMoves() {
		m.borrowActionMu.Lock()
		if cur, ok := m.pendingMoves()[key]; ok && cur.Transfer == p.Transfer {
			_, _ = m.sendMove(ctx, key, cur)
		}
		m.borrowActionMu.Unlock()
	}
}

// ReceiveSeat installs a seat another of the owner's devices hands over. A transfer ID is
// answered the same way every time, so a retry after a lost answer is harmless.
func (m *Manager) ReceiveSeat(peer string, t SeatTransfer) (SeatReceipt, error) {
	if peer == "" {
		return SeatReceipt{}, fmt.Errorf("%w: seats come from paired devices", ErrBadRequest)
	}
	if !loanID(t.Transfer) || !slices.Contains(movableProviders, t.Provider) || !loginNameRE.MatchString(t.Name) {
		return SeatReceipt{}, fmt.Errorf("%w: invalid seat", ErrBadRequest)
	}
	m.borrowActionMu.Lock()
	defer m.borrowActionMu.Unlock()
	var rc SeatReceipt
	readJSON(m.receiptFile(t.Transfer), &rc)
	if rc.Name != "" || rc.Aborted {
		return rc, nil
	}
	if t.Abort {
		rc = SeatReceipt{Aborted: true}
		return rc, storeBorrowRecord(m.receiptFile(t.Transfer), rc)
	}
	file := loanFilename(t.Provider, t.Credential)
	if file == "" || !validLoanCredential(t.Provider, file, t.Credentials) {
		return SeatReceipt{}, fmt.Errorf("%w: the seat holds no valid sign-in", ErrBadRequest)
	}
	if m.seatDeleted(t.SeatID) {
		// Its profile was deleted: a copy from a device that was away must not bring it back.
		return SeatReceipt{}, fmt.Errorf("%w: this seat's profile was deleted", ErrBadRequest)
	}
	name := t.Name
	if m.seatNameTaken(t.Provider, name) {
		var err error
		if name, err = m.nextSeatName(t.Provider, name); err != nil {
			return SeatReceipt{}, err
		}
	}
	path := m.agyKeyringFile(name)
	if t.Provider != "agy" {
		path = filepath.Join(m.signinDir(t.Provider, name), file)
	}
	if err := storeBorrowFile(path, t.Credentials); err != nil {
		return SeatReceipt{}, err
	}
	if t.Provider == "qwen" {
		if err := m.initializeQwenLoan(m.signinDir("qwen", name), file); err != nil {
			return SeatReceipt{}, err
		}
	}
	meta := seatMeta{Account: firstNonEmpty(t.Account, t.Name), ID: t.SeatID}
	if m.assignsSeats(t.Provider) {
		meta.Home = peer
	}
	if err := m.setSeat(t.Provider, name, meta); err != nil {
		return SeatReceipt{}, err
	}
	m.mergeWarmup(t.Provider, name, t.Warmup)
	if t.Known != nil {
		m.seedKnownModels(t.Provider, name, *t.Known)
	}
	if t.Quota != nil {
		_ = m.storeSeatQuota(t.Provider, name, peer, m.deviceName(peer), *t.Quota)
	}
	rc = SeatReceipt{Name: name}
	m.wakeKeeper()
	return rc, storeBorrowRecord(m.receiptFile(t.Transfer), rc)
}

// seatNameTaken reports a sign-in, login or borrow already using name here.
func (m *Manager) seatNameTaken(provider, name string) bool {
	if m.isCoveySignin(provider, name) || m.login(provider, name) != nil || m.borrowed(provider, name) != nil {
		return true
	}
	if provider == "agy" {
		_, err := os.Lstat(m.agyKeyringFile(name))
		return err == nil
	}
	_, err := os.Lstat(m.signinDir(provider, name))
	return err == nil
}

// KeepSeat makes a borrowed seat this device's own: the lender forgets it, and it becomes a
// sign-in Covey holds here (and this device its home).
func (m *Manager) KeepSeat(ctx context.Context, provider, local string) (string, error) {
	m.borrowActionMu.Lock()
	defer m.borrowActionMu.Unlock()
	return m.keepSeatLocked(ctx, provider, local)
}

func (m *Manager) keepSeatLocked(ctx context.Context, provider, local string) (string, error) {
	b := m.heldBorrow(provider, local)
	if b == nil || m.PeerJSON == nil {
		return "", fmt.Errorf("%w: no such borrowed seat", ErrBadRequest)
	}
	if !slices.Contains(movableProviders, provider) {
		return "", fmt.Errorf("%w: return this sign-in instead; Covey keeps only Claude Code, Codex, Qwen and Antigravity seats", ErrBadRequest)
	}
	dir := m.heldBorrowDir(*b)
	held := filepath.Join(dir, b.credential())
	if !b.Ready || !fileExists(held) || fileExists(filepath.Join(dir, returningSignin)) {
		return "", fmt.Errorf("%w: finish borrowing this seat first", ErrBusy)
	}
	if m.signinBusy(provider, local, dir) {
		return "", fmt.Errorf("%w: close chats and terminal agents using this seat first", ErrBusy)
	}
	tctx, cancel := context.WithTimeout(ctx, lendTakeWait)
	defer cancel()
	var rep LendReply
	path := Prefix + "/signins/" + b.Provider + "/" + b.Name + "/lend"
	if err := m.PeerJSON(tctx, b.Peer, http.MethodPost, path, LendRequest{Action: "give", Lease: b.ID}, &rep); err != nil {
		return "", fmt.Errorf("%s must agree to hand this seat over: %w", firstNonEmpty(b.PeerName, b.Peer), err)
	}
	if provider == "agy" {
		if err := m.retireAgyLoanKeyring(local); err != nil {
			return "", err
		}
	}
	name := b.Name
	if name == defaultLoanProfile || m.seatNameTaken(provider, name) {
		var err error
		if name, err = m.nextSeatName(provider, firstNonEmpty(rep.Account, borrowLabel(b.Name))); err != nil {
			return "", err
		}
	}
	target := m.agyKeyringFile(name)
	if provider != "agy" {
		target = filepath.Join(m.signinDir(provider, name), b.credential())
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return "", err
		}
		if provider == "qwen" {
			if err := m.initializeQwenLoan(m.signinDir("qwen", name), b.credential()); err != nil {
				return "", err
			}
		}
	} else if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return "", err
	}
	if err := moveBorrowFile(held, target); err != nil {
		return "", err
	}
	label := firstNonEmpty(rep.Account, m.seatMetas()[leaseKey(provider, local)].Account, borrowLabel(b.Name))
	if err := m.setSeat(provider, name, seatMeta{Account: label, ID: firstNonEmpty(rep.SeatID, m.seatMetas()[leaseKey(provider, local)].ID)}); err != nil {
		return "", err
	}
	_ = m.setSeat(provider, local, seatMeta{})
	m.mergeWarmup(provider, name, m.warmupReceipts(provider, local))
	if km := m.knownForAccount(provider, local); km != nil {
		m.seedKnownModels(provider, name, *km)
	}
	if selection := m.terminalChoice(); selection[b.Provider] == b.Local {
		selection[b.Provider] = name
		if err := storeBorrowRecord(m.terminalFile(), selection); err == nil {
			_ = m.writeTerminalEnv(selection)
		}
	}
	_ = os.Remove(filepath.Join(dir, "borrow.json"))
	_ = os.RemoveAll(dir)
	m.wakeKeeper()
	return name, nil
}

// ReturnSeatTo hands a borrowed seat to a device: back to its lender (a plain return), or to
// another device, which then becomes its home (the lender forgets it).
func (m *Manager) ReturnSeatTo(ctx context.Context, provider, local, to string) (SeatReceipt, error) {
	b := m.heldBorrow(provider, local)
	if b == nil {
		return SeatReceipt{}, fmt.Errorf("%w: no such borrowed seat", ErrBadRequest)
	}
	if to == "" || to == b.Peer {
		return SeatReceipt{Name: b.Name}, m.returnSignin(ctx, provider, local)
	}
	name, err := m.KeepSeat(ctx, provider, local)
	if err != nil {
		return SeatReceipt{}, err
	}
	return m.MoveSeat(ctx, provider, name, to)
}

// giveLend is the lender's side of KeepSeat: the borrower keeps the seat, so the lender
// forgets its parked copy, its lease and (for a sign-in Covey holds) the sign-in itself.
func (m *Manager) giveLend(provider, name, key, peer string, cur Lease, receipt string, leases map[string]Lease) (LendReply, error) {
	_, parked := ownerLoanPaths(provider, firstNonEmpty(cur.OwnerDir, m.loanDir(provider, name)), loanFilename(provider, cur.Credential))
	meta := m.seatMetas()[key]
	rep := LendReply{Account: firstNonEmpty(meta.Account, name), SeatID: meta.ID}
	if err := storeBorrowRecord(receipt, Lease{ID: cur.ID, Holder: peer, Key: key, Given: true}); err != nil {
		return LendReply{}, err
	}
	if err := os.Remove(parked); err != nil && !errors.Is(err, os.ErrNotExist) {
		return LendReply{}, err
	}
	delete(leases, key)
	if err := storeBorrowRecord(m.leasesFile(), leases); err != nil {
		return LendReply{}, err
	}
	if name != "" && provider != "agy" && strings.HasPrefix(cur.OwnerDir, filepath.Join(m.State, "agentchat", "signins")+string(filepath.Separator)) {
		_ = os.RemoveAll(cur.OwnerDir)
	}
	_ = m.setSeat(provider, name, seatMeta{})
	m.dropSeatQuota(provider, name)
	if err := m.dropSeatSettings(provider, name); err != nil {
		return LendReply{}, err
	}
	return rep, nil
}
