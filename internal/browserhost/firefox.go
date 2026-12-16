// Firefox sign-ins for agents: Firefox has no CDP, so Covey reads its profile's cookies (cookies.sqlite, plain values), loads them into a Chromium with its own profile, and writes cookies the agent's session refreshed (tokens) back into Firefox while Firefox is closed, merging both sides against the last synced state.
package browserhost

import (
	"context"
	gwsocket "covey/internal/netgw/socket"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/coder/websocket"
	_ "github.com/mattn/go-sqlite3"
)

// FirefoxProfile is one profile of profiles.ini.
type FirefoxProfile struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Default bool   `json:"default"`
}

// firefoxRoots are where Firefox keeps profiles.ini (XDG first, as recent Firefox does).
func firefoxRoots() []string {
	home, _ := os.UserHomeDir()
	return []string{filepath.Join(home, ".config", "mozilla", "firefox"), filepath.Join(home, ".mozilla", "firefox")}
}

// FirefoxProfiles lists Firefox's profiles, the one Firefox starts with first.
func FirefoxProfiles() []FirefoxProfile {
	var out []FirefoxProfile
	for _, root := range firefoxRoots() {
		sections := readINI(filepath.Join(root, "profiles.ini"))
		def := ""
		for name, kv := range readINI(filepath.Join(root, "installs.ini")) {
			if kv["Default"] != "" && name != "" {
				def = kv["Default"]
			}
		}
		for name, kv := range sections {
			if strings.HasPrefix(name, "Install") && kv["Default"] != "" && def == "" {
				def = kv["Default"]
			}
		}
		var list []FirefoxProfile
		for name, kv := range sections {
			if !strings.HasPrefix(name, "Profile") || kv["Path"] == "" {
				continue
			}
			p := kv["Path"]
			if kv["IsRelative"] != "0" {
				p = filepath.Join(root, p)
			}
			if _, err := os.Stat(filepath.Join(p, "cookies.sqlite")); err != nil {
				continue
			}
			isDef := kv["Path"] == def || (def == "" && kv["Default"] == "1")
			list = append(list, FirefoxProfile{Name: kv["Name"], Path: p, Default: isDef})
		}
		for _, x := range list {
			if x.Default {
				out = append(out, x)
			}
		}
		for _, x := range list {
			if !x.Default {
				out = append(out, x)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return out
}

func readINI(path string) map[string]map[string]string {
	out := map[string]map[string]string{}
	b, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	cur := ""
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]"):
			cur = line[1 : len(line)-1]
			out[cur] = map[string]string{}
		case cur != "":
			if k, v, ok := strings.Cut(line, "="); ok {
				out[cur][k] = v
			}
		}
	}
	return out
}

// Cookie is one cookie as both browsers see it.
type Cookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"` // Firefox host: ".example.com" for a domain cookie
	Path     string  `json:"path"`
	Expires  float64 `json:"expires"` // Unix seconds; -1 for a session cookie
	Secure   bool    `json:"secure"`
	HTTPOnly bool    `json:"httpOnly"`
	SameSite string  `json:"sameSite,omitempty"` // Strict, Lax, None
}

func (c Cookie) key() string { return c.Name + "\x00" + c.Domain + "\x00" + c.Path }

func valueHash(c Cookie) string {
	s := sha256.Sum256([]byte(c.Value))
	return hex.EncodeToString(s[:8])
}

// firefoxMS reports whether the profile stores expiry in milliseconds (Firefox 137+).
func firefoxMS(db *sql.DB) bool {
	var mx sql.NullInt64
	_ = db.QueryRow(`SELECT max(expiry) FROM moz_cookies`).Scan(&mx)
	return mx.Valid && mx.Int64 > 100_000_000_000
}

