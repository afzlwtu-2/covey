// Selects the native credential file and runtime for each supported loan provider.
package agentchat

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

var loanProviders = []string{"claude", "codex", "qwen", "agy"}

const (
	qwenOAuthFile        = "oauth_creds.json"
	qwenSubscriptionFile = "subscription_credentials.json"
	agyLoanFile          = "keyring.json"
)

func (m *Manager) agyKeyringFile(name string) string {
	return filepath.Join(m.State, "agentchat", "agy-keyrings", name+".json")
}

// A declared file is selected for the whole lease. It is a format identifier,
// never a path chosen by the peer.
func loanFilename(provider, selected string) string {
	switch provider {
	case "qwen":
		if selected == qwenOAuthFile || selected == qwenSubscriptionFile {
			return selected
		}
	case "agy":
		if selected == "" || selected == agyLoanFile {
			return agyLoanFile
		}
	case "claude", "codex":
		if native := signinCredential(provider); selected == "" || selected == native {
			return native
		}
	}
	return ""
}

func (b heldBorrow) credential() string { return loanFilename(b.Provider, b.Credential) }

func qwenLoanKind(file string) string {
	if file == qwenSubscriptionFile {
		return "qwen-subscription"
	}
	return "qwen-oauth"
}

func qwenAuthSetting(dir string) string {
	var cfg struct {
		Security struct {
			Auth struct {
				SelectedType string `json:"selectedType"`
			} `json:"auth"`
		} `json:"security"`
	}
	readJSON(filepath.Join(dir, "settings.json"), &cfg)
	return cfg.Security.Auth.SelectedType
}

func qwenLoanFile(dir string) string {
	auth := qwenAuthSetting(dir)
	files := []string{qwenSubscriptionFile, qwenOAuthFile}
	for _, file := range files {
		if auth != "" && auth != qwenLoanKind(file) {
			continue
		}
		data, err := readLoanCredential(filepath.Join(dir, file))
		if err == nil && validLoanCredential("qwen", file, data) {
			return file
		}
	}
	return ""
}

func (m *Manager) initializeQwenLoan(dir, file string) error {
	path := filepath.Join(dir, "settings.json")
	var config map[string]json.RawMessage
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &config); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if config == nil {
		// Reuse shared features without copying API keys, auth state or provider endpoints.
		config = map[string]json.RawMessage{}
		var shared map[string]json.RawMessage
		readJSON(filepath.Join(m.defaultLoanDir("qwen"), "settings.json"), &shared)
		for _, key := range []string{"context", "mcpServers", "mcp", "general", "ui"} {
			if val, ok := shared[key]; ok {
				config[key] = val
			}
		}
		for _, name := range []string{"QWEN.md", "skills", "memories"} {
			target := filepath.Join(m.defaultLoanDir("qwen"), name)
			if _, err := os.Stat(target); err == nil {
				if err := os.Symlink(target, filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrExist) {
					return err
				}
			}
		}
	}
	var security map[string]json.RawMessage
	_ = json.Unmarshal(config["security"], &security)
	if security == nil {
		security = map[string]json.RawMessage{}
	}
	security["auth"], _ = json.Marshal(map[string]string{"selectedType": qwenLoanKind(file)})
	config["security"], _ = json.Marshal(security)
	return storeBorrowRecord(path, config)
}

func (m *Manager) loanDir(provider, name string) string {
	if name == "" {
		return m.defaultLoanDir(provider)
	}
	if provider == "agy" {
		return m.agyKeyringFile(name) // Antigravity pins the individual keyring file.
	}
	if l := m.login(provider, name); l != nil && l.ConfigDir != "" && len(l.Command) == 0 {
		return m.loginDirectory(l.ConfigDir)
	}
	return m.signinDir(provider, name)
}

func ownerLoanPaths(provider, dir, file string) (string, string) {
	if provider == "agy" {
		return dir, dir + "." + parkedSignin
	}
	return filepath.Join(dir, file), filepath.Join(dir, parkedSignin)
}

func (m *Manager) selectedLoanFile(provider, dir string) string {
	if provider == "qwen" {
		return qwenLoanFile(dir)
	}
	return loanFilename(provider, "")
}

func (m *Manager) canOfferLoan(provider, name string) bool {
	if !slices.Contains(loanProviders, provider) || provider == "agy" && name == "" {
		return false
	}
	if m.leases()[leaseKey(provider, name)].Persistent {
		return true
	}
	if l := m.login(provider, name); l != nil && (l.ConfigDir == "" || len(l.Command) != 0) {
		return false
	}
	dir := m.loanDir(provider, name)
	if provider == "claude" && m.chControlsLoanDir(dir) {
		return false
	}
	file := m.selectedLoanFile(provider, dir)
	if file == "" {
		return false
	}
	cred, _ := ownerLoanPaths(provider, dir, file)
	data, err := readLoanCredential(cred)
	return err == nil && validLoanCredential(provider, file, data)
}

