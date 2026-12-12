// Moves a device's shared agent rules, memories, guides and sessions into the Agent Hub folder (~/.afzl-covey), repairs each agent's rules link, and keeps a 7-day rollback.
package hubmigrate

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/cespare/xxhash/v2"
)

// RollbackDays is how long Undo stays available after a migration.
const RollbackDays = 7

// Options say whose home is migrated and where the hub lives.
type Options struct {
	Home string
	Hub  string // default Home/.afzl-covey
	Now  func() time.Time
}

func (o Options) hub() string {
	if o.Hub != "" {
		return o.Hub
	}
	return filepath.Join(o.Home, ".afzl-covey")
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// Move is one file that goes into the hub.
type Move struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Kind  string `json:"kind"` // rules, memories, guides, sessions
	Bytes int64  `json:"bytes"`
	Hash  string `json:"xxh64,omitempty"`
	// Same: the hub already holds this exact file (an earlier, interrupted run).
	Same bool `json:"same,omitempty"`
	// Symlink is set for a link inside a moved folder; it is made again in the hub as is.
	Symlink string `json:"symlink,omitempty"`
}

// Link is one place an agent reads its rules from.
type Link struct {
	Path  string `json:"path"`
	Agent string `json:"agent"`
	// Kind: symlink (points at the hub's AGENTS.md) or import (Claude Code's CLAUDE.md).
	Kind string `json:"kind"`
	// State: ok, missing, old (points at the pre-hub file), broken, custom (the owner's own
	// file; Covey leaves it), or conflict.
	State string `json:"state"`
	Now   string `json:"now,omitempty"`
	Want  string `json:"want"`
}

// Rollback is one migration that Undo can still reverse.
type Rollback struct {
	ID      string `json:"id"`
	Created int64  `json:"created"`
	Expires int64  `json:"expires"`
	Undone  bool   `json:"undone,omitempty"`
}

// Scan is what a migration would do, or has done.
type Scan struct {
	Home      string     `json:"home"`
	Hub       string     `json:"hub"`
	Migrated  bool       `json:"migrated"`
	Moves     []Move     `json:"moves"`
	Files     int        `json:"files"`
	Bytes     int64      `json:"bytes"`
	Links     []Link     `json:"links"`
	Conflicts []string   `json:"conflicts,omitempty"`
	Plaintext []string   `json:"plaintext,omitempty"`
	Rollbacks []Rollback `json:"rollbacks,omitempty"`
}

// sources are the pre-hub places, relative to home.
const (
	oldRules    = "AGENTS.md"
	oldDocs     = "AGENTSMD"
	oldSessions = "@TempAgentSessions"
)

