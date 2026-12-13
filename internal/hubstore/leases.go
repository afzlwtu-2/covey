// Use leases for rotating credentials, the activity log, RAM-only file leases, the import from a plaintext secrets folder and the inbox sweep that encrypts credentials agents dropped in.
package hubstore

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (s *Store) leasesPath() string   { return filepath.Join(s.dir, "leases.json") }
func (s *Store) activityPath() string { return filepath.Join(s.dir, "activity.jsonl") }

func (s *Store) readLeases() map[string]Lease {
	out := map[string]Lease{}
	raw, err := os.ReadFile(s.leasesPath())
	if err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	now := s.now().UnixMilli()
	for k, l := range out {
		if l.Until <= now {
			delete(out, k)
		}
	}
	return out
}

func (s *Store) writeLeases(m map[string]Lease) error {
	b, _ := json.Marshal(m)
	return writeAtomic(s.leasesPath(), b)
}

// Leases lists the use leases in force.
func (s *Store) Leases() []Lease {
	s.lmu.Lock()
	defer s.lmu.Unlock()
	var out []Lease
	for _, l := range s.readLeases() {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// LeaseOf returns the lease on name, if one is in force.
func (s *Store) LeaseOf(name string) (Lease, bool) {
	s.lmu.Lock()
	defer s.lmu.Unlock()
	l, ok := s.readLeases()[name]
	return l, ok
}

// CheckUse fails when another device holds name's use lease.
func (s *Store) CheckUse(name, holder string) error {
	if l, ok := s.LeaseOf(name); ok && l.Holder != holder {
		return &InUseError{Holder: l.Holder, HolderName: l.HolderName, Until: time.UnixMilli(l.Until)}
	}
	return nil
}

// TakeLease gives holder the use lease on a rotating credential for ttl, or renews it.
func (s *Store) TakeLease(name, holder, holderName, chat string, ttl time.Duration) (Lease, error) {
	if _, err := s.Find(name); err != nil {
		return Lease{}, err
	}
	s.lmu.Lock()
	defer s.lmu.Unlock()
	m := s.readLeases()
	if l, ok := m[name]; ok && l.Holder != holder {
		return Lease{}, &InUseError{Holder: l.Holder, HolderName: l.HolderName, Until: time.UnixMilli(l.Until)}
	}
	l := Lease{Name: name, Holder: holder, HolderName: holderName, Chat: chat, Until: s.now().Add(ttl).UnixMilli()}
	m[name] = l
	return l, s.writeLeases(m)
}

// ReleaseLease ends holder's lease on name (force ends anyone's).
func (s *Store) ReleaseLease(name, holder string, force bool) error {
	s.lmu.Lock()
	defer s.lmu.Unlock()
	m := s.readLeases()
	l, ok := m[name]
	if !ok {
		return nil
	}
	if l.Holder != holder && !force {
		return &InUseError{Holder: l.Holder, HolderName: l.HolderName, Until: time.UnixMilli(l.Until)}
	}
	delete(m, name)
	return s.writeLeases(m)
}

func (s *Store) dropLease(name string) {
	s.lmu.Lock()
	defer s.lmu.Unlock()
	m := s.readLeases()
	if _, ok := m[name]; ok {
		delete(m, name)
		_ = s.writeLeases(m)
	}
}

// Activity is one line of the store's log: reads, writes, unlocks and wrong PINs.
type Activity struct {
	Time   int64  `json:"time"` // Unix ms
	Action string `json:"action"`
	Name   string `json:"name,omitempty"`
	Chat   string `json:"chat,omitempty"`
	Device string `json:"device,omitempty"` // the paired device that asked (empty: this one)
	Detail string `json:"detail,omitempty"`
}

const maxActivity = 2000

// Log appends to the activity log, keeping the last lines.
func (s *Store) Log(a Activity) {
	if !s.Exists() {
		return
	}
	if a.Time == 0 {
		a.Time = s.now().UnixMilli()
	}
	s.lmu.Lock()
	defer s.lmu.Unlock()
	b, _ := json.Marshal(a)
	f, err := os.OpenFile(s.activityPath(), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(append(b, '\n'))
	st, _ := f.Stat()
	_ = f.Close()
	if st != nil && st.Size() > 512<<10 {
		lines := s.readActivity(maxActivity)
		var buf []byte
		for _, l := range lines {
			b, _ := json.Marshal(l)
			buf = append(append(buf, b...), '\n')
		}
		_ = writeAtomic(s.activityPath(), buf)
	}
}

// Recent returns the last n log lines, newest first.
func (s *Store) Recent(n int) []Activity {
	s.lmu.Lock()
	lines := s.readActivity(n)
	s.lmu.Unlock()
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return lines
}

func (s *Store) readActivity(n int) []Activity {
	f, err := os.Open(s.activityPath())
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Activity
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var a Activity
		if json.Unmarshal(sc.Bytes(), &a) == nil {
			out = append(out, a)
		}
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

// WriteLeaseFile puts a decrypted value in a new 0700 folder under root, named
// "<expiry unix>-<random>", and returns the file's path. SweepFiles removes it once expired.
func WriteLeaseFile(root, fileName string, data []byte, ttl time.Duration) (string, time.Time, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", time.Time{}, err
	}
	_ = os.Chmod(root, 0o700)
	until := time.Now().Add(ttl)
	dir := filepath.Join(root, strconv.FormatInt(until.Unix(), 10)+"-"+hex.EncodeToString(randBytes(6)))
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", time.Time{}, err
	}
	name := filepath.Base(filepath.Clean("/" + fileName))
	if name == "/" || name == "." || name == "" {
		name = "secret"
	}
	p := filepath.Join(dir, name)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", time.Time{}, err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", time.Time{}, err
	}
	return p, until, nil
}

// SweepFiles removes file leases under root that expired (all of them when all is set, as at
// start), and reports how many folders it removed.
func SweepFiles(root string, all bool) int {
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	now := time.Now().Unix()
	n := 0
	for _, e := range entries {
		exp, _, ok := strings.Cut(e.Name(), "-")
		t, err := strconv.ParseInt(exp, 10, 64)
		if !all && ok && err == nil && t > now {
			continue
		}
		if os.RemoveAll(filepath.Join(root, e.Name())) == nil {
			n++
		}
	}
	return n
}

// ReleaseFile removes one file lease early. path must be a lease under root.
func ReleaseFile(root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return errors.New("not a credential file lease")
	}
	dir, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
	return os.RemoveAll(filepath.Join(root, dir))
}

