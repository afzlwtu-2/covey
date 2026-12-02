package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"covey/internal/server"
	"covey/internal/storage"
)

// T3 orchestration protocol this watcher speaks (packages/contracts environment.ts).
const t3WatchProtocol = 2

var t3LiveStatuses = map[string]bool{"queued": true, "preparing": true, "starting": true, "running": true, "waiting": true}

// t3Tracker turns `orchestration.subscribeShell` items into alerts: a new pending request
// (approval or question), and a live run ending in completed or failed. The first snapshot
// only sets the baseline, so reconnecting never repeats old alerts.
type t3Tracker struct {
	threads map[string]t3ThreadSeen
	ready   bool
}

type t3ThreadSeen struct {
	status, pending string
}

func providerLabel(id string) string {
	switch {
	case strings.HasPrefix(id, "claude"):
		return "Claude"
	case strings.HasPrefix(id, "codex"):
		return "Codex"
	case strings.HasPrefix(id, "antigravity"), id == "agy":
		return "Antigravity"
	case id == "":
		return "Agent"
	default:
		return strings.ToUpper(id[:1]) + id[1:]
	}
}

func (tr *t3Tracker) apply(raw json.RawMessage) []server.Notification {
	var item struct {
		Kind     string          `json:"kind"`
		Snapshot json.RawMessage `json:"snapshot"`
		Thread   json.RawMessage `json:"thread"`
		ThreadID string          `json:"threadId"`
		Location string          `json:"location"`
	}
	if json.Unmarshal(raw, &item) != nil {
		return nil
	}
	type thread struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		Provider string `json:"providerInstanceId"`
		Status   string `json:"status"`
		Pending  *struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"pendingRuntimeRequest"`
		Deleted  any `json:"deletedAt"`
		Archived any `json:"archivedAt"`
	}
	seen := func(t thread) t3ThreadSeen {
		s := t3ThreadSeen{status: t.Status}
		if t.Pending != nil {
			s.pending = t.Pending.ID
		}
		return s
	}
	switch item.Kind {
	case "snapshot":
		var snap struct {
			Threads []thread `json:"threads"`
		}
		if json.Unmarshal(item.Snapshot, &snap) != nil {
			return nil
		}
		tr.threads = map[string]t3ThreadSeen{}
		for _, t := range snap.Threads {
			tr.threads[t.ID] = seen(t)
		}
		tr.ready = true
		return nil
	case "thread.removed":
		delete(tr.threads, item.ThreadID)
		return nil
	case "thread.updated":
	default:
		return nil
	}
	var t thread
	if json.Unmarshal(item.Thread, &t) != nil || t.ID == "" {
		return nil
	}
	if item.Location == "archive" || t.Deleted != nil {
		delete(tr.threads, t.ID)
		return nil
	}
	prev, known := tr.threads[t.ID]
	now := seen(t)
	tr.threads[t.ID] = now
	if !tr.ready {
		return nil
	}
	who, title := providerLabel(t.Provider), t.Title
	var out []server.Notification
	if now.pending != "" && now.pending != prev.pending {
		n := server.Notification{Source: "t3", Body: title, Agent: "t3:" + t.ID}
		switch t.Pending.Kind {
		case "user-input", "question", "user_input", "elicitation":
			n.Kind, n.Title = "question", who+" has a question"
		case "command":
			n.Kind, n.Title = "approval", who+" wants to run a command"
		case "file-change":
			n.Kind, n.Title = "approval", who+" wants to change files"
		default:
			n.Kind, n.Title = "approval", who+" needs your approval"
		}
		out = append(out, n)
	}
	if known && t3LiveStatuses[prev.status] && !t3LiveStatuses[now.status] {
		switch now.status {
		case "completed":
			out = append(out, server.Notification{Source: "t3", Kind: "done", Title: who + " finished", Body: title, Agent: "t3:" + t.ID})
		case "failed":
			out = append(out, server.Notification{Source: "t3", Kind: "failed", Title: who + " failed", Body: title, Agent: "t3:" + t.ID})
		}
	}
	return out
}

// watchT3 follows this device's T3 server and forwards its alerts to paired devices.
func watchT3(ctx context.Context, stateDir string, s *storage.Store, alerts *notifier) {
	for attempt := 0; ctx.Err() == nil; attempt++ {
		err := watchT3Once(ctx, stateDir, s, alerts)
		if err == nil {
			attempt = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(min(time.Duration(attempt+1)*5*time.Second, time.Minute)):
		}
	}
}

func watchT3Once(ctx context.Context, stateDir string, s *storage.Store, alerts *notifier) error {
	ep, _, err := t3Local(ctx, stateDir, s)
	if err != nil {
		return err
	}
	base := "http://127.0.0.1:" + strconv.Itoa(ep.Port)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/auth/websocket-ticket", nil)
	req.Header.Set("Authorization", "Bearer "+ep.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	var ticket struct {
		Ticket string `json:"ticket"`
	}
	err = json.NewDecoder(res.Body).Decode(&ticket)
	res.Body.Close()
	if err != nil || res.StatusCode/100 != 2 || ticket.Ticket == "" {
		return errors.New("T3 websocket ticket refused")
	}
	q := url.Values{
		"orchestrationProtocol": {strconv.Itoa(t3WatchProtocol)},
		"clientCapabilities":    {"settingsSecretReferences,httpUsageLimitSources"},
		"wsTicket":              {ticket.Ticket},
	}
	c, _, err := websocket.Dial(ctx, "ws://127.0.0.1:"+strconv.Itoa(ep.Port)+"/ws?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	defer c.CloseNow()
	c.SetReadLimit(64 << 20)
	write := func(v any) error {
		b, _ := json.Marshal(v)
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return c.Write(wctx, websocket.MessageText, b)
	}
	if err := write(map[string]any{"_tag": "Request", "id": "1", "tag": "orchestration.subscribeShell",
		"payload": map[string]any{}, "headers": []any{}}); err != nil {
		return err
	}
	pctx, stopPing := context.WithCancel(ctx)
	defer stopPing()
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-pctx.Done():
				return
			case <-t.C:
				if write(map[string]string{"_tag": "Ping"}) != nil {
					c.CloseNow()
					return
				}
			}
		}
	}()
	tr := &t3Tracker{}
	for {
		rctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		_, b, err := c.Read(rctx)
		cancel()
		if err != nil {
			return err
		}
		var msg struct {
			Tag       string            `json:"_tag"`
			RequestID string            `json:"requestId"`
			Values    []json.RawMessage `json:"values"`
		}
		if json.Unmarshal(b, &msg) != nil {
			continue
		}
		switch msg.Tag {
		case "Chunk":
			for _, v := range msg.Values {
				for _, n := range tr.apply(v) {
					if alerts.agentAllowed(n.Agent) {
						alerts.submit(n)
					}
				}
			}
			if err := write(map[string]string{"_tag": "Ack", "requestId": msg.RequestID}); err != nil {
				return err
			}
		case "Exit":
			return errors.New("T3 ended the subscription")
		}
	}
}
