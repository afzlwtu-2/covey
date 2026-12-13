// The operator grant on the chat's side: the token the operating device sent with its last message, kept in a 0600 file in the chat folder (never in the chat's Info or journal) and handed only to local callers such as the Covey MCP, plus the scopes this device lets agents of chats it operates use.
package agentchat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"covey/internal/opgrant"
)

// OperatorGrant is a token from the device that operates a chat.
type OperatorGrant struct {
	Token    string `json:"token"`
	Device   string `json:"device"`
	Received int64  `json:"received"` // Unix ms
}

func (s *Session) grantFile() string { return filepath.Join(s.dir, "operator-grant.json") }

// keepOperatorGrant stores the token the operating device sent (peer requests only).
func (m *Manager) keepOperatorGrant(id, peer, token string) {
	if peer == "" || token == "" || len(token) > 200 {
		return
	}
	s, err := m.Get(id)
	if err != nil || s.dir == "" {
		return
	}
	g := OperatorGrant{Token: token, Device: peer, Received: nowMS()}
	b, _ := json.Marshal(g)
	if os.MkdirAll(s.dir, 0o700) != nil {
		return
	}
	tmp := s.grantFile() + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, s.grantFile())
	}
}

// OperatorGrantOf is the operating device's last token for chat id, when that device still
// operates it.
func (m *Manager) OperatorGrantOf(id string) (OperatorGrant, error) {
	s, err := m.Get(id)
	if err != nil {
		return OperatorGrant{}, err
	}
	var g OperatorGrant
	b, err := os.ReadFile(s.grantFile())
	if err != nil || json.Unmarshal(b, &g) != nil || g.Token == "" {
		return OperatorGrant{}, fmt.Errorf("%w: %v", ErrBadRequest, opgrant.ErrNoGrant)
	}
	if op := s.Info().Operator; op != g.Device {
		return OperatorGrant{}, fmt.Errorf("%w: the chat is operated from another device now", ErrBadRequest)
	}
	return g, nil
}

// OperatorScopes is what agents in chats this device operates on other devices may use here,
// and for how long after the last message.
func (m *Manager) OperatorScopes() ([]string, time.Duration) {
	set := m.Settings()
	scopes := opgrant.DefaultScopes
	if set.OperatorScopes != nil {
		scopes = *set.OperatorScopes
	}
	ttl := opgrant.DefaultTTL
	if set.OperatorHours > 0 {
		ttl = time.Duration(set.OperatorHours) * time.Hour
	}
	return slices.Clone(scopes), ttl
}

func checkOperatorScopes(scopes *[]string, hours int) error {
	if hours < 0 || hours > 72 {
		return fmt.Errorf("%w: operator_hours is 0 to 72", ErrBadRequest)
	}
	if scopes == nil {
		return nil
	}
	for _, sc := range *scopes {
		if !slices.Contains(opgrant.AllScopes, sc) {
			return fmt.Errorf("%w: unknown operator scope %q", ErrBadRequest, sc)
		}
	}
	return nil
}

func (m *Manager) operatorGrantRoutes(mux interface {
	HandleFunc(string, func(http.ResponseWriter, *http.Request))
}) {
	mux.HandleFunc("GET "+Prefix+"/sessions/{id}/operator/grant", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		g, err := m.OperatorGrantOf(r.PathValue("id"))
		reply(w, g, err)
	})
}