// ImportResult reports an import.
type ImportResult struct {
	Added   []string `json:"added"`
	Skipped []string `json:"skipped"` // already in the store, too big, backups
	// Removed and Kept are filled by RemoveImported: plain files deleted after their stored
	// value matched, and plain files left (different value, outside the folder, not stored).
	Removed []string `json:"removed,omitempty"`
	Kept    []string `json:"kept,omitempty"`
}

// Guess fills an entry's kind, host, user and port from a credential file's relative path.
func Guess(rel string) Entry {
	name := filepath.Base(rel)
	low := strings.ToLower(name)
	e := Entry{Name: rel, FileName: name}
	switch {
	case strings.Contains(strings.ToLower(rel), "ssh"):
		e.Kind = KindSSH
		if u, h, ok := strings.Cut(name, "@"); ok {
			e.User, e.Host = u, h
			if hh, p, ok := strings.Cut(h, "_"); ok {
				e.Host, e.Port = hh, p
			}
		}
	case strings.HasSuffix(low, ".env") || strings.Contains(low, ".env.") || low == "env":
		e.Kind = KindEnv
	case strings.HasSuffix(low, ".jks") || strings.HasSuffix(low, ".p12") || strings.HasSuffix(low, ".keystore") || strings.HasSuffix(low, ".pem") || strings.HasSuffix(low, ".properties"):
		e.Kind = KindKeystore
	case strings.Contains(low, "token"):
		e.Kind = KindToken
	case strings.Contains(low, "password") || strings.Contains(low, "passwd"):
		e.Kind = KindPassword
	case strings.Contains(low, "key"):
		e.Kind = KindKey
	case strings.HasSuffix(low, ".md") || strings.HasSuffix(low, ".txt"):
		e.Kind = KindNote
	default:
		e.Kind = KindFile
	}
	return e
}