// readFirefoxCookies copies cookies.sqlite (and its WAL) and reads the live cookies of the
// default container.
func readFirefoxCookies(profile string) ([]Cookie, error) {
	tmp, err := os.MkdirTemp("", "covey-ffcookies-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	for _, suffix := range []string{"", "-wal"} {
		if err := copyFile(filepath.Join(profile, "cookies.sqlite"+suffix), filepath.Join(tmp, "cookies.sqlite"+suffix)); err != nil && suffix == "" {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(tmp, "cookies.sqlite")+"?mode=ro")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	ms := firefoxMS(db)
	rows, err := db.Query(`SELECT name, value, host, path, expiry, isSecure, isHttpOnly, sameSite FROM moz_cookies WHERE originAttributes = ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := float64(time.Now().Unix())
	var out []Cookie
	for rows.Next() {
		var c Cookie
		var exp int64
		var secure, httpOnly, sameSite int
		if err := rows.Scan(&c.Name, &c.Value, &c.Domain, &c.Path, &exp, &secure, &httpOnly, &sameSite); err != nil {
			return nil, err
		}
		c.Expires = float64(exp)
		if ms {
			c.Expires /= 1000
		}
		if c.Expires < now {
			continue
		}
		c.Secure, c.HTTPOnly = secure == 1, httpOnly == 1
		switch sameSite {
		case 1:
			c.SameSite = "Lax"
		case 2:
			c.SameSite = "Strict"
		default:
			if c.Secure {
				c.SameSite = "None"
			}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// FirefoxRunning reports whether Firefox has the profile open (its .parentlock is locked) or
// any Firefox runs; writing cookies then would be lost or clash.
func FirefoxRunning(profile string) bool {
	if f, err := os.OpenFile(filepath.Join(profile, ".parentlock"), os.O_RDWR, 0); err == nil {
		lk := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: 0}
		err := syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &lk)
		_ = f.Close()
		if err == nil && lk.Type != syscall.F_UNLCK {
			return true
		}
	}
	return firefoxProcess()
}

// firefoxProcess reports any running Firefox (a variable for tests).
var firefoxProcess = func() bool {
	procs, _ := filepath.Glob("/proc/[0-9]*/comm")
	for _, p := range procs {
		b, _ := os.ReadFile(p)
		switch strings.TrimSpace(string(b)) {
		case "firefox", "firefox-bin", "firefox-esr":
			return true
		}
	}
	return false
}

// --- the Chromium side, over the browser's DevTools socket ---

func browserCall(ctx context.Context, addr, method string, params, out any) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/json/version", nil)
	res, err := gwsocket.HTTPClient(0).Do(req)
	if err != nil {
		return err
	}
	var v struct {
		WS string `json:"webSocketDebuggerUrl"`
	}
	err = json.NewDecoder(res.Body).Decode(&v)
	_ = res.Body.Close()
	if err != nil || v.WS == "" {
		return errors.New("the browser has no DevTools socket")
	}
	conn, _, err := websocket.Dial(ctx, v.WS, &websocket.DialOptions{HTTPClient: gwsocket.HTTPClient(0)})
	if err != nil {
		return err
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	conn.SetReadLimit(64 << 20)
	msg, _ := json.Marshal(map[string]any{"id": 1, "method": method, "params": params})
	if err := conn.Write(ctx, websocket.MessageText, msg); err != nil {
		return err
	}
	for {
		_, b, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var r struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(b, &r) != nil || r.ID != 1 {
			continue
		}
		if r.Error != nil {
			return errors.New(r.Error.Message)
		}
		if out != nil {
			return json.Unmarshal(r.Result, out)
		}
		return nil
	}
}

// cdpCookie is a cookie for Storage.setCookies: a host-only cookie goes by URL, so it stays
// host-only.
func cdpCookie(c Cookie) map[string]any {
	m := map[string]any{"name": c.Name, "value": c.Value, "path": c.Path, "secure": c.Secure, "httpOnly": c.HTTPOnly}
	if strings.HasPrefix(c.Domain, ".") {
		m["domain"] = c.Domain
	} else {
		scheme := "http"
		if c.Secure {
			scheme = "https"
		}
		m["url"] = scheme + "://" + c.Domain + c.Path
	}
	if c.Expires > 0 {
		m["expires"] = c.Expires
	}
	if c.SameSite != "" {
		m["sameSite"] = c.SameSite
	}
	return m
}

func chromiumCookies(ctx context.Context, addr string) ([]Cookie, error) {
	var r struct {
		Cookies []struct {
			Cookie
			Session bool `json:"session"`
		} `json:"cookies"`
	}
	if err := browserCall(ctx, addr, "Storage.getCookies", map[string]any{}, &r); err != nil {
		return nil, err
	}
	out := make([]Cookie, 0, len(r.Cookies))
	for _, c := range r.Cookies {
		if c.Session {
			c.Expires = -1
		}
		out = append(out, c.Cookie)
	}
	return out, nil
}

// --- sync state ---

// firefoxSync is what the last sync left on both sides: the value hash of every cookie.
type firefoxSync struct {
	Profile string            `json:"profile"`
	Base    map[string]string `json:"base"`
	Pending int               `json:"pending,omitempty"` // refreshed in Chromium, not yet in Firefox
}

func firefoxDir(state string) string { return filepath.Join(state, "browser-firefox") }

func loadSync(state, profile string) firefoxSync {
	var s firefoxSync
	if b, err := os.ReadFile(filepath.Join(firefoxDir(state), "sync.json")); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	if s.Profile != profile || s.Base == nil {
		s = firefoxSync{Profile: profile, Base: map[string]string{}}
	}
	return s
}

func saveSync(state string, s firefoxSync) error {
	b, _ := json.Marshal(s)
	p := filepath.Join(firefoxDir(state), "sync.json")
	if err := os.WriteFile(p+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

// loadFirefoxCookies puts Firefox's cookies into Covey's Chromium at addr: those Chromium lacks
// and those Firefox changed since the last sync (Firefox wins). A cookie only Chromium changed
// stays, waiting for the write-back. Cookies Chromium refuses are skipped, not fatal.
func loadFirefoxCookies(ctx context.Context, state, addr, profile string) (int, error) {
	ff, err := readFirefoxCookies(profile)
	if err != nil {
		return 0, err
	}
	have, err := chromiumCookies(ctx, addr)
	if err != nil {
		return 0, err
	}
	in := make(map[string]string, len(have))
	for _, c := range have {
		in[c.key()] = valueHash(c)
	}
	s := loadSync(state, profile)
	var set []Cookie
	for _, c := range ff {
		k, h := c.key(), valueHash(c)
		cur, ok := in[k]
		switch {
		case ok && cur == h:
		case ok && s.Base[k] == cur:
			set = append(set, c) // Firefox changed it; Chromium did not
		case ok && s.Base[k] == h:
			continue // Chromium refreshed it: keep for the write-back
		default:
			set = append(set, c) // missing here, or both changed: Firefox wins
		}
		s.Base[k] = h
	}
	n := 0
	for i := 0; i < len(set); i += 200 {
		batch := set[i:min(i+200, len(set))]
		if setCookies(ctx, addr, batch) == nil {
			n += len(batch)
			continue
		}
		for _, c := range batch { // one bad cookie fails the batch: find it
			if setCookies(ctx, addr, []Cookie{c}) == nil {
				n++
			} else {
				delete(s.Base, c.key())
			}
		}
	}
	return n, saveSync(state, s)
}

func setCookies(ctx context.Context, addr string, cs []Cookie) error {
	list := make([]any, len(cs))
	for i, c := range cs {
		list[i] = cdpCookie(c)
	}
	return browserCall(ctx, addr, "Storage.setCookies", map[string]any{"cookies": list}, nil)
}

// SyncResult says what a write-back did.
type SyncResult struct {
	Profile string `json:"profile"`
	Written int    `json:"written"`
	Pending int    `json:"pending"`
	Note    string `json:"note,omitempty"`
}

// String says what a sync did, for agents and the CLI.
func (r SyncResult) String() string {
	switch {
	case r.Pending > 0:
		return fmt.Sprintf("%d refreshed cookie(s) wait in Covey's browser until Firefox (%s) is closed. %s", r.Pending, r.Profile, r.Note)
	case r.Written > 0:
		return fmt.Sprintf("%d refreshed cookie(s) written back to Firefox (%s).", r.Written, r.Profile)
	default:
		return "Firefox (" + r.Profile + ") already has every cookie of this session."
	}
}

// SyncFirefox writes cookies the agent's Chromium session changed (refreshed tokens, new
// sign-ins) back into the Firefox profile it came from. While Firefox runs it only counts them;
// they stay in Covey's browser and are written on a later sync.
func SyncFirefox(ctx context.Context, state string) (SyncResult, error) {
	dir := firefoxDir(state)
	src, err := readSource(dir)
	if err != nil || src.Browser != "firefox" {
		return SyncResult{Note: "no Firefox session"}, nil
	}
	addr, ok := running(ctx, dir)
	if !ok {
		return SyncResult{Profile: src.Data, Note: "Covey's browser for Firefox is not running"}, nil
	}
	return syncFirefox(ctx, state, addr, src.Data)
}

func syncFirefox(ctx context.Context, state, addr, profile string) (SyncResult, error) {
	res := SyncResult{Profile: profile}
	cr, err := chromiumCookies(ctx, addr)
	if err != nil {
		return res, err
	}
	ff, err := readFirefoxCookies(profile)
	if err != nil {
		return res, err
	}
	s := loadSync(state, profile)
	ffHash := map[string]string{}
	for _, c := range ff {
		ffHash[c.key()] = valueHash(c)
	}
	var changed []Cookie
	for _, c := range cr {
		if c.Expires < 0 {
			continue // session cookies end with the session, in Firefox too
		}
		k, h := c.key(), valueHash(c)
		base, known := s.Base[k]
		if known && h == base {
			continue
		}
		if known && ffHash[k] != base {
			continue // Firefox changed it as well: the owner's browser wins
		}
		if !known && ffHash[k] == h {
			s.Base[k] = h
			continue
		}
		changed = append(changed, c)
	}
	if len(changed) == 0 {
		s.Pending = 0
		return res, saveSync(state, s)
	}
	if FirefoxRunning(profile) {
		s.Pending = len(changed)
		res.Pending = len(changed)
		res.Note = "Firefox is open: the refreshed cookies stay in Covey's browser and are written back once Firefox is closed (browser action=cookies_sync, or the next start)"
		return res, saveSync(state, s)
	}
	if err := writeFirefoxCookies(state, profile, changed); err != nil {
		return res, err
	}
	for _, c := range changed {
		s.Base[c.key()] = valueHash(c)
	}
	s.Pending = 0
	res.Written = len(changed)
	return res, saveSync(state, s)
}

// writeFirefoxCookies updates or inserts cookies in a closed Firefox profile, after copying
// cookies.sqlite to Covey's state (0600) as a backup.
func writeFirefoxCookies(state, profile string, list []Cookie) error {
	db := filepath.Join(profile, "cookies.sqlite")
	backup := filepath.Join(firefoxDir(state), "cookies.sqlite.bak")
	if err := copyFile(db, backup); err != nil {
		return err
	}
	conn, err := sql.Open("sqlite3", "file:"+db+"?_busy_timeout=5000")
	if err != nil {
		return err
	}
	defer conn.Close()
	ms := firefoxMS(conn)
	hasUpdate := false
	if rows, err := conn.Query(`SELECT name FROM pragma_table_info('moz_cookies')`); err == nil {
		for rows.Next() {
			var n string
			_ = rows.Scan(&n)
			hasUpdate = hasUpdate || n == "updateTime"
		}
		_ = rows.Close()
	}
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	nowUS := time.Now().UnixMicro()
	for _, c := range list {
		exp := int64(c.Expires)
		if ms {
			exp = int64(math.Round(c.Expires * 1000))
		}
		sameSite := 0
		switch c.SameSite {
		case "Lax":
			sameSite = 1
		case "Strict":
			sameSite = 2
		}
		r, err := tx.Exec(`UPDATE moz_cookies SET value=?, expiry=?, lastAccessed=?, isSecure=?, isHttpOnly=?, sameSite=? WHERE name=? AND host=? AND path=? AND originAttributes=''`,
			c.Value, exp, nowUS, b2i(c.Secure), b2i(c.HTTPOnly), sameSite, c.Name, c.Domain, c.Path)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n > 0 {
			if hasUpdate {
				_, _ = tx.Exec(`UPDATE moz_cookies SET updateTime=? WHERE name=? AND host=? AND path=? AND originAttributes=''`, nowUS, c.Name, c.Domain, c.Path)
			}
			continue
		}
		scheme := 1
		if c.Secure {
			scheme = 2
		}
		if _, err := tx.Exec(`INSERT INTO moz_cookies (originAttributes, name, value, host, path, expiry, lastAccessed, creationTime, isSecure, isHttpOnly, sameSite, schemeMap) VALUES ('', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			c.Name, c.Value, c.Domain, c.Path, exp, nowUS, nowUS, b2i(c.Secure), b2i(c.HTTPOnly), sameSite, scheme); err != nil {
			return err
		}
		if hasUpdate {
			_, _ = tx.Exec(`UPDATE moz_cookies SET updateTime=? WHERE name=? AND host=? AND path=? AND originAttributes=''`, nowUS, c.Name, c.Domain, c.Path)
		}
	}
	return tx.Commit()
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// --- the source a dir's browser was started from ---

func writeSource(dir string, src AccountsSource) error {
	b, _ := json.Marshal(src)
	return os.WriteFile(filepath.Join(dir, "source.json"), b, 0o600)
}

func readSource(dir string) (AccountsSource, error) {
	var s AccountsSource
	b, err := os.ReadFile(filepath.Join(dir, "source.json"))
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

// firefoxSources are Firefox profiles Covey can bring into Chromium.
func firefoxSources() []AccountsSource {
	bin, err := Find()
	if err != nil {
		return nil
	}
	var out []AccountsSource
	for _, p := range FirefoxProfiles() {
		out = append(out, AccountsSource{Browser: "firefox", Bin: bin, Data: p.Path, Profile: filepath.Base(p.Path), Name: p.Name, Cookies: true})
	}
	return out
}

func usedAt(path string) int64 {
	if st, err := os.Stat(path); err == nil {
		return st.ModTime().UnixNano()
	}
	return 0
}
