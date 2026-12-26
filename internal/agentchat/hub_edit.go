// Edits to the Agent Hub's Markdown (shared rules, memories, guides such as the installed-tools log, session notes) from the app or the Covey MCP: writes stay inside the hub, keep a backup of the old text and replace the file atomically.
package agentchat

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// hubMaxFile caps a hub Markdown file written through Covey; hubRulesMaxBytes caps the
// shared AGENTS.md so future agents keep it concise and put details in guides/.
const (
	hubMaxFile       = 1 << 20
	hubRulesMaxBytes = 8 << 10
)

// HubWriteRequest replaces a hub file's text, or appends to it.
type HubWriteRequest struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Append  bool   `json:"append,omitempty"`
	// Create allows a new Markdown file in the hub folder (a new guide or session note).
	Create bool `json:"create,omitempty"`
}

// hubTarget resolves path to a Markdown file inside the hub's rules, docs or sessions; the
// file need not exist when create is set (its folder must, inside the hub).
func (m *Manager) hubTarget(path string, create bool) (string, error) {
	h := m.hubPlaces()
	path = strings.TrimSpace(path)
	if strings.HasPrefix(path, "~/") {
		path = filepath.Join(h.home, path[2:])
	}
	if path == "" || !filepath.IsAbs(path) || !isMarkdown(path) {
		return "", fmt.Errorf("%w: give the absolute path of a Markdown file in the Agent Hub", ErrBadRequest)
	}
	path = filepath.Clean(path)
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		if !create || !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		dir, derr := filepath.EvalSymlinks(filepath.Dir(path))
		if derr != nil {
			return "", derr
		}
		real = filepath.Join(dir, filepath.Base(path))
	}
	for _, root := range []string{h.rules, h.docs, h.sessions} {
		if root == "" {
			continue
		}
		r, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		if real == r || strings.HasPrefix(real, r+string(filepath.Separator)) {
			rel, _ := filepath.Rel(r, real)
			for _, part := range strings.Split(rel, string(filepath.Separator)) {
				if strings.HasPrefix(part, ".") && part != "." {
					return "", fmt.Errorf("%w: hidden folders in the hub are not edited here", ErrBadRequest)
				}
			}
			return real, nil
		}
	}
	return "", fmt.Errorf("%w: not a file in the Agent Hub", ErrBadRequest)
}

// HubWrite writes a hub Markdown file, keeping the old text under the hub's .rollback folder.
func (m *Manager) HubWrite(req HubWriteRequest) (HubFile, error) {
	path, err := m.hubTarget(req.Path, req.Create)
	if err != nil {
		return HubFile{}, err
	}
	old, rerr := os.ReadFile(path)
	if rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return HubFile{}, rerr
	}
	text := req.Content
	if req.Append {
		text = string(old)
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += req.Content
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if len(text) > hubMaxFile {
		return HubFile{}, fmt.Errorf("%w: the file would be over 1 MiB", ErrBadRequest)
	}
	if m.isHubRulesPath(path) && len(text) > hubRulesMaxBytes {
		return HubFile{}, fmt.Errorf("%w: shared AGENTS.md would be %d bytes (limit %d): keep AGENTS.md to concise policy and move detailed procedures or agent-specific rules into guides/<topic>.md", ErrBadRequest, len(text), hubRulesMaxBytes)
	}
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
		if text == string(old) {
			f, _ := hubFile(path)
			return f, nil
		}
		backup := filepath.Join(m.hubPlaces().home, ".afzl-covey", ".rollback",
			"hub-edit-"+time.Now().UTC().Format("20060102T150405.000Z"), strings.TrimPrefix(path, string(filepath.Separator)))
		if err := os.MkdirAll(filepath.Dir(backup), 0o700); err != nil {
			return HubFile{}, err
		}
		if err := os.WriteFile(backup, old, 0o600); err != nil {
			return HubFile{}, err
		}
	} else if !req.Create {
		return HubFile{}, fmt.Errorf("%w: no such hub file (set create for a new one)", ErrBadRequest)
	}
	tmp := path + ".covey-edit"
	if err := os.WriteFile(tmp, []byte(text), mode); err != nil {
		return HubFile{}, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return HubFile{}, err
	}
	f, _ := hubFile(path)
	m.kickServerSync()
	return f, nil
}

// isHubRulesPath reports whether path is the Agent Hub's shared AGENTS.md rules file.
func (m *Manager) isHubRulesPath(path string) bool {
	rulesRoot := m.hubPlaces().rules
	if rulesRoot == "" {
		return false
	}
	r, err := filepath.EvalSymlinks(rulesRoot)
	if err != nil {
		r = filepath.Clean(rulesRoot)
	}
	return filepath.Clean(path) == r
}

func (m *Manager) hubEditRoutes(mux interface {
	HandleFunc(string, func(http.ResponseWriter, *http.Request))
}) {
	// Peers reach this only with the Agent Hub's manage grant (internal/server/chat.go).
	mux.HandleFunc("POST "+Prefix+"/hub/file", func(w http.ResponseWriter, r *http.Request) {
		var req HubWriteRequest
		if !decode(w, r, &req) {
			return
		}
		f, err := m.HubWrite(req)
		reply(w, f, err)
	})
}
