package publicshare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

type ListenerStatus struct {
	Port    int    `json:"port"`
	Running bool   `json:"running"`
	Error   string `json:"error,omitempty"`
}

type Status struct {
	PID       int                   `json:"pid"`
	UpdatedAt int64                 `json:"updated_at"`
	HTTP      ListenerStatus        `json:"http"`
	FTP       ListenerStatus        `json:"ftp"`
	Addresses []string              `json:"addresses"`
	Stats     map[string]shareStats `json:"stats"`
	Error     string                `json:"error,omitempty"`
}

// ReadStatus returns the most recent status, or nil when no server reported one.
func ReadStatus(stateDir string) *Status {
	raw, err := os.ReadFile(filepath.Join(stateDir, StatusFile))
	if err != nil {
		return nil
	}
	status := &Status{}
	if json.Unmarshal(raw, status) != nil {
		return nil
	}
	return status
}

// Fresh reports whether the server heartbeat is recent enough to trust.
func (s *Status) Fresh(now time.Time) bool {
	return s != nil && now.UnixMilli()-s.UpdatedAt < 30_000
}

type listener struct {
	port   int
	cancel context.CancelFunc
	done   chan struct{}
	err    error
	start  time.Time
	mu     sync.Mutex
}

func (l *listener) setErr(err error) {
	l.mu.Lock()
	l.err = err
	l.mu.Unlock()
}

