// Chat attachments: files the owner uploads or pastes into a chat (kept in the chat's own folder), the lines that hand them to the agent, image blocks for agents whose model sees images, and the @ file search over the chat's folder.
package agentchat

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	// maxAttachment caps one uploaded file (the same as Quick Share's files).
	maxAttachment = 64 << 20
	// maxInlineImage caps an image sent inside the prompt; a larger one goes as its path,
	// which the agent opens with its own tools (Claude Code's Read scales it down).
	maxInlineImage = 3750 << 10
	// attachedPrefix starts the line that tells the agent about an attached file.
	attachedPrefix = "[Attached file: "
)

// Attachment is a file the owner attached to a message.
type Attachment struct {
	Name  string `json:"name"`
	Path  string `json:"path"` // on the agent's device
	Size  int64  `json:"size"`
	Mime  string `json:"mime,omitempty"`
	Image bool   `json:"image,omitempty"`
}

func (s *Session) attachDir() string { return filepath.Join(s.dir, "attachments") }

var unsafeName = regexp.MustCompile(`[^\p{L}\p{N}._ +()\[\]-]+`)

// attachName keeps a file name readable and safe on every filesystem.
func attachName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	name = strings.Trim(unsafeName.ReplaceAllString(name, "_"), " .")
	if name == "" || name == "_" {
		name = "file"
	}
	if r := []rune(name); len(r) > 100 {
		ext := filepath.Ext(name)
		if len([]rune(ext)) > 12 {
			ext = ""
		}
		name = string(r[:100-len([]rune(ext))]) + ext
	}
	return name
}

// fileMime names a file's type from its first bytes, then its extension (never an image:
// only an image's own bytes make it one).
func fileMime(name string, head []byte) string {
	t := http.DetectContentType(head)
	if t == "application/octet-stream" || strings.HasPrefix(t, "text/plain") {
		if byExt := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); byExt != "" && !strings.HasPrefix(byExt, "image/") {
			return byExt
		}
	}
	return t
}

