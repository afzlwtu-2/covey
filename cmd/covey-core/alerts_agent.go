// Agent side of alerts: sends queued alerts to the devices subscribed to them over mTLS (direct routes first, then covey-relay), retries unreachable ones, and stores alerts received here.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"covey/internal/agentwatch"
	"covey/internal/alerts"
	"covey/internal/auth"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/transport"
)

// An alert older than this is dropped instead of retried: the moment has passed.
const alertExpiry = time.Hour

const (
	alertFirstRetry = 20 * time.Second
	alertMaxRetry   = 5 * time.Minute
)

type alertPeerDialer func(ctx context.Context, peerID string) (net.Conn, error)

// newAlertDialer opens an mTLS stream to a paired device over its best route.
func newAlertDialer(s *storage.Store, id *auth.Identity, stateDir string, route func() (string, string)) alertPeerDialer {
	return newPeerDialer(s, id, stateDir, route, "", "")
}

// newPeerDialer is newAlertDialer with an optional fixed transport and endpoint (CLI flags).
func newPeerDialer(s *storage.Store, id *auth.Identity, stateDir string, route func() (string, string), transportID, endpoint string) alertPeerDialer {
	return func(ctx context.Context, peerID string) (net.Conn, error) {
		mtls := func(ctx context.Context, id *auth.Identity, s *storage.Store, p transport.Provider, c transport.Candidate) (net.Conn, error) {
			if peer, err := s.Peer(c.DeviceID); err != nil || peer.Status != "paired" {
				return nil, storage.ErrDenied
			}
			raw, err := p.Dial(ctx, c)
			if err != nil {
				return nil, err
			}
			conn := tls.Client(raw, id.ClientTLS(c.DeviceID))
			if err := conn.HandshakeContext(ctx); err != nil {
				_ = conn.Close()
				return nil, err
			}
			return conn, nil
		}
		iface, cidr := route()
		conn, _, err := dialAgentStream(ctx, mtls, s, id, peerID, stateDir, iface, cidr, "", "auto", "auto", false, transportID, endpoint)
		return conn, err
	}
}

// alertResult is what one delivery attempt to one device came to.
type alertResult string

const (
	alertDelivered   alertResult = "delivered"
	alertDeclined    alertResult = "declined" // alerts off, not permitted or not supported there
	alertUnreachable alertResult = "unreachable"
)

func postAlert(ctx context.Context, dial alertPeerDialer, peerID string, body []byte) (alertResult, string) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	hc := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialTLSContext:    func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx, peerID) },
	}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://covey.peer"+alerts.Path, bytes.NewReader(body))
	req.Header.Set("X-Covey-Version", "1")
	req.Header.Set("Content-Type", "application/json")
	res, err := hc.Do(req)
	if err != nil {
		msg, _ := json.Marshal(map[string]string{"alert_delivery": shortID(peerID), "error": err.Error()})
		fmt.Fprintln(os.Stderr, string(msg))
		return alertUnreachable, "unreachable"
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	switch {
	case res.StatusCode == http.StatusConflict && strings.Contains(string(raw), "alerts_paused"):
		return alertDeclined, "paused there"
	case res.StatusCode == http.StatusConflict && strings.Contains(string(raw), "not_subscribed"):
		return alertDeclined, "not subscribed there"
	case res.StatusCode == http.StatusAccepted:
		return alertDelivered, "delivered"
	case res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests:
		return alertUnreachable, fmt.Sprintf("HTTP %d", res.StatusCode)
	case res.StatusCode == http.StatusConflict:
		return alertDeclined, "alerts off there"
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed:
		return alertDeclined, "Covey there is too old for alerts"
	default:
		return alertDeclined, fmt.Sprintf("refused (HTTP %d)", res.StatusCode)
	}
}

type outboxItem struct {
	alert   alerts.Alert
	body    []byte
	pending map[string]string // peer ID → name
	results map[string]string // peer name → last result
	tries   int
	next    time.Time
}

// alertOutbox sends what `covey notify` queues. It sleeps on an inotify watch of the outbox
// and keeps a timer only while some device has not received an alert yet.
type alertOutbox struct {
	state string
	store *storage.Store
	post  func(ctx context.Context, peerID string, body []byte) (alertResult, string)
	items map[string]*outboxItem
	now   func() time.Time
}

// subscribers are the devices that get alerts now: subscribed, not paused, and still allowed
// a terminal here (the grant answers need).
func (o *alertOutbox) subscribers() []string {
	var out []string
	for _, id := range agentwatch.ActiveSubscribers(o.state) {
		if o.allowed(id) {
			out = append(out, id)
		}
	}
	return out
}

// allowed reports whether peer still has a terminal here (the grant answers need).
func (o *alertOutbox) allowed(peer string) bool {
	access, err := o.store.AgentSSHAccess(context.Background(), peer, "")
	return err == nil && access.Allowed
}

func (o *alertOutbox) scan() {
	entries, err := os.ReadDir(alerts.OutboxDir(o.state))
	if err != nil {
		return
	}
	seen := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") {
			continue
		}
		seen[name] = true
		if o.items[name] != nil {
			continue
		}
		path := filepath.Join(alerts.OutboxDir(o.state), name)
		raw, err := os.ReadFile(path)
		var a alerts.Alert
		if err != nil || json.Unmarshal(raw, &a) != nil {
			_ = os.Remove(path)
			continue
		}
		// The hook ran as the agent drew its question; read the choices off the pane now.
		a = agentwatch.WithChoices(o.state, a.Sanitize()).Sanitize()
		to := o.subscribers()
		if a.Also != "" && !slices.Contains(to, a.Also) && o.allowed(a.Also) {
			// The device that started the chat hears about it without subscribing.
			to = append(to, a.Also)
		}
		a.Also = ""
		body, _ := json.Marshal(a)
		item := &outboxItem{alert: a, body: body, pending: map[string]string{}, results: map[string]string{}, next: o.now()}
		for _, id := range to {
			if p, err := o.store.Peer(id); err == nil && p.Status == "paired" {
				item.pending[p.ID] = p.Name
			}
		}
		o.items[name] = item
	}
	for name := range o.items {
		if !seen[name] {
			delete(o.items, name)
		}
	}
}

