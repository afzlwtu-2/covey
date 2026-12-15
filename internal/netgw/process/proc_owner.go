// Resolves local socket ports to our own UID's PID and process name via /proc without root, and persists live gateway/proxy flows.
package process

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// FlowRecord describes one active or recently completed connection carried by Covey's VPN or process proxy.
type FlowRecord struct {
	Proto    string `json:"proto"`
	Peer     string `json:"peer"`
	PID      int    `json:"pid,omitempty"`
	Process  string `json:"process,omitempty"`
	Rx       int64  `json:"bytes_received"`
	Tx       int64  `json:"bytes_sent"`
	Blocked  bool   `json:"blocked,omitempty"`
	Active   bool   `json:"active"`
	LastSeen int64  `json:"last_seen_ms"`
	Source   string `json:"source,omitempty"`
}

func ProxyFlowsPath(state string) string { return filepath.Join(state, "network-proxy-flows.json") }
func VPNStatusPath(state string) string  { return filepath.Join(state, "network-vpn-status.json") }

// LookupLocalPortOwner maps an outbound/local socket port belonging to our own UID to its
// owning (pid, comm) using /proc/net/* and /proc/<pid>/fd without requiring root.
func LookupLocalPortOwner(proto string, port uint16) (int, string) {
	if port == 0 {
		return 0, ""
	}
	files := []string{"/proc/net/tcp", "/proc/net/tcp6"}
	if strings.HasPrefix(strings.ToLower(proto), "udp") {
		files = []string{"/proc/net/udp", "/proc/net/udp6"}
	}
	myUID := os.Getuid()
	portHex := fmt.Sprintf("%04X", port)
	inodes := map[string]bool{}
	for _, path := range files {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 32<<10), 256<<10)
		first := true
		for sc.Scan() {
			if first {
				first = false
				continue
			}
			fields := strings.Fields(sc.Text())
			if len(fields) < 10 {
				continue
			}
			// fields[1] = local_address:PORT_HEX, fields[7] = uid, fields[9] = inode
			colon := strings.LastIndexByte(fields[1], ':')
			if colon < 0 || !strings.EqualFold(fields[1][colon+1:], portHex) {
				continue
			}
			uid, err := strconv.Atoi(fields[7])
			if err != nil || uid != myUID {
				continue
			}
			if fields[9] != "" && fields[9] != "0" {
				inodes["socket:["+fields[9]+"]"] = true
			}
		}
		_ = f.Close()
	}
	if len(inodes) == 0 {
		return 0, ""
	}
	return findOwnerBySocketInodes(myUID, inodes)
}

func findOwnerBySocketInodes(myUID int, targets map[string]bool) (int, string) {
	selfPID := os.Getpid()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, ""
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 || pid == selfPID {
			continue
		}
		pdir := filepath.Join("/proc", e.Name())
		info, err := os.Stat(pdir)
		if err != nil {
			continue
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != myUID {
			continue
		}
		fds, err := os.ReadDir(filepath.Join(pdir, "fd"))
		if err != nil {
			continue
		}
		for _, fd := range fds {
			link, err := os.Readlink(filepath.Join(pdir, "fd", fd.Name()))
			if err != nil {
				continue
			}
			if targets[link] {
				return pid, readProcComm(pdir, pid)
			}
		}
	}
	return 0, ""
}

func readProcComm(pdir string, pid int) string {
	if raw, err := os.ReadFile(filepath.Join(pdir, "comm")); err == nil {
		if name := strings.TrimSpace(string(raw)); name != "" {
			return name
		}
	}
	return strconv.Itoa(pid)
}

// ReadGatewayFlows reads live/recent flows published in a JSON status file (network-vpn-status.json
// or network-proxy-flows.json), ignoring files whose publishing PID is no longer alive.
func ReadGatewayFlows(path string, maxAge time.Duration) []FlowRecord {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc struct {
		PID   int          `json:"pid"`
		Flows []FlowRecord `json:"flows"`
	}
	if json.Unmarshal(raw, &doc) != nil || len(doc.Flows) == 0 {
		return nil
	}
	if doc.PID > 0 {
		if _, err := os.Stat(fmt.Sprintf("/proc/%d", doc.PID)); err != nil {
			return nil
		}
	}
	cutoff := time.Now().Add(-maxAge).UnixMilli()
	out := make([]FlowRecord, 0, len(doc.Flows))
	for _, f := range doc.Flows {
		if f.Active || f.LastSeen >= cutoff {
			out = append(out, f)
		}
	}
	return out
}