// ScanHome lists what a migration moves and how each agent's rules link stands.
func ScanHome(o Options) (Scan, error) {
	if o.Home == "" {
		return Scan{}, errors.New("home folder unknown")
	}
	hub := o.hub()
	s := Scan{Home: o.Home, Hub: hub, Moves: []Move{}, Links: []Link{}}
	if st, err := os.Stat(filepath.Join(hub, "AGENTS.md")); err == nil && st.Mode().IsRegular() {
		s.Migrated = true
	}
	add := func(from, to, kind string) error {
		st, err := os.Lstat(from)
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(from)
			if err != nil {
				return err
			}
			if intoHub(from, target, hub) {
				return nil // a compatibility link an earlier migration left
			}
			m := Move{From: from, To: to, Kind: kind, Symlink: target}
			if cur, err := os.Readlink(to); err == nil {
				if cur == target {
					m.Same = true
				} else {
					s.Conflicts = append(s.Conflicts, to+" already exists with other content")
				}
			} else if _, err := os.Lstat(to); err == nil {
				s.Conflicts = append(s.Conflicts, to+" already exists with other content")
			}
			s.Moves = append(s.Moves, m)
			s.Files++
			return nil
		}
		if !st.Mode().IsRegular() {
			return nil // sockets and devices stay in the rollback
		}
		h, err := fileHash(from)
		if err != nil {
			return err
		}
		m := Move{From: from, To: to, Kind: kind, Bytes: st.Size(), Hash: h}
		if dst, err := os.Lstat(to); err == nil {
			if dh, err := fileHash(to); err == nil && dst.Mode().IsRegular() && dh == h {
				m.Same = true
			} else {
				s.Conflicts = append(s.Conflicts, to+" already exists with other content")
			}
		}
		s.Moves = append(s.Moves, m)
		s.Files++
		s.Bytes += m.Bytes
		return nil
	}
	if st, err := os.Lstat(filepath.Join(o.Home, oldRules)); err == nil && st.Mode().IsRegular() {
		if err := add(filepath.Join(o.Home, oldRules), filepath.Join(hub, "AGENTS.md"), "rules"); err != nil {
			return s, err
		}
	}
	docs := filepath.Join(o.Home, oldDocs)
	if st, err := os.Lstat(docs); err == nil && st.IsDir() {
		err := walkFiles(docs, func(rel string) error {
			kind, to := "guides", filepath.Join(hub, "guides", rel)
			if strings.EqualFold(rel, "MEMORIES.md") {
				kind, to = "memories", filepath.Join(hub, "memories", "MEMORIES.md")
			}
			return add(filepath.Join(docs, rel), to, kind)
		})
		if err != nil {
			return s, err
		}
	}
	sessions := filepath.Join(o.Home, oldSessions)
	if st, err := os.Lstat(sessions); err == nil && st.IsDir() {
		err := walkFiles(sessions, func(rel string) error {
			return add(filepath.Join(sessions, rel), filepath.Join(hub, "sessions", rel), "sessions")
		})
		if err != nil {
			return s, err
		}
	}
	s.Links = CheckLinks(o)
	for _, d := range []string{".config/agent-secrets", ".config/agents-secrets"} {
		if st, err := os.Stat(filepath.Join(o.Home, d)); err == nil && st.IsDir() {
			s.Plaintext = append(s.Plaintext, filepath.Join(o.Home, d))
		}
	}
	s.Rollbacks = rollbacks(hub)
	return s, nil
}

// walkFiles calls fn with each file's and symlink's path under root, relative to it; dot
// folders such as .git are moved too, symlinks are not followed.
func walkFiles(root string, fn func(rel string) error) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() || d.Type()&fs.ModeSymlink != 0 {
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			return fn(rel)
		}
		return nil
	})
}

// intoHub says whether a link at p with target points inside the hub.
func intoHub(p, target, hub string) bool {
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(p), target)
	}
	rel, err := filepath.Rel(hub, filepath.Clean(target))
	return err == nil && !strings.HasPrefix(rel, "..")
}

// removeCompat removes the compatibility links, then the folders they leave empty.
func removeCompat(paths []string) {
	var dirs []string
	for _, p := range paths {
		st, err := os.Lstat(p)
		switch {
		case err != nil:
		case st.Mode()&os.ModeSymlink != 0:
			_ = os.Remove(p)
		case st.IsDir():
			dirs = append(dirs, p)
		}
	}
	for _, d := range dirs {
		removeEmptyDirs(d)
	}
}

// removeEmptyDirs removes d and the folders under it that hold nothing else.
func removeEmptyDirs(d string) {
	entries, err := os.ReadDir(d)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			removeEmptyDirs(filepath.Join(d, e.Name()))
		}
	}
	_ = os.Remove(d) // fails, and keeps it, when anything is left
}

func fileHash(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := xxhash.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%016x", h.Sum64()), nil
}

// tilde writes p as ~/… when it is under home.
func tilde(home, p string) string {
	if rel, err := filepath.Rel(home, p); err == nil && !strings.HasPrefix(rel, "..") {
		return "~/" + filepath.ToSlash(rel)
	}
	return p
}

// rewrite points the old paths in a rules, memory or guide file at the hub.
func rewrite(text, home, hub string) string {
	h := tilde(home, hub)
	pairs := []struct{ old, new string }{
		{"~/" + oldDocs + "/MEMORIES.md", h + "/memories/MEMORIES.md"},
		{"~/" + oldDocs + "/", h + "/guides/"},
		// The folder by itself (a list of places) is the hub as a whole now.
		{"~/" + oldDocs, h},
		{"~/" + oldSessions, h + "/sessions"},
		{"~/" + oldRules, h + "/AGENTS.md"},
	}
	for _, p := range pairs {
		text = strings.ReplaceAll(text, home+"/"+strings.TrimPrefix(p.old, "~/"), p.new)
		text = strings.ReplaceAll(text, p.old, p.new)
	}
	return text
}

