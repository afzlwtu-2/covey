package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"covey/internal/agents"
	"covey/internal/server"
	"covey/internal/storage"
)

const notifyUsage = `notify [--title T] [--body B] [--source S] [--kind question|approval|done|failed|bell]
notify --hook claude            read a Claude Code Notification/Stop hook event from stdin
notify --codex EVENT_JSON       a Codex notify event
notify --bell                   a terminal bell (dropped if a specific alert arrives within 1.5 s)
notify --always ...             send even though no Agents-tab agent is behind it (a test or your own alert)
notify receive on|off           show alerts from paired devices on this device
                                (default: on once agents are set up in the Agents tab)
Hooks and terminal sessions alert only through --always: alerts come from agents started or
opened in the Agents tab, and can be muted there.
notify status`

const notifyPreference = "notify-v1"

// errSilentEvent marks an agent event that is deliberately not forwarded.
var errSilentEvent = errors.New("not a user-facing event")

type notifySettings struct {
	Receive *bool `json:"receive,omitempty"`
}

// A device shows alerts from paired devices only when asked to (notify receive on) or, by
// default, once it has set up agents in its own Agents tab. Being paired is not enough.
func (n notifySettings) receives(stateDir string) bool {
	if n.Receive != nil {
		return *n.Receive
	}
	return agents.SetUp(stateDir)
}

// receiveReason says why alerts are on or off, for notify status.
func (n notifySettings) receiveReason(stateDir string) string {
	switch {
	case n.Receive != nil:
		return "set by notify receive"
	case agents.SetUp(stateDir):
		return "agents are set up on this device"
	default:
		return "no agents are set up on this device"
	}
}