// due sends every item whose retry time has come and returns when to look again (zero: idle).
func (o *alertOutbox) due(ctx context.Context) time.Time {
	now := o.now()
	type target struct {
		item       *outboxItem
		peer, name string
	}
	var targets []target
	for _, item := range o.items {
		expired := now.Sub(time.UnixMilli(item.alert.At)) > alertExpiry
		if len(item.pending) == 0 || expired || item.next.After(now) {
			continue
		}
		for peerID, peerName := range item.pending {
			targets = append(targets, target{item, peerID, peerName})
		}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, t := range targets {
		wg.Add(1)
		go func(t target) {
			defer wg.Done()
			res, detail := o.post(ctx, t.peer, t.item.body)
			mu.Lock()
			defer mu.Unlock()
			t.item.results[t.name] = detail
			if res != alertUnreachable {
				delete(t.item.pending, t.peer)
			}
		}(t)
	}
	wg.Wait()
	var next time.Time
	for name, item := range o.items {
		expired := o.now().Sub(time.UnixMilli(item.alert.At)) > alertExpiry
		if len(item.pending) == 0 || expired {
			o.record(item)
			_ = os.Remove(filepath.Join(alerts.OutboxDir(o.state), name))
			delete(o.items, name)
			continue
		}
		if !item.next.After(now) {
			item.tries++
			wait := alertFirstRetry << (item.tries - 1)
			if wait > alertMaxRetry || wait <= 0 {
				wait = alertMaxRetry
			}
			item.next = o.now().Add(wait)
		}
		if next.IsZero() || item.next.Before(next) {
			next = item.next
		}
	}
	return next
}

func (o *alertOutbox) record(item *outboxItem) {
	results := map[string]string{}
	for k, v := range item.results {
		results[k] = v
	}
	rec, _ := json.Marshal(map[string]any{
		"at": time.Now().UTC().Format(time.RFC3339), "id": item.alert.ID, "title": item.alert.Title, "results": results,
	})
	_ = alerts.WritePrivate(alerts.SentPath(o.state), rec)
}

func (o *alertOutbox) run(ctx context.Context, wake <-chan struct{}) {
	var timer *time.Timer
	var timerC <-chan time.Time
	for {
		o.scan()
		if next := o.due(ctx); !next.IsZero() {
			d := time.Until(next)
			if d < time.Second {
				d = time.Second
			}
			if timer == nil {
				timer = time.NewTimer(d)
			} else {
				timer.Reset(d)
			}
			timerC = timer.C
		} else {
			timerC = nil
		}
		select {
		case <-ctx.Done():
			return
		case _, ok := <-wake:
			if !ok {
				return
			}
			// Let a burst of writes (hook plus helper) settle.
			time.Sleep(150 * time.Millisecond)
		case <-timerC:
		}
		if timer != nil && !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}
}

// runAlertOutbox starts the outbox sender for the agent.
func runAlertOutbox(ctx context.Context, state string, s *storage.Store, id *auth.Identity, route func() (string, string)) {
	dir := alerts.OutboxDir(state)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	ensureSubscribedHooks(state)
	wake := watchDir(ctx, dir)
	dial := newAlertDialer(s, id, state, route)
	o := &alertOutbox{state: state, store: s, items: map[string]*outboxItem{}, now: time.Now,
		post: func(ctx context.Context, peerID string, body []byte) (alertResult, string) {
			return postAlert(ctx, dial, peerID, body)
		}}
	o.run(ctx, wake)
}

// agentWatch serves the Agents tab of paired devices. Hooks are installed automatically on
// desktops; on Android, agents run in the Covey terminal and its own `covey notify` hooks apply.
func agentWatch(state string) *server.AgentWatch {
	w := &server.AgentWatch{State: state}
	if runtime.GOOS != "android" {
		if home, err := os.UserHomeDir(); err == nil {
			w.Home, w.HookCommand = home, notifyHookCommand(state)
		}
	}
	return w
}

// receiveAlert stores an alert from a paired device and, on Linux desktops, shows it.
func receiveAlert(state string) func(context.Context, alerts.Alert) (bool, error) {
	return func(_ context.Context, a alerts.Alert) (bool, error) {
		fresh, err := alerts.Receive(state, a)
		if err == nil && fresh && runtime.GOOS == "linux" {
			go desktopAlert(a)
		}
		if err == nil && runtime.GOOS != "android" {
			// Only Android consumes the inbox; elsewhere the history is the record.
			trimInbox(state)
		}
		return fresh, err
	}
}

func trimInbox(state string) {
	entries, err := os.ReadDir(alerts.InboxDir(state))
	if err != nil {
		return
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, n := range names {
		_ = os.Remove(filepath.Join(alerts.InboxDir(state), n))
	}
}

func alertText(a alerts.Alert) (string, string) {
	title := a.Title
	if a.From != "" {
		title += " · " + a.From
	}
	return title, a.Body
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
