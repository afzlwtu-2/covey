// Finding a folder for a new chat by typing part of its name, as zoxide does: zoxide's own scores where it is installed, the folders of earlier chats, and a bounded walk of the home folder.
package agentchat

import (
	"bufio"
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// FolderHit is one folder a search found.
type FolderHit struct {
	Path   string  `json:"path"`
	Source string  `json:"source"` // zoxide, chats or home
	Git    bool    `json:"git,omitempty"`
	Score  float64 `json:"-"`
}

// folderWalk caches the walk of the home folder.
type folderWalk struct {
	mu    sync.Mutex
	home  string
	dirs  []string
	until time.Time
}

const (
	folderWalkDepth = 5
	folderWalkMax   = 30000
	folderWalkTTL   = time.Minute
)

func (w *folderWalk) list(home string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.home == home && time.Now().Before(w.until) {
		return w.dirs
	}
	var dirs []string
	deadline := time.Now().Add(2 * time.Second)
	_ = filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if path == home {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") || skippedDirs[name] {
			return fs.SkipDir
		}
		dirs = append(dirs, path)
		if len(dirs) >= folderWalkMax || time.Now().After(deadline) {
			return fs.SkipAll
		}
		if strings.Count(strings.TrimPrefix(path, home), string(filepath.Separator)) >= folderWalkDepth {
			return fs.SkipDir
		}
		return nil
	})
	w.home, w.dirs, w.until = home, dirs, time.Now().Add(folderWalkTTL)
	return dirs
}

// folderMatch reports whether path matches the query words as zoxide matches them: every word
// appears in the path in order (ignoring case), and the last one in the folder's own name.
func folderMatch(path string, words []string) bool {
	if len(words) == 0 {
		return true
	}
	p := strings.ToLower(path)
	at := 0
	for _, w := range words {
		i := strings.Index(p[at:], w)
		if i < 0 {
			return false
		}
		at += i + len(w)
	}
	last := strings.ToLower(filepath.Base(path))
	return strings.Contains(last, words[len(words)-1])
}

// zoxideFolders reads zoxide's folders with their scores, or nothing when it is not installed.
func (m *Manager) zoxideFolders(ctx context.Context) map[string]float64 {
	bin := m.Launcher.lookPath("zoxide")
	if bin == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "query", "--list", "--score")
	cmd.Env = m.Launcher.environ()
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil
	}
	scores := map[string]float64{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		score, path, ok := strings.Cut(strings.TrimSpace(sc.Text()), " ")
		if !ok {
			continue
		}
		v, err := strconv.ParseFloat(score, 64)
		path = strings.TrimSpace(path)
		if err != nil || !filepath.IsAbs(path) {
			continue
		}
		scores[path] = v
	}
	return scores
}

// chatFolders scores the folders of this device's chats: each chat counts, recent ones more.
func (m *Manager) chatFolders() map[string]float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UnixMilli()
	scores := map[string]float64{}
	for _, s := range m.sessions {
		s.mu.Lock()
		cwd, updated := s.info.Cwd, s.info.Updated
		s.mu.Unlock()
		if cwd == "" {
			continue
		}
		// zoxide's aging: a use in the last hour counts 4, day 2, week 0.5, older 0.25.
		age := time.Duration(now-updated) * time.Millisecond
		w := 0.25
		switch {
		case age < time.Hour:
			w = 4
		case age < 24*time.Hour:
			w = 2
		case age < 7*24*time.Hour:
			w = 0.5
		}
		scores[cwd] += 10 * w
	}
	return scores
}

// FindFolders lists folders matching query (words separated by spaces), the most used first.
// An empty query lists the most used folders.
func (m *Manager) FindFolders(ctx context.Context, query string, limit int) []FolderHit {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	words := strings.Fields(strings.ToLower(query))
	hits := map[string]*FolderHit{}
	add := func(path, source string, score float64) {
		if !folderMatch(path, words) {
			return
		}
		if h := hits[path]; h != nil {
			h.Score += score
			return
		}
		hits[path] = &FolderHit{Path: path, Source: source, Score: score}
	}
	for p, v := range m.zoxideFolders(ctx) {
		add(p, "zoxide", v)
	}
	for p, v := range m.chatFolders() {
		add(p, "chats", v)
	}
	if len(words) > 0 {
		if home := envValue(m.Launcher.environ(), "HOME"); home != "" {
			for _, p := range m.folders.list(home) {
				add(p, "home", 0)
			}
		}
	}
	out := make([]FolderHit, 0, len(hits))
	for _, h := range hits {
		if st, err := os.Stat(h.Path); err != nil || !st.IsDir() {
			continue
		}
		out = append(out, *h)
	}
	last := ""
	if len(words) > 0 {
		last = words[len(words)-1]
	}
	rank := func(h FolderHit) (exact int, depth int) {
		base := strings.ToLower(filepath.Base(h.Path))
		switch {
		case last != "" && base == last:
			exact = 2
		case last != "" && strings.HasPrefix(base, last):
			exact = 1
		}
		return exact, strings.Count(h.Path, string(filepath.Separator))
	}
	slices.SortFunc(out, func(a, b FolderHit) int {
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		ea, da := rank(a)
		eb, db := rank(b)
		if ea != eb {
			return eb - ea
		}
		if da != db {
			return da - db
		}
		return strings.Compare(a.Path, b.Path)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	for i := range out {
		_, err := os.Stat(filepath.Join(out[i].Path, ".git"))
		out[i].Git = err == nil
	}
	return out
}