func loadNotifySettings(ctx context.Context, s *storage.Store) notifySettings {
	var out notifySettings
	var raw string
	if err := s.DB.QueryRowContext(ctx, "SELECT value FROM preferences WHERE key=?", notifyPreference).Scan(&raw); err == nil {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func saveNotifySettings(ctx context.Context, s *storage.Store, n notifySettings) error {
	b, _ := json.Marshal(n)
	_, err := s.DB.ExecContext(ctx, "INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", notifyPreference, string(b))
	return err
}

func notifyInbox(stateDir string) string { return filepath.Join(stateDir, "notify", "inbox") }

// deliverNotification shows an alert received from a paired device. Android: the app watches
// the private inbox and posts it to its "Agent alerts" channel. Linux: a desktop notification.
func deliverNotification(stateDir string, s *storage.Store) func(context.Context, server.Notification) error {
	return func(ctx context.Context, n server.Notification) error {
		if !loadNotifySettings(ctx, s).receives(stateDir) {
			return errors.New("notifications off")
		}
		b, _ := json.Marshal(n)
		var rnd [6]byte
		_, _ = rand.Read(rnd[:])
		name := fmt.Sprintf("%019d-%s.json", time.Now().UnixNano(), hex.EncodeToString(rnd[:]))
		if err := writePrivate(filepath.Join(notifyInbox(stateDir), name), b); err != nil {
			return err
		}
		if runtime.GOOS == "linux" {
			desktopNotify(n)
		}
		return nil
	}
}

func notificationText(n server.Notification) (string, string) {
	title := n.Title
	if n.From != "" {
		title += " · " + n.From
	}
	return title, n.Body
}

// notifier sends alerts to paired devices from the agent; terminal bells wait briefly so the
// specific alert an agent raises at the same moment replaces them.
type notifier struct {
	mu       sync.Mutex
	s        *storage.Store
	dial     t3PeerDialer
	stateDir string
	// reg lists the agents the Agents tab started or opened; alerts from any other agent are dropped.
	reg       *agents.Registry
	lastSpec  time.Time
	pending   *time.Timer
	lastKey   string
	lastKeyAt time.Time
	// Last alert per kind, to drop the T3 watcher's copy of an event an agent's own hook
	// (or vice versa) already reported.
	lastKind map[string]struct {
		at     time.Time
		fromT3 bool
	}
}

const crossSourceWindow = 5 * time.Second

const bellHold = 1500 * time.Millisecond

// agentAllowed reports whether an agent the Agents tab started or opened, and has not muted,
// is behind the alert. Agents that were never opened there (a plain terminal session, a hook)
// cannot alert; `notify --always` is for a person sending a test or an alert of their own.
func (nt *notifier) agentAllowed(key string) bool {
	return key != "" && nt.reg.Allows(key)
}

func (nt *notifier) submit(n server.Notification) {
	n = n.Sanitize()
	nt.mu.Lock()
	defer nt.mu.Unlock()
	key := n.Source + "|" + n.Kind + "|" + n.Title + "|" + n.Body
	if key == nt.lastKey && time.Since(nt.lastKeyAt) < 3*time.Second {
		return // the same alert twice (hook plus helper)
	}
	nt.lastKey, nt.lastKeyAt = key, time.Now()
	if n.Kind != "bell" {
		if nt.lastKind == nil {
			nt.lastKind = map[string]struct {
				at     time.Time
				fromT3 bool
			}{}
		}
		prev, seen := nt.lastKind[n.Kind]
		fromT3 := n.Source == "t3"
		nt.lastKind[n.Kind] = struct {
			at     time.Time
			fromT3 bool
		}{time.Now(), fromT3}
		if seen && prev.fromT3 != fromT3 && time.Since(prev.at) < crossSourceWindow {
			return
		}
	}
	if n.Kind == "bell" {
		if time.Since(nt.lastSpec) < bellHold {
			return
		}
		if nt.pending != nil {
			nt.pending.Stop()
		}
		nt.pending = time.AfterFunc(bellHold, func() { nt.fanout(n) })
		return
	}
	nt.lastSpec = time.Now()
	if nt.pending != nil {
		nt.pending.Stop()
		nt.pending = nil
	}
	go nt.fanout(n)
}

func (nt *notifier) fanout(n server.Notification) {
	peers, err := nt.s.Peers()
	if err != nil {
		return
	}
	body, _ := json.Marshal(n)
	results := map[string]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range peers {
		if p.Status != "paired" {
			continue
		}
		wg.Add(1)
		go func(id, name string) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			hc := &http.Client{Transport: &http.Transport{
				DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return nt.dial(ctx, id) },
			}}
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://covey.peer"+server.NotifyPath, bytes.NewReader(body))
			req.Header.Set("X-Covey-Version", "1")
			req.Header.Set("Content-Type", "application/json")
			status := "sent"
			if res, err := hc.Do(req); err != nil {
				status = "unreachable"
			} else {
				_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
				res.Body.Close()
				if res.StatusCode != http.StatusAccepted {
					status = fmt.Sprintf("refused (HTTP %d)", res.StatusCode)
				}
			}
			mu.Lock()
			results[name] = status
			mu.Unlock()
		}(p.ID, p.Name)
	}
	wg.Wait()
	rec, _ := json.Marshal(map[string]any{"at": time.Now().UTC().Format(time.RFC3339), "title": n.Title, "results": results})
	_ = writePrivate(filepath.Join(nt.stateDir, "notify", "last-sent.json"), rec)
}