// imageMime is a type the agents take as an image.
func imageMime(t string) bool {
	t, _, _ = strings.Cut(t, ";")
	switch t {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// Attach stores an uploaded file in the chat's folder under a new name; it never replaces a file.
func (m *Manager) Attach(id, name string, body io.Reader) (Attachment, error) {
	s, err := m.Get(id)
	if err != nil {
		return Attachment{}, err
	}
	dir := s.attachDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Attachment{}, err
	}
	name = attachName(name)
	var f *os.File
	var path string
	for range 8 {
		path = filepath.Join(dir, newID()[:8]+"-"+name)
		f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if !errors.Is(err, fs.ErrExist) {
			break
		}
	}
	if err != nil {
		return Attachment{}, err
	}
	n, err := io.Copy(f, io.LimitReader(body, maxAttachment+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxAttachment {
		err = fmt.Errorf("%w: attach a file up to 64 MiB", ErrBadRequest)
	}
	if err != nil {
		_ = os.Remove(path)
		return Attachment{}, err
	}
	a, err := s.attachment(path)
	if err != nil {
		_ = os.Remove(path)
	}
	return a, err
}

// attachment describes a stored attachment; path must be a regular file in the chat's folder.
func (s *Session) attachment(path string) (Attachment, error) {
	dir := s.attachDir()
	path = filepath.Clean(path)
	if rel, err := filepath.Rel(dir, path); err != nil || rel == "." || strings.Contains(rel, string(filepath.Separator)) || strings.HasPrefix(rel, "..") {
		return Attachment{}, fmt.Errorf("%w: not an attachment of this chat", ErrBadRequest)
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return Attachment{}, fmt.Errorf("%w: the attached file is gone", ErrBadRequest)
	}
	head := make([]byte, 512)
	if f, err := os.Open(path); err == nil {
		n, _ := io.ReadFull(f, head)
		head = head[:n]
		_ = f.Close()
	}
	base := filepath.Base(path)
	if _, rest, ok := strings.Cut(base, "-"); ok && rest != "" {
		base = rest
	}
	t := fileMime(base, head)
	return Attachment{Name: base, Path: path, Size: st.Size(), Mime: t, Image: imageMime(t)}, nil
}

// attachedText is the message the agent gets: the owner's text and a line per file.
func attachedText(text string, files []Attachment) string {
	if len(files) == 0 {
		return text
	}
	var b strings.Builder
	b.WriteString(text)
	if text != "" {
		b.WriteString("\n\n")
	}
	for i, f := range files {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(attachedPrefix + f.Path + "]")
	}
	return b.String()
}

// attachedImages finds the images attached in text (see attachedText) that can go inline.
func (s *Session) attachedImages(text string) []Attachment {
	var out []Attachment
	for _, line := range strings.Split(text, "\n") {
		path, ok := strings.CutPrefix(strings.TrimSpace(line), attachedPrefix)
		if !ok || !strings.HasSuffix(path, "]") {
			continue
		}
		a, err := s.attachment(strings.TrimSuffix(path, "]"))
		if err == nil && a.Image && a.Size <= maxInlineImage {
			out = append(out, a)
		}
	}
	return out
}

// imageData reads an attached image as base64.
func imageData(a Attachment) (string, bool) {
	b, err := os.ReadFile(a.Path)
	if err != nil {
		return "", false
	}
	return base64.StdEncoding.EncodeToString(b), true
}

// modelTakesImages reports whether the chat's model (or the agent's default) sees images.
func modelTakesImages(info Info) bool {
	if !info.Images {
		return false
	}
	for _, o := range info.Models {
		if o.ID == info.Model {
			return !o.NoImages
		}
	}
	return true
}

// PromptFiles sends the owner's message with attached files (paths from Attach). now stops a
// running turn so the agent reads the message next.
func (m *Manager) PromptFiles(id, text string, paths []string, now bool) error {
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	if len(paths) > 20 {
		return fmt.Errorf("%w: attach up to 20 files to a message", ErrBadRequest)
	}
	files := make([]Attachment, 0, len(paths))
	for _, p := range paths {
		a, err := s.attachment(p)
		if err != nil {
			return err
		}
		files = append(files, a)
	}
	return m.prompt(s, strings.TrimRight(text, " \n\t"), files, now, true)
}

// fileIndex caches a folder's file list for the @ search while the owner types.
type fileIndex struct {
	mu    sync.Mutex
	cache map[string]fileList
}

type fileList struct {
	at    time.Time
	paths []string // relative, directories end in "/"
	full  bool     // the walk stopped at its limit
}

const (
	fileIndexTTL   = 20 * time.Second
	fileIndexLimit = 40000
	fileIndexTime  = 2 * time.Second
)

// skippedDirs are folders the @ search never walks into (builds, caches, dependencies).
var skippedDirs = map[string]bool{
	".git": true, "node_modules": true, ".dart_tool": true, "build": true, "target": true,
	".gradle": true, "dist": true, "__pycache__": true, ".venv": true, "venv": true,
	".cache": true, ".idea": true, ".next": true, "Pods": true, ".work": true,
}

func (x *fileIndex) list(root string) fileList {
	x.mu.Lock()
	if l, ok := x.cache[root]; ok && time.Since(l.at) < fileIndexTTL {
		x.mu.Unlock()
		return l
	}
	x.mu.Unlock()
	l := fileList{at: time.Now()}
	deadline := time.Now().Add(fileIndexTime)
	stop := errors.New("stop")
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if p == root {
			return nil
		}
		name := d.Name()
		if d.IsDir() && (skippedDirs[name] || (strings.HasPrefix(name, ".") && name != ".github")) {
			return fs.SkipDir
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			rel += "/"
		}
		l.paths = append(l.paths, rel)
		if len(l.paths) >= fileIndexLimit || time.Now().After(deadline) {
			l.full = true
			return stop
		}
		return nil
	})
	x.mu.Lock()
	if x.cache == nil {
		x.cache = map[string]fileList{}
	}
	for k, v := range x.cache {
		if time.Since(v.at) > fileIndexTTL {
			delete(x.cache, k)
		}
	}
	x.cache[root] = l
	x.mu.Unlock()
	return l
}

// FileMatch is one @ suggestion.
type FileMatch struct {
	Path string `json:"path"` // relative to the chat's folder; folders end in "/"
	Dir  bool   `json:"dir,omitempty"`
}

// matchScore ranks path for query q (lower case); -1 when it does not match.
func matchScore(path, q string) int {
	lp := strings.ToLower(strings.TrimSuffix(path, "/"))
	base := lp[strings.LastIndex(lp, "/")+1:]
	depth := strings.Count(lp, "/")
	switch {
	case q == "":
		return depth * 10
	case base == q:
		return depth
	case strings.HasPrefix(base, q):
		return 100 + depth + len(base)
	case strings.Contains(base, q):
		return 300 + depth + len(base)
	case strings.HasPrefix(lp, q):
		return 500 + len(lp)
	case strings.Contains(lp, q):
		return 700 + len(lp)
	}
	// Letters in order (src/cht → src/features/chat_thread.dart).
	i := 0
	for _, r := range lp {
		if i < len(q) && byte(r) == q[i] {
			i++
		}
	}
	if i == len(q) {
		return 2000 + len(lp)
	}
	return -1
}

// Files suggests files and folders in the chat's folder for an @ mention.
func (m *Manager) Files(id, q string) ([]FileMatch, error) {
	s, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	root := s.Info().Cwd
	if root == "" {
		return nil, nil
	}
	q = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(q), "./"))
	l := m.files.list(root)
	type scored struct {
		path  string
		score int
	}
	var hits []scored
	for _, p := range l.paths {
		if q == "" && strings.Count(strings.TrimSuffix(p, "/"), "/") > 0 {
			continue
		}
		if sc := matchScore(p, q); sc >= 0 {
			hits = append(hits, scored{p, sc})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score < hits[j].score
		}
		return hits[i].path < hits[j].path
	})
	out := make([]FileMatch, 0, min(len(hits), 30))
	for _, h := range hits {
		if len(out) == 30 {
			break
		}
		out = append(out, FileMatch{Path: h.path, Dir: strings.HasSuffix(h.path, "/")})
	}
	return out, nil
}