// TrackedFlow tracks live rx/tx byte counters for one active or recently closed gateway connection.
type TrackedFlow struct {
	id       uint64
	proto    string
	peer     string
	pid      int
	process  string
	source   string
	blocked  bool
	rx       atomic.Int64
	tx       atomic.Int64
	active   atomic.Bool
	lastSeen atomic.Int64
}

func (f *TrackedFlow) AddRx(n int64) {
	if f == nil || n <= 0 {
		return
	}
	f.rx.Add(n)
	f.lastSeen.Store(time.Now().UnixMilli())
}

func (f *TrackedFlow) AddTx(n int64) {
	if f == nil || n <= 0 {
		return
	}
	f.tx.Add(n)
	f.lastSeen.Store(time.Now().UnixMilli())
}

func (f *TrackedFlow) Close() {
	if f == nil {
		return
	}
	f.active.Store(false)
	f.lastSeen.Store(time.Now().UnixMilli())
}

// FlowTracker keeps active and recent (30 s) per-process flows for Covey's VPN or process proxy.
type FlowTracker struct {
	source string
	mu     sync.Mutex
	nextID uint64
	flows  map[uint64]*TrackedFlow
}

func NewFlowTracker(source string) *FlowTracker {
	return &FlowTracker{source: source, flows: map[uint64]*TrackedFlow{}}
}

func (t *FlowTracker) Start(proto, peer string, pid int, proc string, blocked bool) *TrackedFlow {
	now := time.Now().UnixMilli()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.nextID++
	f := &TrackedFlow{
		id:      t.nextID,
		proto:   proto,
		peer:    peer,
		pid:     pid,
		process: proc,
		source:  t.source,
		blocked: blocked,
	}
	f.active.Store(!blocked)
	f.lastSeen.Store(now)
	t.flows[f.id] = f
	if len(t.flows) > 256 {
		t.pruneLocked(now)
	}
	return f
}

func (t *FlowTracker) pruneLocked(nowMs int64) {
	cutoff := nowMs - 30_000
	for id, f := range t.flows {
		if !f.active.Load() && f.lastSeen.Load() < cutoff {
			delete(t.flows, id)
		}
	}
}

// Snapshot prunes expired flows and returns up to 128 active/recent flow records.
func (t *FlowTracker) Snapshot() []FlowRecord {
	now := time.Now().UnixMilli()
	t.mu.Lock()
	t.pruneLocked(now)
	out := make([]FlowRecord, 0, len(t.flows))
	for _, f := range t.flows {
		out = append(out, FlowRecord{
			Proto:    f.proto,
			Peer:     f.peer,
			PID:      f.pid,
			Process:  f.process,
			Rx:       f.rx.Load(),
			Tx:       f.tx.Load(),
			Blocked:  f.blocked,
			Active:   f.active.Load(),
			LastSeen: f.lastSeen.Load(),
			Source:   f.source,
		})
	}
	t.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Active != out[j].Active {
			return out[i].Active
		}
		ti, tj := out[i].Rx+out[i].Tx, out[j].Rx+out[j].Tx
		if ti != tj {
			return ti > tj
		}
		return out[i].LastSeen > out[j].LastSeen
	})
	if len(out) > 128 {
		out = out[:128]
	}
	return out
}

// FlowWriter wraps an io.Writer to count bytes into both an atomic counter and an optional TrackedFlow.
type FlowWriter struct {
	io.Writer
	Total *atomic.Int64
	Flow  *TrackedFlow
	IsTx  bool
}

func (w FlowWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if n > 0 {
		if w.Total != nil {
			w.Total.Add(int64(n))
		}
		if w.Flow != nil {
			if w.IsTx {
				w.Flow.AddTx(int64(n))
			} else {
				w.Flow.AddRx(int64(n))
			}
		}
	}
	return n, err
}
