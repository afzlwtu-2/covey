// Package agentwatch keeps which paired devices subscribe to this device's chat alerts (and which this device follows or started chats on), and the answers those devices send from an alert.
package agentwatch

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"covey/internal/alerts"
)

// Feature is advertised in /v1/device by agents that take subscriptions and answers.
const Feature = "agent-watch-v1"

// Routes a subscribed device uses. All need the device's "Terminal and commands" grant.
const (
	ListPath         = "/v1/agents"
	SubscriptionPath = "/v1/agents/subscription"
	AnswerPath       = "/v1/agents/answer"
)

// Subscription states. Off is the absence of a record.
const (
	On     = "on"
	Paused = "paused"
	Off    = "off"
)

// Answer is what a subscribed device sends from a chat alert's notification: the chat
// ("chat:<id>"), a choice or a line of text.
type Answer struct {
	Agent   string `json:"agent"`
	AlertID string `json:"alert_id,omitempty"`
	Option  string `json:"option,omitempty"`
	Text    string `json:"text,omitempty"`
	Key     string `json:"key,omitempty"`
}

// ErrState is a subscription state other than on, paused or off.
var ErrState = errors.New("subscription state must be on, paused or off")

// Subscription is one device's interest in another's agent alerts.
type Subscription struct {
	Name    string `json:"name,omitempty"`
	State   string `json:"state"`
	Changed int64  `json:"changed"` // Unix milliseconds
}

var subMu sync.Mutex

// subscribersPath lists the devices that receive this device's agent alerts.
func subscribersPath(state string) string {
	return filepath.Join(alerts.Dir(state), "subscribers.json")
}

// followingPath lists the devices whose agent alerts this device asked for.
func followingPath(state string) string { return filepath.Join(alerts.Dir(state), "following.json") }

func load(path string) map[string]Subscription {
	out := map[string]Subscription{}
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func set(path, peer, name, st string) (Subscription, error) {
	if peer == "" {
		return Subscription{}, errors.New("device ID required")
	}
	if st != On && st != Paused && st != Off {
		return Subscription{}, ErrState
	}
	subMu.Lock()
	defer subMu.Unlock()
	all := load(path)
	sub := all[peer]
	if st == Off {
		delete(all, peer)
		sub = Subscription{Name: sub.Name, State: Off}
	} else {
		if name != "" {
			sub.Name = name
		}
		if sub.State != st {
			sub.State, sub.Changed = st, time.Now().UnixMilli()
		}
		all[peer] = sub
	}
	b, _ := json.Marshal(all)
	return sub, alerts.WritePrivate(path, b)
}

// Subscribers lists the devices subscribed to this device's agent alerts, by device ID.
func Subscribers(state string) map[string]Subscription { return load(subscribersPath(state)) }

// SetSubscriber records a paired device's subscription here (off removes it).
func SetSubscriber(state, peer, name, st string) (Subscription, error) {
	return set(subscribersPath(state), peer, name, st)
}

// ActiveSubscribers lists the devices that get alerts now: subscribed and not paused.
func ActiveSubscribers(state string) []string {
	var out []string
	for id, sub := range Subscribers(state) {
		if sub.State == On {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// Following lists the devices this one subscribed to, by device ID.
func Following(state string) map[string]Subscription { return load(followingPath(state)) }

// SetFollowing records this device's own subscription to a paired device (off removes it).
func SetFollowing(state, peer, name, st string) (Subscription, error) {
	return set(followingPath(state), peer, name, st)
}

// FollowState is this device's subscription to peer: on, paused or off.
func FollowState(state, peer string) string {
	if sub, ok := Following(state)[peer]; ok {
		return sub.State
	}
	return Off
}

// startedPath records the paired devices this one started or used agent chats on lately.
func startedPath(state string) string { return filepath.Join(alerts.Dir(state), "started.json") }

// StartedFor is how long a chat started on another device keeps its alerts coming here
// without a subscription.
const StartedFor = 30 * 24 * time.Hour

// NoteStarted records that this device started or used an agent chat on peer: that device's
// alerts about the chats this one started come here even without a subscription.
func NoteStarted(state, peer string) error {
	if peer == "" {
		return errors.New("device ID required")
	}
	subMu.Lock()
	defer subMu.Unlock()
	all := Started(state)
	all[peer] = time.Now().UnixMilli()
	b, _ := json.Marshal(all)
	return alerts.WritePrivate(startedPath(state), b)
}

// Started lists the devices this one used agent chats on within StartedFor: device ID → when
// (Unix milliseconds).
func Started(state string) map[string]int64 {
	out := map[string]int64{}
	if raw, err := os.ReadFile(startedPath(state)); err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	for id, at := range out {
		if time.Since(time.UnixMilli(at)) > StartedFor {
			delete(out, id)
		}
	}
	return out
}
