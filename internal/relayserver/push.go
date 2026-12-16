// Push wakes for the relay: Firebase client options announced in "ready", push-token checks, per-pair and daily wake limits, and the loopback push-gateway call.
package relayserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"covey/internal/netgw/socket"
)

const (
	wakeWait   = 20 * time.Second
	pairGap    = 30 * time.Second
	dailyLimit = 200
	day        = 24 * time.Hour
)

// LoadPushClient reads the Firebase client options a relay hands to devices.
func LoadPushClient(path string) (json.RawMessage, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, k := range []string{"project_id", "sender_id", "app_id", "api_key"} {
		s, _ := v[k].(string)
		if s == "" || len(s) > 256 {
			return nil, fmt.Errorf("missing or invalid %s", k)
		}
		out[k] = s
	}
	if raw, ok := v["app_ids"]; ok {
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("app_ids must be an object")
		}
		if len(m) > 16 {
			return nil, errors.New("app_ids has too many entries")
		}
		ids := map[string]string{}
		for pkg, id := range m {
			s, _ := id.(string)
			if !validPackage(pkg) || s == "" || len(s) > 256 {
				return nil, fmt.Errorf("invalid app_ids entry %q", pkg)
			}
			ids[pkg] = s
		}
		out["app_ids"] = ids
	}
	return json.Marshal(out)
}

func validPackage(p string) bool {
	if len(p) < 3 || len(p) > 255 || !strings.Contains(p, ".") {
		return false
	}
	for _, part := range strings.Split(p, ".") {
		if part == "" {
			return false
		}
		for _, b := range []byte(part) {
			if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_') {
				return false
			}
		}
	}
	return true
}

func validToken(t string) bool {
	if len(t) < 20 || len(t) > 4096 {
		return false
	}
	for _, b := range []byte(t) {
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == ':' || b == '-' || b == '.') {
			return false
		}
	}
	return true
}

type decision int

const (
	decisionSend decision = iota
	decisionRecent
	decisionLimited
)

type dayCount struct {
	start time.Time
	n     int
}

// wakeLimits allows one push per dialer and target per 30 s and 200 per target per day.
type wakeLimits struct {
	pairs map[[3]string]time.Time
	daily map[[2]string]*dayCount
}

func (l *wakeLimits) decide(fleet, from, to string, now time.Time) decision {
	if l.pairs == nil {
		l.pairs = map[[3]string]time.Time{}
		l.daily = map[[2]string]*dayCount{}
	}
	if len(l.pairs) > 10_000 {
		for k, t := range l.pairs {
			if now.Sub(t) >= pairGap {
				delete(l.pairs, k)
			}
		}
	}
	if len(l.daily) > 10_000 {
		for k, d := range l.daily {
			if now.Sub(d.start) >= day {
				delete(l.daily, k)
			}
		}
	}
	pair := [3]string{fleet, from, to}
	if t, ok := l.pairs[pair]; ok && now.Sub(t) < pairGap {
		return decisionRecent
	}
	d := l.daily[[2]string{fleet, to}]
	if d == nil || now.Sub(d.start) >= day {
		d = &dayCount{start: now}
		l.daily[[2]string{fleet, to}] = d
	}
	if d.n >= dailyLimit {
		return decisionLimited
	}
	d.n++
	l.pairs[pair] = now
	return decisionSend
}

type sent int

const (
	sentOK sent = iota
	sentUnregistered
	sentFailed
)

// sendWake asks the loopback push gateway to send the wake {"w":"1","n":nonce}.
func sendWake(ctx context.Context, gateway, token, nonce string) sent {
	body, _ := json.Marshal(map[string]any{"token": token, "data": map[string]string{"w": "1", "n": nonce}})
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+gateway+"/v1/send", bytes.NewReader(body))
	if err != nil {
		return sentFailed
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := socket.HTTPClient(20 * time.Second).Do(req)
	if err != nil {
		return sentFailed
	}
	_ = res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return sentOK
	case http.StatusGone:
		return sentUnregistered
	}
	return sentFailed
}
