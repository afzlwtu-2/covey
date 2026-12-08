// The push gateway is a loopback-only HTTP service next to covey-relay: the relay asks it to
// wake a device, and only this process holds the Firebase service-account key.
package push

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"time"
)

// WakeTTL is how long FCM keeps a wake for a device that is offline; a dialer gives up
// after about 20 s, so a later wake only costs battery.
const WakeTTL = 60 * time.Second

// Sender delivers one data message; *FCM implements it.
type Sender interface {
	Send(ctx context.Context, token string, data map[string]string, ttl time.Duration) error
}

var (
	tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_:\-.]+$`)
	dataKey      = regexp.MustCompile(`^[a-z]{1,8}$`)
	dataValue    = regexp.MustCompile(`^[A-Za-z0-9_\-]{0,64}$`)
)

type sendRequest struct {
	Token string            `json:"token"`
	Data  map[string]string `json:"data"`
}

// Handler serves POST /v1/send {"token":…,"data":{…}}. Data is limited to a few short
// keys so the gateway cannot be used to carry content, only wakes.
func Handler(s Sender) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/send", func(w http.ResponseWriter, r *http.Request) {
		var req sendRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&req); err != nil || !ValidToken(req.Token) || len(req.Data) > 4 {
			reply(w, http.StatusBadRequest, "bad_request")
			return
		}
		for k, v := range req.Data {
			if !dataKey.MatchString(k) || !dataValue.MatchString(v) {
				reply(w, http.StatusBadRequest, "bad_request")
				return
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		switch err := s.Send(ctx, req.Token, req.Data, WakeTTL); {
		case err == nil:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case errors.Is(err, ErrUnregistered):
			reply(w, http.StatusGone, "unregistered")
		default:
			reply(w, http.StatusBadGateway, "push_failed")
		}
	})
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	return mux
}

// ValidToken accepts an FCM registration token's shape (20 to 4096 URL-safe characters).
func ValidToken(t string) bool {
	return len(t) >= 20 && len(t) <= 4096 && tokenPattern.MatchString(t)
}

func reply(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	b, _ := json.Marshal(map[string]string{"error": code})
	_, _ = w.Write(b)
}

// Listen refuses any address that is not loopback: the gateway has no authentication of
// its own and relies on running beside the relay.
func Listen(addr string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return nil, errors.New("push gateway: listen address must be a loopback IP (for example 127.0.0.1:4318)")
	}
	return net.Listen("tcp", addr)
}
