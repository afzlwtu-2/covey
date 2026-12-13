// Package push sends Firebase Cloud Messaging (HTTP v1) wake messages with a service
// account key, using only the standard library: an RS256 JWT buys an OAuth token, which is
// cached until shortly before it expires.
package push

import (
	"bytes"
	"context"
	gwsocket "covey/internal/netgw/socket"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	messagingScope  = "https://www.googleapis.com/auth/firebase.messaging"
	defaultTokenURI = "https://oauth2.googleapis.com/token"
	defaultEndpoint = "https://fcm.googleapis.com"
)

// ErrUnregistered means FCM no longer knows the device token; the caller should forget it.
var ErrUnregistered = errors.New("push: token unregistered")

// ServiceAccount is the part of a Google service-account key file the sender needs.
type ServiceAccount struct {
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

// FCM sends messages for one Firebase project.
type FCM struct {
	ProjectID   string
	ClientEmail string
	Key         *rsa.PrivateKey
	TokenURI    string
	// Endpoint is the FCM API base URL; tests point it at a fake server.
	Endpoint string
	HTTP     *http.Client

	mu      sync.Mutex
	token   string
	expires time.Time
}

// LoadServiceAccount reads a key file and refuses one other users can read.
func LoadServiceAccount(path string) (*FCM, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s must not be readable by other users (chmod 600)", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var sa ServiceAccount
	if err := json.Unmarshal(raw, &sa); err != nil {
		return nil, fmt.Errorf("service account: %w", err)
	}
	return New(sa)
}

// New builds a sender from a parsed service account.
func New(sa ServiceAccount) (*FCM, error) {
	if sa.ProjectID == "" || sa.ClientEmail == "" {
		return nil, errors.New("service account: project_id and client_email are required")
	}
	block, _ := pem.Decode([]byte(sa.PrivateKey))
	if block == nil {
		return nil, errors.New("service account: private_key is not PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		if k, err2 := x509.ParsePKCS1PrivateKey(block.Bytes); err2 == nil {
			parsed = k
		} else {
			return nil, fmt.Errorf("service account key: %w", err)
		}
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("service account key is not RSA")
	}
	uri := sa.TokenURI
	if uri == "" {
		uri = defaultTokenURI
	}
	return &FCM{ProjectID: sa.ProjectID, ClientEmail: sa.ClientEmail, Key: key, TokenURI: uri}, nil
}

func (f *FCM) client() *http.Client {
	if f.HTTP != nil {
		return f.HTTP
	}
	return gwsocket.HTTPClient(15 * time.Second)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// assertion is the signed JWT exchanged for an access token.
func (f *FCM) assertion(now time.Time) (string, error) {
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss":   f.ClientEmail,
		"scope": messagingScope,
		"aud":   f.TokenURI,
		"iat":   now.Unix(),
		"exp":   now.Add(time.Hour).Unix(),
	})
	unsigned := b64(header) + "." + b64(claims)
	sum := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.Key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return unsigned + "." + b64(sig), nil
}

func (f *FCM) accessToken(ctx context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.token != "" && time.Now().Before(f.expires) {
		return f.token, nil
	}
	jwt, err := f.assertion(time.Now())
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {jwt}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.TokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := f.client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("oauth token: HTTP %d", resp.StatusCode)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
		return "", errors.New("oauth token: malformed response")
	}
	life := time.Duration(tok.ExpiresIn) * time.Second
	if life <= 0 {
		life = time.Hour
	}
	f.token, f.expires = tok.AccessToken, time.Now().Add(life-2*time.Minute)
	return f.token, nil
}

// Send delivers a high-priority data message to one device token. ttl bounds how long FCM
// keeps it for an offline device; a wake that arrives late is useless.
func (f *FCM) Send(ctx context.Context, token string, data map[string]string, ttl time.Duration) error {
	access, err := f.accessToken(ctx)
	if err != nil {
		return err
	}
	msg := map[string]any{"message": map[string]any{
		"token": token,
		"data":  data,
		"android": map[string]any{
			"priority": "HIGH",
			"ttl":      fmt.Sprintf("%ds", int(ttl.Seconds())),
		},
	}}
	body, _ := json.Marshal(msg)
	base := f.Endpoint
	if base == "" {
		base = defaultEndpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/projects/"+url.PathEscape(f.ProjectID)+"/messages:send", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	reply, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	if resp.StatusCode == http.StatusUnauthorized {
		f.mu.Lock()
		f.token = ""
		f.mu.Unlock()
	}
	if unregistered(resp.StatusCode, reply) {
		return ErrUnregistered
	}
	return fmt.Errorf("fcm: HTTP %d", resp.StatusCode)
}

// unregistered recognises FCM's answers for a token that will never work again.
func unregistered(status int, body []byte) bool {
	if status == http.StatusNotFound {
		return true
	}
	var e struct {
		Error struct {
			Status  string `json:"status"`
			Details []struct {
				ErrorCode string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &e) != nil {
		return false
	}
	for _, d := range e.Error.Details {
		if d.ErrorCode == "UNREGISTERED" {
			return true
		}
	}
	// An invalid token is reported as INVALID_ARGUMENT; so is a malformed message, but
	// the gateway sends only fixed-shape messages.
	return status == http.StatusBadRequest && e.Error.Status == "INVALID_ARGUMENT"
}