// manifest is a rollback's record: what moved, what each link was, and the compatibility
// links made for the old paths.
type manifest struct {
	Rollback
	Home   string      `json:"home"`
	Hub    string      `json:"hub"`
	Moves  []Move      `json:"moves"`
	Links  []savedLink `json:"links"`
	Compat []string    `json:"compat"`
	// Originals are the pre-hub folders and files, now under files/ in the rollback.
	Originals []string `json:"originals"`
}

type savedLink struct {
	Path    string `json:"path"`
	Existed bool   `json:"existed"`
	Symlink string `json:"symlink,omitempty"`
	Content []byte `json:"content,omitempty"`
}

func rollbackRoot(hub string) string { return filepath.Join(hub, ".rollback") }

func rollbacks(hub string) []Rollback {
	var out []Rollback
	entries, _ := os.ReadDir(rollbackRoot(hub))
	for _, e := range entries {
		m, err := readManifest(hub, e.Name())
		if err == nil && !m.abandoned() {
			out = append(out, m.Rollback)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out
}

// abandoned: a run that stopped before moving any original or link (an older version left
// these when a copy failed); there is nothing to undo.
func (m manifest) abandoned() bool {
	return len(m.Originals) == 0 && len(m.Links) == 0 && len(m.Compat) == 0
}

// dropAbandoned removes the records of runs that moved nothing.
func dropAbandoned(hub string) {
	entries, _ := os.ReadDir(rollbackRoot(hub))
	for _, e := range entries {
		if m, err := readManifest(hub, e.Name()); err == nil && m.abandoned() {
			_ = os.RemoveAll(filepath.Join(rollbackRoot(hub), e.Name()))
		}
	}
}

func readManifest(hub, id string) (manifest, error) {
	var m manifest
	if id == "" || strings.ContainsAny(id, `/\`) || strings.HasPrefix(id, ".") {
		return m, errors.New("invalid rollback id")
	}
	b, err := os.ReadFile(filepath.Join(rollbackRoot(hub), id, "manifest.json"))
	if err != nil {
		return m, err
	}
	err = json.Unmarshal(b, &m)
	return m, err
}

func writeManifest(m manifest) error {
	b, err := json.MarshalIndent(m, "", " ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(rollbackRoot(m.Hub), m.ID, "manifest.json"), b, 0o600)
}

func writeAtomic(path string, b []byte, mode fs.FileMode) error {
	tmp := fmt.Sprintf("%s.tmp-%d", path, os.Getpid())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// copyVerified copies from to a new file at to (never replacing one) and checks the copy's
// XXH64 against want.
func copyVerified(from, to, want string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	st, err := os.Stat(from)
	if err != nil {
		return err
	}
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp := fmt.Sprintf("%s.part-%d", to, os.Getpid())
	dst, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, st.Mode().Perm()&0o700|0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	if err == nil {
		err = dst.Sync()
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		var got string
		if got, err = fileHash(tmp); err == nil && got != want {
			err = fmt.Errorf("%s: copy does not match (xxh64 %s, want %s)", to, got, want)
		}
	}
	if err == nil {
		err = placeNoReplace(tmp, to)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Chtimes(to, st.ModTime(), st.ModTime())
	return nil
}

func newID(now time.Time) string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return now.UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(b)
}

// Apply moves the rules, memories, guides and sessions into the hub, rewrites their paths,
// points every agent's rules link at the hub and leaves the old paths as links into it.
// The originals go into a rollback that Undo reverses for RollbackDays.
func Apply(o Options) (Scan, string, error) {
	s, err := ScanHome(o)
	if err != nil {
		return s, "", err
	}
	if len(s.Conflicts) > 0 {
		return s, "", fmt.Errorf("the hub already holds other files: %s", strings.Join(s.Conflicts, "; "))
	}
	if len(s.Moves) == 0 && s.Migrated {
		// Nothing left to move: only repair links.
		_, err := RepairLinks(o)
		s.Links = CheckLinks(o)
		return s, "", err
	}
	if len(s.Moves) == 0 {
		return s, "", errors.New("nothing to move: no ~/AGENTS.md, ~/AGENTSMD or ~/@TempAgentSessions")
	}
	hub := o.hub()
	dropAbandoned(hub)
	for _, d := range []string{hub, filepath.Join(hub, "guides"), filepath.Join(hub, "memories"),
		filepath.Join(hub, "sessions"), rollbackRoot(hub)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return s, "", err
		}
	}
	_ = os.Chmod(hub, 0o700)
	now := o.now()
	m := manifest{Rollback: Rollback{ID: newID(now), Created: now.UnixMilli(),
		Expires: now.Add(RollbackDays * 24 * time.Hour).UnixMilli()}, Home: o.Home, Hub: hub, Moves: s.Moves}
	if err := os.MkdirAll(filepath.Join(rollbackRoot(hub), m.ID, "files"), 0o700); err != nil {
		return s, "", err
	}
	if err := writeManifest(m); err != nil {
		return s, "", err
	}
	// Until an original moves, a failure takes back the copies and the rollback record, so
	// no Undo is offered for a move that never happened.
	var made []string
	abandon := func(err error) (Scan, string, error) {
		for i := len(made) - 1; i >= 0; i-- {
			_ = os.Remove(made[i])
		}
		_ = os.RemoveAll(filepath.Join(rollbackRoot(hub), m.ID))
		return s, "", err
	}
	// 1. Copy and verify; nothing at the old paths changes yet.
	for _, mv := range s.Moves {
		if mv.Same {
			continue
		}
		if mv.Symlink != "" {
			if err := os.MkdirAll(filepath.Dir(mv.To), 0o700); err != nil {
				return abandon(err)
			}
			if err := os.Symlink(mv.Symlink, mv.To); err != nil {
				return abandon(err)
			}
			made = append(made, mv.To)
			continue
		}
		if err := copyVerified(mv.From, mv.To, mv.Hash); err != nil {
			return abandon(err)
		}
		made = append(made, mv.To)
	}
	// 2. Point the copied rules, memories and guides at the hub's paths.
	for _, mv := range s.Moves {
		if mv.Kind == "sessions" || mv.Symlink != "" || !strings.HasSuffix(strings.ToLower(mv.To), ".md") {
			continue
		}
		b, err := os.ReadFile(mv.To)
		if err != nil {
			return abandon(err)
		}
		if out := rewrite(string(b), o.Home, hub); out != string(b) {
			st, _ := os.Stat(mv.To)
			if err := writeAtomic(mv.To, []byte(out), st.Mode().Perm()); err != nil {
				return abandon(err)
			}
		}
	}
	// Links are judged while the old rules still exist (a copy of them is replaceable).
	pending := CheckLinks(o)
	// 3. The originals go into the rollback (a rename on the same disk).
	files := filepath.Join(rollbackRoot(hub), m.ID, "files")
	for _, name := range []string{oldRules, oldDocs, oldSessions} {
		p := filepath.Join(o.Home, name)
		if _, err := os.Lstat(p); err != nil {
			continue
		}
		if err := moveInto(p, filepath.Join(files, name)); err != nil {
			return s, m.ID, err
		}
		m.Originals = append(m.Originals, name)
		if err := writeManifest(m); err != nil {
			return s, m.ID, err
		}
	}
	// 4. Agents' rules links, each saved first for Undo.
	for _, l := range pending {
		if l.State == "ok" || l.State == "custom" || l.State == "conflict" {
			continue
		}
		m.Links = append(m.Links, saveLink(l.Path))
		if err := writeManifest(m); err != nil {
			return s, m.ID, err
		}
		if err := fixLink(o, l); err != nil {
			return s, m.ID, err
		}
	}
	// 5. The old paths keep working until the rollback ends.
	compat, err := makeCompat(o, m.Moves)
	m.Compat = compat
	if werr := writeManifest(m); err == nil {
		err = werr
	}
	if err != nil {
		return s, m.ID, err
	}
	s, err = ScanHome(o)
	return s, m.ID, err
}

// moveInto renames p to dst, copying across disks when a rename cannot.
func moveInto(p, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("%s already exists", dst)
	}
	return os.Rename(p, dst)
}

func saveLink(p string) savedLink {
	sl := savedLink{Path: p}
	st, err := os.Lstat(p)
	if err != nil {
		return sl
	}
	sl.Existed = true
	if st.Mode()&os.ModeSymlink != 0 {
		sl.Symlink, _ = os.Readlink(p)
		return sl
	}
	sl.Content, _ = os.ReadFile(p)
	return sl
}

func restoreLink(sl savedLink) error {
	_ = os.Remove(sl.Path)
	if !sl.Existed {
		return nil
	}
	if sl.Symlink != "" {
		return os.Symlink(sl.Symlink, sl.Path)
	}
	return writeAtomic(sl.Path, sl.Content, 0o644)
}

// makeCompat leaves ~/AGENTSMD as a folder of links to the moved files and
// ~/@TempAgentSessions as a link to the hub's sessions, so a path an agent still remembers
// keeps working during the rollback. ~/AGENTS.md is not kept (owner decision).
func makeCompat(o Options, moves []Move) ([]string, error) {
	var made []string
	docs := filepath.Join(o.Home, oldDocs)
	for _, mv := range moves {
		if (mv.Kind != "guides" && mv.Kind != "memories") || mv.Symlink != "" {
			continue
		}
		rel, err := filepath.Rel(docs, mv.From)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		link := filepath.Join(docs, rel)
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			return made, err
		}
		target, _ := filepath.Rel(filepath.Dir(link), mv.To)
		if err := os.Symlink(target, link); err != nil {
			return made, err
		}
		made = append(made, link)
	}
	if len(made) > 0 {
		made = append(made, docs)
	}
	sessions := filepath.Join(o.Home, oldSessions)
	if _, err := os.Lstat(sessions); errors.Is(err, fs.ErrNotExist) {
		if st, err := os.Stat(filepath.Join(o.hub(), "sessions")); err == nil && st.IsDir() {
			target, _ := filepath.Rel(o.Home, filepath.Join(o.hub(), "sessions"))
			if err := os.Symlink(target, sessions); err != nil {
				return made, err
			}
			made = append(made, sessions)
		}
	}
	return made, nil
}

// Undo reverses a migration: links as they were, the originals back in place, and the hub's
// copies kept aside in the rollback (nothing is deleted).
func Undo(o Options, id string) error {
	hub := o.hub()
	m, err := readManifest(hub, id)
	if err != nil {
		return err
	}
	if m.Undone {
		return errors.New("that migration was already undone")
	}
	if m.abandoned() {
		return os.RemoveAll(filepath.Join(rollbackRoot(hub), id))
	}
	for i := len(m.Links) - 1; i >= 0; i-- {
		if err := restoreLink(m.Links[i]); err != nil {
			return err
		}
	}
	removeCompat(m.Compat)
	files := filepath.Join(rollbackRoot(hub), id, "files")
	for _, name := range m.Originals {
		dst := filepath.Join(o.Home, name)
		if _, err := os.Lstat(dst); err == nil {
			return fmt.Errorf("%s exists again; move it aside before Undo", dst)
		}
		if err := os.Rename(filepath.Join(files, name), dst); err != nil {
			return err
		}
	}
	aside := filepath.Join(rollbackRoot(hub), id, "hub-copies")
	for _, mv := range m.Moves {
		rel, err := filepath.Rel(hub, mv.To)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		if _, err := os.Lstat(mv.To); err == nil {
			_ = os.MkdirAll(filepath.Dir(filepath.Join(aside, rel)), 0o700)
			_ = os.Rename(mv.To, filepath.Join(aside, rel))
		}
	}
	m.Undone = true
	return writeManifest(m)
}

// Cleanup ends rollbacks older than RollbackDays: their originals and the compatibility
// links for the old paths are removed. It returns the ids it ended.
func Cleanup(o Options) ([]string, error) {
	hub := o.hub()
	var ended []string
	now := o.now().UnixMilli()
	for _, r := range rollbacks(hub) {
		if r.Expires > now {
			continue
		}
		m, err := readManifest(hub, r.ID)
		if err != nil {
			continue
		}
		if !m.Undone {
			removeCompat(m.Compat)
		}
		if err := os.RemoveAll(filepath.Join(rollbackRoot(hub), r.ID)); err != nil {
			return ended, err
		}
		ended = append(ended, r.ID)
	}
	return ended, nil
}

// placeNoReplace moves tmp to to, failing rather than replacing when to exists. It uses
// renameat2(RENAME_NOREPLACE); Android forbids apps hard links, so a link is only the
// fallback for file systems without the flag.
func placeNoReplace(tmp, to string) error {
	err := unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
	if err == nil || !(errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.EOPNOTSUPP)) {
		return err
	}
	if err = os.Link(tmp, to); err == nil {
		_ = os.Remove(tmp)
	}
	return err
}
