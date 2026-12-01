// Package publicshare serves individually selected files and folders to
// unpaired devices over read-only HTTP and FTP.
//
// Every share is an explicit user choice. HTTP addresses a share through an
// unguessable token, and FTP through a per-share user name. Both servers only
// accept private, link-local, loopback and CGNAT/Tailscale peers unless the
// owner enables public peers, and both stay read-only.
package publicshare

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

const (
	ConfigFile      = "public-shares.json"
	StatusFile      = "public-share-status.json"
	LockFile        = "public-share.lock"
	DefaultHTTPPort = 8780
	DefaultFTPPort  = 2121
	configVersion   = 1
	maxShares       = 256
)

type Share struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Path  string `json:"path"`
	Kind  string `json:"kind"`
	Token string `json:"token"`
	// Code is a short, case-insensitive link path that can be typed by hand
	// after the address and port, as in http://192.168.1.5:8780/k7m3pq.
	Code string `json:"code,omitempty"`
	// Alias names a shared file for downloaders, for example an installed
	// APK whose real name is base.apk.
	Alias string `json:"alias,omitempty"`
	// Key marks a share the app maintains itself, such as its own package.
	Key       string `json:"key,omitempty"`
	User      string `json:"user"`
	Password  string `json:"password,omitempty"`
	HTTP      bool   `json:"http"`
	FTP       bool   `json:"ftp"`
	CreatedAt int64  `json:"created_at"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
	Disabled  bool   `json:"disabled,omitempty"`
}

type Config struct {
	Version     int     `json:"version"`
	HTTPPort    int     `json:"http_port"`
	FTPPort     int     `json:"ftp_port"`
	PassiveMin  int     `json:"ftp_passive_min,omitempty"`
	PassiveMax  int     `json:"ftp_passive_max,omitempty"`
	AllowPublic bool    `json:"allow_public,omitempty"`
	Shares      []Share `json:"shares"`
}

func DefaultConfig() *Config {
	return &Config{Version: configVersion, HTTPPort: DefaultHTTPPort, FTPPort: DefaultFTPPort, Shares: []Share{}}
}

// Active reports whether a share may be served at the given time.
func (s *Share) Active(now time.Time) bool {
	return !s.Disabled && (s.ExpiresAt == 0 || now.UnixMilli() < s.ExpiresAt)
}

// CheckPassword compares in constant time. A share without a password accepts any.
func (s *Share) CheckPassword(password string) bool {
	if s.Password == "" {
		return true
	}
	return subtle.ConstantTimeCompare([]byte(s.Password), []byte(password)) == 1
}

func (c *Config) Validate() error {
	if c.Version != configVersion {
		return fmt.Errorf("unsupported public share configuration version %d", c.Version)
	}
	for _, port := range []int{c.HTTPPort, c.FTPPort} {
		if port < 1 || port > 65535 {
			return errors.New("public share ports must be between 1 and 65535")
		}
	}
	if c.HTTPPort == c.FTPPort {
		return errors.New("HTTP and FTP need different ports")
	}
	if (c.PassiveMin == 0) != (c.PassiveMax == 0) || c.PassiveMin < 0 || c.PassiveMax > 65535 || c.PassiveMin > c.PassiveMax {
		return errors.New("FTP passive port range is invalid")
	}
	if len(c.Shares) > maxShares {
		return fmt.Errorf("at most %d public shares are supported", maxShares)
	}
	ids, tokens, users, codes, keys := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, s := range c.Shares {
		if s.ID == "" || ids[s.ID] || len(s.Token) < 16 || tokens[s.Token] || !validUser(s.User) || users[s.User] {
			return errors.New("public share identifiers must be unique")
		}
		ids[s.ID], tokens[s.Token], users[s.User] = true, true, true
		if s.Code != "" {
			if !ValidCode(s.Code) || codes[s.Code] {
				return errors.New("public share codes must be unique")
			}
			codes[s.Code] = true
		}
		if s.Key != "" {
			if keys[s.Key] || len(s.Key) > 32 {
				return errors.New("public share keys must be unique")
			}
			keys[s.Key] = true
		}
		if s.Alias != "" && (s.Kind != "file" || !validAlias(s.Alias)) {
			return fmt.Errorf("share %q has an invalid file name", s.Name)
		}
		if !filepath.IsAbs(s.Path) || filepath.Clean(s.Path) != s.Path {
			return fmt.Errorf("share %q needs an absolute path", s.Name)
		}
		if s.Kind != "file" && s.Kind != "directory" {
			return fmt.Errorf("share %q must be a file or a folder", s.Name)
		}
		if strings.ContainsAny(s.Password, "\r\n\x00") || len(s.Password) > 128 {
			return errors.New("share passwords cannot contain line breaks and are limited to 128 bytes")
		}
	}
	return nil
}

// Load returns the default configuration when none exists yet.
func Load(stateDir string) (*Config, []byte, error) {
	raw, err := os.ReadFile(filepath.Join(stateDir, ConfigFile))
	if errors.Is(err, os.ErrNotExist) {
		return DefaultConfig(), nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	config := &Config{}
	if err := json.Unmarshal(raw, config); err != nil {
		return nil, raw, fmt.Errorf("public share configuration is unreadable: %w", err)
	}
	if config.Shares == nil {
		config.Shares = []Share{}
	}
	return config, raw, config.Validate()
}

// Save validates and atomically replaces the owner-only configuration.
func Save(stateDir string, config *Config) error {
	if err := config.Validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(stateDir, ConfigFile), raw)
}

func writeAtomic(path string, raw []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// NewShare describes an existing regular file or directory. The caller adds it to a Config.
func NewShare(config *Config, path, name, password string, http, ftp bool, expiresAt int64) (Share, error) {
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) {
		return Share{}, errors.New("choose an absolute file or folder path")
	}
	info, err := os.Stat(path)
	if err != nil {
		return Share{}, err
	}
	kind := "file"
	if info.IsDir() {
		kind = "directory"
	} else if !info.Mode().IsRegular() {
		return Share{}, errors.New("only regular files and folders can be shared")
	}
	if !http && !ftp {
		return Share{}, errors.New("enable HTTP, FTP or both")
	}
	if name == "" {
		name = filepath.Base(path)
	}
	id, err := randomHex(8)
	if err != nil {
		return Share{}, err
	}
	token := make([]byte, 16)
	if _, err := rand.Read(token); err != nil {
		return Share{}, err
	}
	code, err := NewCode(config)
	if err != nil {
		return Share{}, err
	}
	user := uniqueUser(config, name)
	if ftp && password == "" {
		// Without a password the FTP user name is the only secret, so make it
		// as hard to guess as an HTTP link instead of the readable file name.
		suffix, err := randomHex(4)
		if err != nil {
			return Share{}, err
		}
		if len(user) > 23 {
			user = strings.Trim(user[:23], "-_")
		}
		user += "-" + suffix
	}
	share := Share{
		ID: id, Name: name, Path: path, Kind: kind,
		Token: base64.RawURLEncoding.EncodeToString(token), Code: code,
		User: user, Password: password,
		HTTP: http, FTP: ftp, CreatedAt: time.Now().UnixMilli(), ExpiresAt: expiresAt,
	}
	return share, nil
}

// codeAlphabet omits 0, 1, i, l and o, which are easy to misread or mistype.
const (
	codeAlphabet = "23456789abcdefghjkmnpqrstuvwxyz"
	CodeLength   = 6
)

// ValidCode reports whether code is a well-formed short link code.
func ValidCode(code string) bool {
	if len(code) != CodeLength {
		return false
	}
	for _, r := range code {
		if !strings.ContainsRune(codeAlphabet, r) {
			return false
		}
	}
	return true
}

// NewCode returns an unused short code. 31^6 (about 887 million) codes and
// the per-peer failure limit keep a code from being found by guessing.
func NewCode(config *Config) (string, error) {
	taken := map[string]bool{}
	for _, s := range config.Shares {
		taken[s.Code] = true
	}
	limit := byte(256 - 256%len(codeAlphabet))
	for {
		raw := make([]byte, 0, CodeLength)
		buf := make([]byte, 16)
		for len(raw) < CodeLength {
			if _, err := rand.Read(buf); err != nil {
				return "", err
			}
			for _, b := range buf {
				if b < limit && len(raw) < CodeLength {
					raw = append(raw, codeAlphabet[int(b)%len(codeAlphabet)])
				}
			}
		}
		if code := string(raw); !taken[code] {
			return code, nil
		}
	}
}

// AssignCodes gives shares created before short links a code. It reports
// whether anything changed.
func AssignCodes(config *Config) (bool, error) {
	changed := false
	for i := range config.Shares {
		if config.Shares[i].Code != "" {
			continue
		}
		code, err := NewCode(config)
		if err != nil {
			return changed, err
		}
		config.Shares[i].Code = code
		changed = true
	}
	return changed, nil
}

func validAlias(name string) bool {
	return len(name) <= 255 && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00\r\n")
}

// GeneratePassword returns a readable random password of the requested length.
func GeneratePassword(length int) (string, error) {
	const alphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	raw := make([]byte, length)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	for i, b := range raw {
		// 256 % 55 bias is negligible for a convenience password; keep it simple.
		raw[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(raw), nil
}

func randomHex(n int) (string, error) {
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func validUser(user string) bool {
	if user == "" || len(user) > 32 {
		return false
	}
	for _, r := range user {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func uniqueUser(config *Config, name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || unicode.IsSpace(r) || r == '.':
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
				b.WriteByte('-')
			}
		}
		if b.Len() >= 24 {
			break
		}
	}
	base := strings.Trim(b.String(), "-_")
	if base == "" {
		base = "share"
	}
	if len(base) > 24 {
		base = strings.Trim(base[:24], "-_")
	}
	taken := map[string]bool{}
	for _, s := range config.Shares {
		taken[s.User] = true
	}
	candidate := base
	for i := 2; taken[candidate]; i++ {
		candidate = fmt.Sprintf("%s-%d", base, i)
	}
	return candidate
}
