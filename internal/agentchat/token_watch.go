// Event-driven token watcher: observes owned seat credential folders with inotify and syncs updated access or refresh tokens to the Hub only when a credential file changes.
//go:build linux

package agentchat

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net/http"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

type tokenWatchTarget struct {
	provider string
	local    string
	dir      string
}

// notifyTokenWatch wakes the token watcher to refresh its watched folders after a seat is
// acquired, released or retired.
func (m *Manager) notifyTokenWatch() {
	m.seatHub.mu.Lock()
	ch := m.seatHub.watchWake
	m.seatHub.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// runTokenWatch watches all locally owned seat directories via Linux/Android inotify and
// syncs a seat's credentials to the Hub only when the file actually changes (never polling
// every few seconds).
func (m *Manager) runTokenWatch(ctx context.Context) {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return
	}
	defer unix.Close(fd)

	var pipeFDs [2]int
	if err := unix.Pipe2(pipeFDs[:], unix.O_CLOEXEC|unix.O_NONBLOCK); err != nil {
		return
	}
	defer unix.Close(pipeFDs[0])
	defer unix.Close(pipeFDs[1])

	wakeCh := make(chan struct{}, 1)
	m.seatHub.mu.Lock()
	m.seatHub.watchWake = wakeCh
	m.seatHub.mu.Unlock()
	defer func() {
		m.seatHub.mu.Lock()
		if m.seatHub.watchWake == wakeCh {
			m.seatHub.watchWake = nil
		}
		m.seatHub.mu.Unlock()
	}()

	// Signal the poll loop when ctx ends or watches need refreshing.
	signalPipe := func() {
		_, _ = unix.Write(pipeFDs[1], []byte{1})
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				signalPipe()
				return
			case <-wakeCh:
				signalPipe()
			}
		}
	}()

	const watchMask = unix.IN_CLOSE_WRITE | unix.IN_MOVED_TO | unix.IN_CREATE | unix.IN_MODIFY
	wdByDir := map[string]int32{}
	targetByWD := map[int32]tokenWatchTarget{}

	refreshWatches := func() {
		want := map[string]tokenWatchTarget{}
		for _, provider := range loanProviders {
			for _, b := range m.heldBorrows(provider) {
				if !b.Ready {
					continue
				}
				dir := m.heldBorrowDir(b)
				want[dir] = tokenWatchTarget{provider: b.Provider, local: b.Local, dir: dir}
			}
		}
		for dir, wd := range wdByDir {
			if _, ok := want[dir]; !ok {
				_, _ = unix.InotifyRmWatch(fd, uint32(wd))
				delete(wdByDir, dir)
				delete(targetByWD, wd)
			}
		}
		for dir, tgt := range want {
			if _, ok := wdByDir[dir]; ok {
				continue
			}
			wd, err := unix.InotifyAddWatch(fd, dir, watchMask)
			if err == nil {
				wdByDir[dir] = int32(wd)
				targetByWD[int32(wd)] = tgt
			}
		}
	}

	refreshWatches()
	// Catch any token change that happened before the watcher started (e.g. across restart),
	// only when owned seats already exist on disk.
	if len(wdByDir) > 0 {
		m.syncChangedSeats(ctx)
	}

	pending := map[string]tokenWatchTarget{}
	var flushAt time.Time
	buf := make([]byte, 4096)
	drain := make([]byte, 64)

	for {
		if ctx.Err() != nil {
			return
		}
		timeoutMS := -1
		if !flushAt.IsZero() {
			rem := time.Until(flushAt)
			if rem <= 0 {
				toSync := pending
				pending = map[string]tokenWatchTarget{}
				flushAt = time.Time{}
				if m.PeerJSON != nil {
					for _, tgt := range toSync {
						if b := m.heldBorrow(tgt.provider, tgt.local); b != nil && b.Ready {
							m.syncHeldSeat(ctx, *b)
						}
					}
				}
				continue
			}
			timeoutMS = int(rem.Milliseconds())
			if timeoutMS < 1 {
				timeoutMS = 1
			}
		}

		fds := []unix.PollFd{
			{Fd: int32(fd), Events: unix.POLLIN},
			{Fd: int32(pipeFDs[0]), Events: unix.POLLIN},
		}
		n, err := unix.Poll(fds, timeoutMS)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return
		}
		if n == 0 {
			continue
		}
		if fds[1].Revents&unix.POLLIN != 0 {
			for {
				if _, e := unix.Read(pipeFDs[0], drain); e != nil {
					break
				}
			}
			if ctx.Err() != nil {
				return
			}
			refreshWatches()
		}
		if fds[0].Revents&unix.POLLIN != 0 {
			for {
				rn, e := unix.Read(fd, buf)
				if e != nil || rn <= 0 {
					break
				}
				off := 0
				for off+unix.SizeofInotifyEvent <= rn {
					ev := (*unix.InotifyEvent)(unsafe.Pointer(&buf[off]))
					nameLen := int(ev.Len)
					off += unix.SizeofInotifyEvent
					var name string
					if nameLen > 0 && off+nameLen <= rn {
						raw := buf[off : off+nameLen]
						for i, c := range raw {
							if c == 0 {
								raw = raw[:i]
								break
							}
						}
						name = string(raw)
					}
					off += nameLen
					tgt, ok := targetByWD[ev.Wd]
					if !ok {
						continue
					}
					// Ignore Covey's own metadata files; only react to credential updates.
					if name == "borrow.json" || name == "assignment.json" || name == returningSignin {
						continue
					}
					pending[leaseKey(tgt.provider, tgt.local)] = tgt
					flushAt = time.Now().Add(250 * time.Millisecond)
				}
			}
		}
	}
}

// syncChangedSeats pushes only those locally owned seats whose credential bytes differ from
// the hash last acknowledged by the Hub.
func (m *Manager) syncChangedSeats(ctx context.Context) {
	for _, provider := range loanProviders {
		for _, b := range m.heldBorrows(provider) {
			if b.Ready {
				m.syncHeldSeat(ctx, b)
			}
		}
	}
}

// syncHeldSeatIfChanged checks one owned seat and pushes sync-hold only if its credential
// hash changed since the last acknowledged sync.
func (m *Manager) syncHeldSeatIfChanged(ctx context.Context, provider, local string) {
	if m.PeerJSON == nil {
		return
	}
	if b := m.heldBorrow(provider, local); b != nil && b.Ready {
		m.syncHeldSeat(ctx, *b)
	}
}

// syncHeldSeat pushes updated credentials for one owned seat to its Hub ONLY when the
// credential bytes differ from the last acknowledged copy. If the Hub reports that ownership
// moved to another device while this one was offline, the stale local copy is retired.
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
		// Persist the acknowledged hash so restarts do not re-push an unchanged token.
		m.borrowActionMu.Lock()
		if cur := m.heldBorrow(b.Provider, b.Local); cur != nil && cur.ID == b.ID {
			cur.Original = sum
			_ = storeBorrowRecord(filepath.Join(dir, "borrow.json"), *cur)
		}
		m.borrowActionMu.Unlock()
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

// syncDirtySeats retries pushing seats whose earlier token sync failed (e.g. while Hub was
// offline). It does nothing when no seat has unsynced token changes.
func (m *Manager) syncDirtySeats(ctx context.Context) {
	m.seatHub.mu.Lock()
	dirty := len(m.seatHub.dirtySeats) > 0
	m.seatHub.mu.Unlock()
	if !dirty {
		return
	}
	m.syncChangedSeats(ctx)
}

var _ = binary.LittleEndian
