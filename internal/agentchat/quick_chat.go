// Quick Chat isolated temporary folders (/tmp/chat-id-xxxxxxx on Linux, $PREFIX/tmp/chat-id-xxxxxxx on Termux) and pinned/managed project folders for agent chats.
package agentchat

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const (
	quickChatPrefix   = "chat-id-"
	quickChatSentinel = "__quick__"
)

// quickChatBaseDir returns the temporary parent directory for isolated Quick Chat folders:
// Termux's $TMPDIR / $PREFIX/tmp on Android, and /tmp (falling back to os.TempDir()) elsewhere.
func quickChatBaseDir(env []string) string {
	if runtime.GOOS == "android" {
		if t := strings.TrimSpace(envValue(env, "TMPDIR")); t != "" {
			return filepath.Clean(t)
		}
		if p := strings.TrimSpace(envValue(env, "PREFIX")); p != "" {
			return filepath.Join(filepath.Clean(p), "tmp")
		}
		return "/data/data/com.termux/files/usr/tmp"
	}
	if st, err := os.Stat("/tmp"); err == nil && st.IsDir() {
		return "/tmp"
	}
	return filepath.Clean(os.TempDir())
}

// isHomeDir reports whether dir is the user's home directory (or Termux's home directory on Android),
// where Covey never starts chats directly.
func isHomeDir(dir string, env []string) bool {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return false
	}
	if home := strings.TrimSpace(envValue(env, "HOME")); home != "" && clean == filepath.Clean(home) {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && clean == filepath.Clean(home) {
		return true
	}
	if runtime.GOOS == "android" {
		if clean == "/data/data/com.termux/files/home" || clean == "/data/user/0/com.termux/files/home" {
			return true
		}
	}
	return false
}

// isQuickChatDir reports whether dir is a Covey-created isolated Quick Chat temp directory
// (chat-id-<hex> directly inside a temporary directory).
func isQuickChatDir(dir string, env []string) bool {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." || clean == string(filepath.Separator) || !filepath.IsAbs(clean) {
		return false
	}
	base := filepath.Base(clean)
	if !strings.HasPrefix(base, quickChatPrefix) || len(base) <= len(quickChatPrefix) {
		return false
	}
	parent := filepath.Dir(clean)
	if parent == "/tmp" || parent == filepath.Clean(os.TempDir()) || parent == quickChatBaseDir(env) {
		return true
	}
	return strings.HasSuffix(filepath.ToSlash(parent), "/usr/tmp")
}

// ensureQuickChatDir recreates a Quick Chat's isolated temporary folder (<tmp>/chat-id-xxxxxxx)
// with mode 0750 when it was cleared by a reboot or /tmp cleanup. Non-quick paths are left
// untouched so a deleted or unmounted project folder is never silently recreated.
func ensureQuickChatDir(dir string, env []string) error {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if !isQuickChatDir(clean, env) {
		return nil
	}
	if st, err := os.Stat(clean); err == nil && st.IsDir() {
		return nil
	}
	base := filepath.Dir(clean)
	if err := os.MkdirAll(base, 0o755); err != nil {
		return fmt.Errorf("could not prepare quick chat folder %s: %w", base, err)
	}
	if err := os.MkdirAll(clean, 0o750); err != nil {
		return fmt.Errorf("could not recreate quick chat folder %s: %w", clean, err)
	}
	_ = os.Chmod(clean, 0o750)
	return nil
}

// createQuickChatDir creates an isolated temporary folder <tmp>/chat-id-<7-hex> owned by the
// current user and group with mode 0750 (user rwx, group rx, no world access).
func createQuickChatDir(env []string, chatID string) (string, error) {
	base := quickChatBaseDir(env)
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", fmt.Errorf("%w: could not prepare quick chat folder %s: %v", ErrBadRequest, base, err)
	}
	slug := strings.ToLower(strings.TrimSpace(chatID))
	if len(slug) > 7 {
		slug = slug[:7]
	}
	if slug == "" {
		b := make([]byte, 4)
		_, _ = rand.Read(b)
		slug = hex.EncodeToString(b)[:7]
	}
	dir := filepath.Join(base, quickChatPrefix+slug)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("%w: could not create quick chat folder %s: %v", ErrBadRequest, dir, err)
	}
	_ = os.Chmod(dir, 0o750)
	return dir, nil
}

// PinnedFolders returns the owner's pinned project folders in order, excluding home and quick temp dirs.
func (m *Manager) PinnedFolders() []string {
	env := m.Launcher.environ()
	return normalizePinnedFolders(m.Settings().PinnedFolders, env)
}

func normalizePinnedFolders(list []string, env []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range list {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		if !filepath.IsAbs(clean) || isHomeDir(clean, env) || isQuickChatDir(clean, env) {
			continue
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out
}

// SavePinnedFolders persists the ordered list of pinned project folders.
func (m *Manager) SavePinnedFolders(list []string) ([]string, error) {
	env := m.Launcher.environ()
	clean := normalizePinnedFolders(list, env)
	s := m.Settings()
	s.PinnedFolders = clean
	if err := m.SaveSettings(s); err != nil {
		return nil, err
	}
	return clean, nil
}

// TogglePinFolder pins or unpins one project folder path and returns the updated list.
func (m *Manager) TogglePinFolder(path string, pinned bool) ([]string, error) {
	env := m.Launcher.environ()
	p := filepath.Clean(strings.TrimSpace(path))
	if p == "" || !filepath.IsAbs(p) {
		return nil, fmt.Errorf("%w: folder path must be absolute", ErrBadRequest)
	}
	if isHomeDir(p, env) {
		return nil, fmt.Errorf("%w: home directory cannot be pinned as a chat folder", ErrBadRequest)
	}
	if isQuickChatDir(p, env) {
		return nil, fmt.Errorf("%w: Quick Chat is always pinned at the top", ErrBadRequest)
	}
	cur := m.PinnedFolders()
	next := make([]string, 0, len(cur)+1)
	for _, existing := range cur {
		if existing != p {
			next = append(next, existing)
		}
	}
	if pinned {
		next = append([]string{p}, next...)
	}
	return m.SavePinnedFolders(next)
}

// DeleteFolderChats deletes every chat belonging to cwd (or every Quick Chat when quickOnly is true).
func (m *Manager) DeleteFolderChats(cwd string, quickOnly bool) (int, error) {
	env := m.Launcher.environ()
	target := ""
	if !quickOnly {
		target = filepath.Clean(strings.TrimSpace(cwd))
		if target == "" || target == "." {
			return 0, fmt.Errorf("%w: folder path is required", ErrBadRequest)
		}
	}
	m.mu.Lock()
	var ids []string
	for id, s := range m.sessions {
		info := s.Info()
		if quickOnly {
			// A background chat goes with the chat that started it, not with the Quick Chats.
			if info.Parent == "" && (info.Quick || isQuickChatDir(info.Cwd, env)) {
				ids = append(ids, id)
			}
		} else if filepath.Clean(strings.TrimSpace(info.Cwd)) == target {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()
	deleted := 0
	for _, id := range ids {
		if err := m.Delete(id); err == nil {
			deleted++
		}
	}
	// If a deleted regular folder was pinned, unpin it too when no chats remain.
	if !quickOnly && target != "" {
		cur := m.PinnedFolders()
		if slices.Contains(cur, target) {
			_, _ = m.TogglePinFolder(target, false)
		}
	}
	return deleted, nil
}