// parseHookNotification builds an alert from a Claude Code hook event (stdin JSON).
func parseClaudeHook(raw []byte) (server.Notification, error) {
	var ev struct {
		Event   string `json:"hook_event_name"`
		Message string `json:"message"`
		Type    string `json:"notification_type"`
		Cwd     string `json:"cwd"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		return server.Notification{}, errors.New("invalid Claude hook event")
	}
	project := filepath.Base(ev.Cwd)
	n := server.Notification{Source: "claude", Body: ev.Message}
	switch {
	case ev.Event == "Stop":
		n.Kind, n.Title = "done", "Claude finished"
	case strings.Contains(strings.ToLower(ev.Message+" "+ev.Type), "permission"):
		n.Kind, n.Title = "approval", "Claude needs your approval"
	default:
		n.Kind, n.Title = "question", "Claude is waiting for you"
	}
	if project != "" && project != "." && project != "/" {
		n.Title += " · " + project
	}
	return n, nil
}

// parseCodexEvent builds an alert from Codex's notify program argument.
func parseCodexEvent(raw string) (server.Notification, error) {
	var ev map[string]any
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		return server.Notification{}, errors.New("invalid Codex event")
	}
	typ, _ := ev["type"].(string)
	msg, _ := ev["last-assistant-message"].(string)
	// Structured output (for example T3 asking Codex for a thread title) is not a human turn.
	if trimmed := strings.TrimSpace(msg); strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
		return server.Notification{}, errSilentEvent
	}
	n := server.Notification{Source: "codex", Body: msg}
	switch {
	case typ == "agent-turn-complete":
		n.Kind, n.Title = "done", "Codex finished"
	case strings.Contains(typ, "approval"):
		n.Kind, n.Title = "approval", "Codex needs your approval"
	default:
		n.Kind, n.Title = "question", "Codex needs you"
	}
	if cwd, _ := ev["cwd"].(string); cwd != "" {
		n.Title += " · " + filepath.Base(cwd)
	}
	return n, nil
}

func notifyCommand(s *storage.Store, stateDir string, a []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if len(a) >= 2 && a[1] == "receive" {
		if len(a) != 3 || (a[2] != "on" && a[2] != "off") {
			return errors.New("notify receive on|off")
		}
		on := a[2] == "on"
		if err := saveNotifySettings(ctx, s, notifySettings{Receive: &on}); err != nil {
			return err
		}
		return output(map[string]bool{"receive": on})
	}
	if len(a) == 2 && a[1] == "status" {
		ns := loadNotifySettings(ctx, s)
		out := map[string]any{"receive": ns.receives(stateDir), "reason": ns.receiveReason(stateDir)}
		if raw, err := os.ReadFile(filepath.Join(stateDir, "notify", "last-sent.json")); err == nil {
			out["last_sent"] = json.RawMessage(raw)
		}
		return output(out)
	}
	var n server.Notification
	always := false
	for i := 1; i < len(a); i++ {
		val := func() string {
			if i+1 >= len(a) {
				return ""
			}
			i++
			return a[i]
		}
		switch a[i] {
		case "--title":
			n.Title = val()
		case "--body":
			n.Body = val()
		case "--source":
			n.Source = val()
		case "--kind":
			n.Kind = val()
		case "--always":
			always = true
		case "--bell":
			n = server.Notification{Kind: "bell", Source: "terminal", Title: "An agent needs attention"}
		case "--hook":
			if val() != "claude" {
				return errors.New(notifyUsage)
			}
			raw, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
			if err != nil {
				return err
			}
			if n, err = parseClaudeHook(raw); err != nil {
				return err
			}
		case "--codex":
			var err error
			if n, err = parseCodexEvent(val()); errors.Is(err, errSilentEvent) {
				return output(map[string]string{"status": "ignored"})
			} else if err != nil {
				return err
			}
		default:
			return errors.New(notifyUsage)
		}
	}
	if n.Title == "" && n.Body == "" {
		return errors.New(notifyUsage)
	}
	gi, err := readGatewayInfo(stateDir)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(struct {
		server.Notification
		Always bool `json:"always,omitempty"`
	}{n.Sanitize(), always})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(gi.URL, "/")+"/notify", bytes.NewReader(body))
	req.Header.Set("X-Covey-Gateway", gi.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		return fmt.Errorf("the Covey agent refused the alert (HTTP %d)", res.StatusCode)
	}
	var reply struct {
		Status string `json:"status"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&reply)
	if reply.Status == "" {
		reply.Status = "queued"
	}
	return output(map[string]string{"status": reply.Status})
}
