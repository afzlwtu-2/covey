// Tracks who is using SSH, remote desktop, files or the terminal right now, and in which direction.
package netstats

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Directions of an activity: a paired device using this one, or this device using a peer.
const (
	DirectionIn  = "in"
	DirectionOut = "out"
)

// Activity is an open session or request: what it is for, its direction, the other device
// (a device ID, or a name where only that is known) and how many are open.
type Activity struct {
	Service   string `json:"service"`
	Direction string `json:"direction"`
	Peer      string `json:"peer,omitempty"`
	Count     int    `json:"count"`
}

type actKey struct{ service, direction, peer string }

var (
	actMu  sync.Mutex
	acts   = map[actKey]int{}
	groups = map[string][]Activity{}
)

// Begin records an activity until the returned func runs (it may run more than once).
// Covey's own control traffic is not an activity.
func Begin(service, direction, peer string) func() {
	if service == "" || service == ServiceCovey {
		return func() {}
	}
	k := actKey{service, direction, peer}
	actMu.Lock()
	acts[k]++
	actMu.Unlock()
	changed()
	var once sync.Once
	return func() {
		once.Do(func() {
			actMu.Lock()
			if acts[k]--; acts[k] <= 0 {
				delete(acts, k)
			}
			actMu.Unlock()
			changed()
		})
	}
}

// SetActive replaces the activities a sampler reports under group (such as Tailscale SSH
// sessions counted by the app's Tailscale node).
func SetActive(group string, list []Activity) {
	actMu.Lock()
	same := len(groups[group]) == len(list)
	for i := 0; same && i < len(list); i++ {
		same = groups[group][i] == list[i]
	}
	if len(list) == 0 {
		delete(groups, group)
	} else {
		groups[group] = append([]Activity(nil), list...)
	}
	actMu.Unlock()
	if !same {
		changed()
	}
}

// Activities is this process's open activities.
func Activities() []Activity {
	actMu.Lock()
	defer actMu.Unlock()
	out := make([]Activity, 0, len(acts))
	for k, n := range acts {
		out = append(out, Activity{Service: k.service, Direction: k.direction, Peer: k.peer, Count: n})
	}
	for _, g := range groups {
		out = append(out, g...)
	}
	return mergeActivities(out)
}

func mergeActivities(in []Activity) []Activity {
	sum := map[actKey]int{}
	for _, a := range in {
		if a.Count > 0 {
			sum[actKey{a.Service, a.Direction, a.Peer}] += a.Count
		}
	}
	out := make([]Activity, 0, len(sum))
	for k, n := range sum {
		out = append(out, Activity{Service: k.service, Direction: k.direction, Peer: k.peer, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Service != b.Service {
			return a.Service < b.Service
		}
		if a.Direction != b.Direction {
			return a.Direction < b.Direction
		}
		return a.Peer < b.Peer
	})
	return out
}

var (
	autoMu    sync.Mutex
	autoState string
	autoKick  chan struct{}
)

// AutoFlush writes this process's file shortly after an activity starts or ends, so Home
// shows it within about a second instead of at the next timed flush.
func AutoFlush(state string) {
	autoMu.Lock()
	defer autoMu.Unlock()
	if autoKick != nil || state == "" {
		return
	}
	autoState = state
	autoKick = make(chan struct{}, 1)
	go func(kick chan struct{}) {
		for range kick {
			time.Sleep(300 * time.Millisecond) // one write for a burst of requests
			_ = Flush(autoState)
		}
	}(autoKick)
}

func changed() {
	dirty.Store(true)
	autoMu.Lock()
	kick := autoKick
	autoMu.Unlock()
	if kick != nil {
		select {
		case kick <- struct{}{}:
		default:
		}
	}
}

var terminalCommand atomic.Bool

// SetTerminalCommand marks this process as a terminal session or remote command (a terminal
// tab, `ssh PEER`, commands run over SSH): its SSH streams also count as Terminal activity.
func SetTerminalCommand(on bool) { terminalCommand.Store(on) }

// TerminalCommand reports whether SetTerminalCommand marked this process.
func TerminalCommand() bool { return terminalCommand.Load() }