// Import copies every credential file under src into the store (symlinked folders followed,
// three levels deep), keeping the originals. Names are the paths relative to src. It needs
// no PIN.
func (s *Store) Import(src string) (ImportResult, error) {
	res := ImportResult{Added: []string{}, Skipped: []string{}}
	have := map[string]bool{}
	list, err := s.List()
	if err != nil {
		return res, err
	}
	for _, e := range list {
		have[e.Name] = true
	}
	var walk func(d, rel string, level int) error
	walk = func(d, rel string, level int) error {
		entries, err := os.ReadDir(d)
		if err != nil {
			return err
		}
		for _, e := range entries {
			p := filepath.Join(d, e.Name())
			r := filepath.ToSlash(filepath.Join(rel, e.Name()))
			st, err := os.Stat(p)
			if err != nil {
				continue
			}
			if st.IsDir() {
				if level < 3 {
					_ = walk(p, r, level+1)
				}
				continue
			}
			if !st.Mode().IsRegular() || strings.EqualFold(e.Name(), "README.md") {
				continue
			}
			if strings.Contains(strings.ToLower(e.Name()), ".bak") || !ValidName(r) || st.Size() > MaxValue {
				res.Skipped = append(res.Skipped, r)
				continue
			}
			if have[r] {
				res.Skipped = append(res.Skipped, r)
				continue
			}
			data, err := os.ReadFile(p)
			if err != nil {
				res.Skipped = append(res.Skipped, r)
				continue
			}
			ent := Guess(r)
			ent.Source = p
			if _, err := s.Put(ent, data); err != nil {
				return err
			}
			have[r] = true
			res.Added = append(res.Added, r)
		}
		return nil
	}
	if err := walk(src, "", 0); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return res, err
	}
	if len(res.Added) > 0 {
		s.Log(Activity{Action: "import", Detail: strconv.Itoa(len(res.Added)) + " from " + src})
	}
	return res, nil
}

// RemoveImported deletes each plain file under src whose value the store holds byte for byte
// under the same name, then the folders left empty. A file whose real path is outside src
// (a symlinked project folder other tools read) stays, as do backups and files the store
// does not hold. It needs the store unlocked to compare values.
func (s *Store) RemoveImported(src string, res *ImportResult) error {
	s.mu.Lock()
	locked := s.priv == nil
	s.mu.Unlock()
	if locked {
		return ErrLocked
	}
	real, err := filepath.EvalSymlinks(src)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	var dirs []string
	var walk func(d, rel string, level int)
	walk = func(d, rel string, level int) {
		entries, err := os.ReadDir(d)
		if err != nil {
			return
		}
		for _, e := range entries {
			p := filepath.Join(d, e.Name())
			r := filepath.ToSlash(filepath.Join(rel, e.Name()))
			st, err := os.Stat(p)
			if err != nil {
				continue
			}
			resolved, err := filepath.EvalSymlinks(p)
			inside := err == nil && strings.HasPrefix(resolved, real+string(filepath.Separator))
			if st.IsDir() {
				if !inside {
					res.Kept = append(res.Kept, r+"/")
					continue
				}
				if level < 3 {
					walk(p, r, level+1)
					dirs = append(dirs, p)
				}
				continue
			}
			if strings.EqualFold(e.Name(), "README.md") {
				continue
			}
			if !inside || !st.Mode().IsRegular() {
				res.Kept = append(res.Kept, r)
				continue
			}
			_, v, err := s.Value(r)
			data, rerr := os.ReadFile(p)
			if err != nil || rerr != nil || !bytes.Equal(v, data) {
				res.Kept = append(res.Kept, r)
				continue
			}
			if err := os.Remove(p); err != nil {
				res.Kept = append(res.Kept, r)
				continue
			}
			res.Removed = append(res.Removed, r)
		}
	}
	walk(src, "", 0)
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i]) // only when empty
	}
	if left, _ := os.ReadDir(src); len(left) == 1 && strings.EqualFold(left[0].Name(), "README.md") {
		_ = os.Remove(filepath.Join(src, left[0].Name()))
	}
	_ = os.Remove(src)
	if len(res.Removed) > 0 {
		s.Log(Activity{Action: "import", Detail: strconv.Itoa(len(res.Removed)) + " plain files deleted from " + src})
	}
	return nil
}

// InboxDir is where an agent may drop a new credential as a plain file; SweepInbox encrypts it.
func (s *Store) InboxDir() string { return filepath.Join(s.dir, "inbox") }

// SweepInbox encrypts every file in the inbox into the store (replacing an entry of the same
// name) and removes the plaintext. It needs no PIN.
func (s *Store) SweepInbox() ([]string, error) {
	entries, err := os.ReadDir(s.InboxDir())
	if err != nil || !s.Exists() {
		return nil, nil
	}
	var done []string
	for _, e := range entries {
		p := filepath.Join(s.InboxDir(), e.Name())
		if !e.Type().IsRegular() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil || len(data) > MaxValue {
			continue
		}
		name := strings.ReplaceAll(e.Name(), "__", "/") // "service__token" files into "service/token"
		if !ValidName(name) {
			continue
		}
		ent := Guess(name)
		if old, err := s.Find(name); err == nil {
			ent = old
		}
		ent.Source = "inbox"
		if _, err := s.Put(ent, data); err != nil {
			return done, err
		}
		_ = os.Remove(p)
		done = append(done, name)
	}
	if len(done) > 0 {
		s.Log(Activity{Action: "inbox", Detail: strings.Join(done, ", ")})
	}
	return done, nil
}
