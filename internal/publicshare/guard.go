package publicshare

import (
	"crypto/subtle"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// PrivatePeer reports whether addr belongs to a local, private or Tailscale/CGNAT range.
func PrivatePeer(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || cgnat.Contains(addr)
}

func remoteAddr(a net.Addr) netip.Addr {
	if tcp, ok := a.(*net.TCPAddr); ok {
		if ip, ok := netip.AddrFromSlice(tcp.IP); ok {
			return ip.Unmap()
		}
	}
	if ap, err := netip.ParseAddrPort(a.String()); err == nil {
		return ap.Addr().Unmap()
	}
	return netip.Addr{}
}

// limiter delays password guessing per peer address.
type limiter struct {
	mu       sync.Mutex
	failures map[netip.Addr][]time.Time
}

const (
	failureWindow = time.Minute
	maxFailures   = 8
)

func (l *limiter) blocked(addr netip.Addr, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	recent := l.prune(addr, now)
	return len(recent) >= maxFailures
}

func (l *limiter) fail(addr netip.Addr, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failures == nil {
		l.failures = map[netip.Addr][]time.Time{}
	}
	if len(l.failures) > 4096 {
		l.failures = map[netip.Addr][]time.Time{}
	}
	l.failures[addr] = append(l.prune(addr, now), now)
}

func (l *limiter) prune(addr netip.Addr, now time.Time) []time.Time {
	kept := l.failures[addr][:0]
	for _, t := range l.failures[addr] {
		if now.Sub(t) < failureWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.failures, addr)
		return nil
	}
	l.failures[addr] = kept
	return kept
}

type shareStats struct {
	Downloads  int64 `json:"downloads"`
	LastAccess int64 `json:"last_access,omitempty"`
}

// Server holds the current configuration and shared state for both protocols.
type Server struct {
	config  atomic.Pointer[Config]
	limits  limiter
	statsMu sync.Mutex
	stats   map[string]*shareStats
	changed atomic.Bool
	now     func() time.Time
}

func NewServer(config *Config) *Server {
	s := &Server{stats: map[string]*shareStats{}, now: time.Now}
	s.SetConfig(config)
	return s
}

func (s *Server) SetConfig(config *Config) { s.config.Store(config) }
func (s *Server) Config() *Config          { return s.config.Load() }

func (s *Server) admit(addr netip.Addr) bool {
	return addr.IsValid() && (s.Config().AllowPublic || PrivatePeer(addr))
}

// byToken and byUser read the configuration once: SetConfig may swap it
// concurrently, and indexing a newer, shorter share list would panic.
func (s *Server) byToken(token string) *Share {
	now := s.now()
	shares := s.Config().Shares
	for i := range shares {
		share := &shares[i]
		if share.HTTP && share.Active(now) &&
			subtle.ConstantTimeCompare([]byte(share.Token), []byte(token)) == 1 {
			return share
		}
	}
	return nil
}

// byCode matches a short link code without regard to letter case.
func (s *Server) byCode(code string) *Share {
	code = strings.ToLower(code)
	if !ValidCode(code) {
		return nil
	}
	now := s.now()
	shares := s.Config().Shares
	for i := range shares {
		share := &shares[i]
		if share.HTTP && share.Active(now) && share.Code != "" &&
			subtle.ConstantTimeCompare([]byte(share.Code), []byte(code)) == 1 {
			return share
		}
	}
	return nil
}

func (s *Server) byUser(user string) *Share {
	now := s.now()
	shares := s.Config().Shares
	for i := range shares {
		share := &shares[i]
		if share.FTP && share.Active(now) &&
			subtle.ConstantTimeCompare([]byte(share.User), []byte(user)) == 1 {
			return share
		}
	}
	return nil
}

func (s *Server) recordDownload(id string) {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	st := s.stats[id]
	if st == nil {
		st = &shareStats{}
		s.stats[id] = st
	}
	st.Downloads++
	st.LastAccess = s.now().UnixMilli()
	s.changed.Store(true)
}

func (s *Server) Stats() map[string]shareStats {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	out := make(map[string]shareStats, len(s.stats))
	for id, st := range s.stats {
		out[id] = *st
	}
	return out
}