func (l *listener) status() ListenerStatus {
	if l == nil {
		return ListenerStatus{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	st := ListenerStatus{Port: l.port, Running: l.err == nil}
	select {
	case <-l.done:
		st.Running = false
	default:
	}
	if l.err != nil {
		st.Error = l.err.Error()
	}
	return st
}

func (l *listener) stop() {
	if l != nil {
		l.cancel()
		<-l.done
	}
}

// Run serves public shares while ctx lives. Several agents may share one state
// directory; an exclusive lock elects one server and the others stay idle.
// addresses returns extra local addresses known to the caller for links.
//
// With nothing shared, no listener, timer or status heartbeat runs: the
// server sleeps until the share configuration changes.
func Run(ctx context.Context, stateDir string, addresses func() []netip.Addr) {
	run(ctx, stateDir, addresses, false)
}

// ServeUntilIdle serves like Run but returns as soon as nothing is shared,
// or at once when another process (the agent) already serves this state.
// The desktop app starts it on demand.
func ServeUntilIdle(ctx context.Context, stateDir string) {
	run(ctx, stateDir, nil, true)
}

func run(ctx context.Context, stateDir string, addresses func() []netip.Addr, untilIdle bool) {
	lockFile, err := os.OpenFile(filepath.Join(stateDir, LockFile), os.O_CREATE|os.O_RDWR|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return
	}
	defer lockFile.Close()
	for unix.Flock(int(lockFile.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		if untilIdle {
			return
		}
		// Another agent serves; wait for it to exit without polling.
		if !waitForLock(ctx, lockFile) {
			return
		}
	}
	defer unix.Flock(int(lockFile.Fd()), unix.LOCK_UN)
	m := &manager{stateDir: stateDir, addresses: addresses}
	defer m.shutdown()
	watch := newConfigWatch(stateDir)
	defer watch.close()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		if active := m.reconcile(ctx); !active {
			m.idle()
			if untilIdle || !watch.wait(ctx) {
				return
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// waitForLock blocks in flock until the current server releases the lock or
// ctx ends.
func waitForLock(ctx context.Context, lockFile *os.File) bool {
	// The waiter owns a duplicate descriptor, so the caller may close the
	// file while the wait is still blocked.
	fd, err := unix.Dup(int(lockFile.Fd()))
	if err != nil {
		return false
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer unix.Close(fd)
		if unix.Flock(fd, unix.LOCK_EX) == nil {
			unix.Flock(fd, unix.LOCK_UN)
		}
	}()
	select {
	case <-done:
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

type manager struct {
	stateDir  string
	addresses func() []netip.Addr
	server    *Server
	raw       []byte
	loadErr   string
	http, ftp *listener
	lastWrite time.Time
	lastBody  []byte
}

// idle closes the listeners and withdraws the status so that nothing runs
// while no share is active.
func (m *manager) idle() {
	m.http.stop()
	m.ftp.stop()
	m.http, m.ftp = nil, nil
	if m.lastBody != nil {
		os.Remove(filepath.Join(m.stateDir, StatusFile))
		m.lastBody, m.lastWrite = nil, time.Time{}
	}
}

// reconcile applies the configuration and reports whether any share is active.
func (m *manager) reconcile(ctx context.Context) bool {
	config, raw, err := Load(m.stateDir)
	if err != nil {
		m.loadErr = err.Error()
		if m.server == nil {
			config = DefaultConfig()
		} else {
			config = m.server.Config()
		}
	} else {
		m.loadErr = ""
	}
	if m.server == nil {
		m.server = NewServer(config)
	} else if !bytes.Equal(raw, m.raw) && err == nil {
		m.server.SetConfig(config)
	}
	if err == nil {
		m.raw = raw
	}
	config = m.server.Config()
	now := time.Now()
	wantHTTP, wantFTP := false, false
	for i := range config.Shares {
		if config.Shares[i].Active(now) {
			wantHTTP = wantHTTP || config.Shares[i].HTTP
			wantFTP = wantFTP || config.Shares[i].FTP
		}
	}
	if !wantHTTP && !wantFTP {
		return false
	}
	m.http = m.ensure(ctx, m.http, wantHTTP, config.HTTPPort, m.startHTTP)
	m.ftp = m.ensure(ctx, m.ftp, wantFTP, config.FTPPort, m.startFTP)
	m.writeStatus(now)
	return true
}

func (m *manager) ensure(ctx context.Context, current *listener, want bool, port int, start func(context.Context, int) *listener) *listener {
	if current != nil {
		select {
		case <-current.done:
			// Retry a failed bind on a later tick, keeping the error visible meanwhile.
			if want && current.port == port && time.Since(current.start) < 10*time.Second {
				return current
			}
			current.stop()
			current = nil
		default:
		}
	}
	if current != nil && (!want || current.port != port) {
		current.stop()
		current = nil
	}
	if want && current == nil {
		return start(ctx, port)
	}
	return current
}

func newListener(ctx context.Context, port int) (*listener, context.Context) {
	lctx, cancel := context.WithCancel(ctx)
	l := &listener{port: port, cancel: cancel, done: make(chan struct{}), start: time.Now()}
	return l, lctx
}

func (m *manager) startHTTP(ctx context.Context, port int) *listener {
	l, lctx := newListener(ctx, port)
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		l.setErr(err)
		close(l.done)
		return l
	}
	srv := newHTTPServer(m.server)
	go func() {
		<-lctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
		srv.Close()
	}()
	go func() {
		defer close(l.done)
		if err := srv.Serve(m.server.admitListener(ln)); err != nil && !errors.Is(err, net.ErrClosed) && lctx.Err() == nil && err.Error() != "http: Server closed" {
			l.setErr(err)
		}
	}()
	return l
}

func (m *manager) startFTP(ctx context.Context, port int) *listener {
	l, lctx := newListener(ctx, port)
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		l.setErr(err)
		close(l.done)
		return l
	}
	go func() {
		defer close(l.done)
		if err := m.server.ServeFTP(lctx, ln); err != nil && lctx.Err() == nil {
			l.setErr(err)
		}
	}()
	return l
}

func (m *manager) shutdown() {
	m.http.stop()
	m.ftp.stop()
	os.Remove(filepath.Join(m.stateDir, StatusFile))
}

func (m *manager) writeStatus(now time.Time) {
	status := Status{
		PID:       os.Getpid(),
		HTTP:      m.http.status(),
		FTP:       m.ftp.status(),
		Addresses: LocalAddresses(m.addresses),
		Stats:     m.server.Stats(),
		Error:     m.loadErr,
	}
	body, _ := json.Marshal(status)
	if bytes.Equal(body, m.lastBody) && now.Sub(m.lastWrite) < 10*time.Second {
		return
	}
	status.UpdatedAt = now.UnixMilli()
	raw, err := json.Marshal(status)
	if err != nil {
		return
	}
	if writeAtomic(filepath.Join(m.stateDir, StatusFile), raw) == nil {
		m.lastBody, m.lastWrite = body, now
	}
}

// LocalAddresses lists usable unicast addresses, most useful first: private
// IPv4, then CGNAT/Tailscale, then IPv6. Loopback is omitted.
func LocalAddresses(extra func() []netip.Addr) []string {
	seen := map[netip.Addr]bool{}
	var all []netip.Addr
	add := func(a netip.Addr) {
		a = a.Unmap()
		if !a.IsValid() || a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() || (a.Is6() && a.IsLinkLocalUnicast()) || seen[a] {
			return
		}
		seen[a] = true
		all = append(all, a)
	}
	if extra != nil {
		for _, a := range extra() {
			add(a)
		}
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if prefix, err := netip.ParsePrefix(a.String()); err == nil {
				add(prefix.Addr())
			}
		}
	}
	rank := func(a netip.Addr) int {
		switch {
		case a.Is4() && a.IsPrivate():
			return 0
		case a.Is4() && cgnat.Contains(a):
			return 1
		case a.Is4():
			return 2
		case a.IsPrivate():
			return 3
		default:
			return 4
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return rank(all[i]) < rank(all[j]) })
	out := make([]string, 0, len(all))
	for _, a := range all {
		out = append(out, a.String())
	}
	return out
}