type nativeLoanToken struct {
	Access        string `json:"access_token"`
	Refresh       string `json:"refresh_token"`
	ExpiryDate    int64  `json:"expiry_date"`
	ExpiresAt     int64  `json:"expires_at"`
	ExpiryMS      int64  `json:"expiresAt"`
	ExpiryRFC3339 string `json:"expiry"`
	RefreshExpiry int64  `json:"refresh_token_expires_at"`
}

func loanNativeToken(provider, file string, raw []byte) nativeLoanToken {
	var token nativeLoanToken
	if provider == "qwen" && file == qwenSubscriptionFile {
		var doc struct {
			Tokens nativeLoanToken `json:"tokens"`
		}
		_ = json.Unmarshal(raw, &doc)
		return doc.Tokens
	}
	_ = json.Unmarshal(raw, &token)
	return token
}

func agyLoanItem(raw []byte) (ssStored, bool) {
	var record ssFile
	if json.Unmarshal(raw, &record) == nil {
		for _, item := range record.Items {
			if item.Attributes["service"] != "" && len(item.Value) != 0 {
				return item, true
			}
		}
	}
	return ssStored{}, false
}

func validLoanCredential(provider, file string, raw []byte) bool {
	switch provider {
	case "qwen":
		t := loanNativeToken(provider, file, raw)
		return t.Access != "" && t.Refresh != ""
	case "agy":
		var data ssFile
		item, ok := agyLoanItem(raw)
		token := agyLoanToken(item.Value)
		return ok && json.Unmarshal(raw, &data) == nil && len(data.Items) == 1 && token.Access != "" && token.Refresh != ""
	default:
		return validBorrowOAuth(provider, raw)
	}
}

func (m *Manager) retireAgyLoanKeyring(name string) error {
	m.keyringMu.Lock()
	defer m.keyringMu.Unlock()
	k := m.keyrings[name]
	if k == nil {
		return nil
	}
	k.mu.Lock()
	busy := k.refs > 0
	k.mu.Unlock()
	if busy || userProcessHasEnv("agy", "DBUS_SESSION_BUS_ADDRESS", k.addr) {
		return fmt.Errorf("%w: Antigravity is still using this keyring", ErrBusy)
	}
	k.close()
	delete(m.keyrings, name)
	return nil
}

// Refuse a duplicate desktop sign-in, since moving a Covey keyring file would
// otherwise leave another process able to refresh that same account.
func (m *Manager) agyLoanOnDesktop(name string) bool {
	if m.terminalChoice()["agy"] == name {
		return true
	}
	item, ok := m.agySecret(name)
	tool := m.Launcher.lookPath("secret-tool")
	if !ok || tool == "" {
		return false
	}
	raw, err := m.lookupDesktopAgyItem(tool, item)
	if err != nil {
		return false
	}
	desktop, profile := agyLoanToken(raw), agyLoanToken(item.Value)
	email := agyEmail(item.Value)
	return profile.Refresh != "" && profile.Refresh == desktop.Refresh ||
		email != "" && email == agyEmail(raw)
}

func (m *Manager) loginDirectory(dir string) string {
	if tail, ok := strings.CutPrefix(dir, "~/"); ok {
		dir = filepath.Join(m.home(), tail)
	}
	if !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Clean(dir)
}

func agyLoanToken(raw []byte) nativeLoanToken {
	var data struct {
		Token nativeLoanToken `json:"token"`
	}
	_ = json.Unmarshal(raw, &data)
	return data.Token
}

func expiryOfPortableSignin(provider string, raw []byte) tokenExpiry {
	var token nativeLoanToken
	if provider == "agy" {
		item, _ := agyLoanItem(raw)
		token = agyLoanToken(item.Value)
	} else {
		token = loanNativeToken(provider, qwenSubscriptionFile, raw)
		if token.Access == "" {
			token = loanNativeToken(provider, qwenOAuthFile, raw)
		}
	}
	at := max(token.ExpiryDate, token.ExpiresAt, token.ExpiryMS)
	if stamp, err := time.Parse(time.RFC3339Nano, token.ExpiryRFC3339); err == nil {
		at = stamp.Unix()
	}
	return tokenExpiry{Access: firstExpiry(at, token.Access), Refresh: firstExpiry(token.RefreshExpiry, token.Refresh)}
}

func (m *Manager) chControlsLoanDir(dir string) bool {
	var cfg struct {
		Profile string `json:"profile"`
	}
	readJSON(filepath.Join(m.home(), ".config", "claude-handoff", "config.json"), &cfg)
	if cfg.Profile == "" {
		return false
	}
	chDir := m.loginDirectory(cfg.Profile)
	if chDir == "" {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(chDir); err == nil {
		chDir = resolved
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	return chDir == filepath.Clean(dir)
}
