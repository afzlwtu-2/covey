package publicshare

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type fixture struct {
	dir, secret string
	config      *Config
	server      *Server
	folder      Share
	file        Share
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	shared := filepath.Join(dir, "shared")
	must(t, os.MkdirAll(filepath.Join(shared, "sub dir"), 0o755))
	must(t, os.WriteFile(filepath.Join(shared, "a.txt"), []byte("alpha"), 0o644))
	must(t, os.WriteFile(filepath.Join(shared, "sub dir", "b.bin"), bytes.Repeat([]byte("b"), 4096), 0o644))
	must(t, os.WriteFile(filepath.Join(shared, "page.html"), []byte("<script>alert(1)</script>"), 0o644))
	secret := filepath.Join(dir, "secret.txt")
	must(t, os.WriteFile(secret, []byte("do not serve"), 0o600))
	must(t, os.Symlink(secret, filepath.Join(shared, "escape.txt")))
	must(t, os.Symlink(dir, filepath.Join(shared, "escape-dir")))
	single := filepath.Join(dir, "single.txt")
	must(t, os.WriteFile(single, []byte("only me"), 0o644))

	config := DefaultConfig()
	folder, err := NewShare(config, shared, "", "", true, true, 0)
	must(t, err)
	config.Shares = append(config.Shares, folder)
	file, err := NewShare(config, single, "", "hunter2", true, true, 0)
	must(t, err)
	config.Shares = append(config.Shares, file)
	must(t, config.Validate())
	return &fixture{dir: dir, secret: secret, config: config, server: NewServer(config), folder: folder, file: file}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, h http.Handler, target string, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.RemoteAddr = "192.168.1.20:5000"
	for _, m := range mutate {
		m(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHTTPFolderShareListsAndServes(t *testing.T) {
	f := newFixture(t)
	h := f.server.HTTPHandler()
	base := "/s/" + f.folder.Token + "/"
	rec := get(t, h, base)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "a.txt") || !strings.Contains(rec.Body.String(), "sub dir") {
		t.Fatalf("listing: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "escape") {
		t.Fatal("symbolic links must not be listed")
	}
	rec = get(t, h, base+"a.txt")
	if rec.Code != 200 || rec.Body.String() != "alpha" {
		t.Fatalf("file: %d %q", rec.Code, rec.Body)
	}
	rec = get(t, h, base+"sub%20dir/b.bin", func(r *http.Request) { r.Header.Set("Range", "bytes=10-19") })
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 10 {
		t.Fatalf("range: %d %d", rec.Code, rec.Body.Len())
	}
	rec = get(t, h, base+"page.html")
	if rec.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("HTML must download, got %q %q", rec.Header().Get("Content-Type"), rec.Header().Get("Content-Disposition"))
	}
	if f.server.Stats()[f.folder.ID].Downloads != 2 {
		t.Fatalf("downloads: %+v", f.server.Stats())
	}
}

func TestHTTPRejectsEscapes(t *testing.T) {
	f := newFixture(t)
	h := f.server.HTTPHandler()
	base := "/s/" + f.folder.Token + "/"
	for _, p := range []string{"escape.txt", "escape-dir/secret.txt", "../secret.txt", "..%2fsecret.txt", "sub%20dir/../../secret.txt"} {
		rec := get(t, h, base+p)
		if rec.Code == 200 && strings.Contains(rec.Body.String(), "do not serve") {
			t.Fatalf("%s escaped the share", p)
		}
	}
	if rec := get(t, h, "/s/notatoken/"); rec.Code != 404 {
		t.Fatalf("unknown token: %d", rec.Code)
	}
	req := httptest.NewRequest(http.MethodPost, base+"a.txt", strings.NewReader("x"))
	req.RemoteAddr = "192.168.1.20:5000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("write: %d", rec.Code)
	}
}

func TestHTTPFileSharePasswordAndIsolation(t *testing.T) {
	f := newFixture(t)
	h := f.server.HTTPHandler()
	base := "/s/" + f.file.Token + "/"
	if rec := get(t, h, base); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing password: %d", rec.Code)
	}
	auth := func(r *http.Request) { r.SetBasicAuth("anyone", "hunter2") }
	rec := get(t, h, base, auth)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "single.txt") {
		t.Fatalf("file landing: %d %s", rec.Code, rec.Body)
	}
	if rec := get(t, h, base+"single.txt", auth); rec.Body.String() != "only me" {
		t.Fatalf("single: %q", rec.Body)
	}
	for _, sibling := range []string{"secret.txt", "shared/a.txt"} {
		if rec := get(t, h, base+sibling, auth); rec.Code != 404 {
			t.Fatalf("file share exposed %s: %d", sibling, rec.Code)
		}
	}
	for range maxFailures {
		get(t, h, base, func(r *http.Request) { r.SetBasicAuth("x", "wrong") })
	}
	if rec := get(t, h, base, auth); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("limiter: %d", rec.Code)
	}
}

func TestHTTPZipAndExpiry(t *testing.T) {
	f := newFixture(t)
	h := f.server.HTTPHandler()
	rec := get(t, h, "/s/"+f.folder.Token+"/?zip")
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	must(t, err)
	names := map[string]bool{}
	for _, file := range zr.File {
		names[file.Name] = true
	}
	if !names["a.txt"] || !names["sub dir/b.bin"] || names["escape.txt"] || len(names) != 3 {
		t.Fatalf("zip entries: %v", names)
	}
	rec = get(t, h, "/s/"+f.folder.Token+"/sub%20dir/?zip")
	zr, err = zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	must(t, err)
	if len(zr.File) != 1 || zr.File[0].Name != "b.bin" {
		t.Fatalf("subfolder zip: %v", zr.File)
	}
	f.config.Shares[0].ExpiresAt = time.Now().Add(-time.Second).UnixMilli()
	if rec := get(t, h, "/s/"+f.folder.Token+"/"); rec.Code != 404 {
		t.Fatalf("expired share served: %d", rec.Code)
	}
}

func TestPeerAdmission(t *testing.T) {
	for addr, want := range map[string]bool{
		"192.168.1.5": true, "10.0.0.1": true, "100.101.102.103": true, "127.0.0.1": true,
		"fe80::1": true, "fd7a:115c:a1e0::1": true, "8.8.8.8": false, "2001:4860::1": false,
	} {
		if got := PrivatePeer(netip.MustParseAddr(addr)); got != want {
			t.Errorf("%s: got %v", addr, got)
		}
	}
}

func TestConfigRoundTripAndValidation(t *testing.T) {
	f := newFixture(t)
	state := t.TempDir()
	must(t, Save(state, f.config))
	info, err := os.Stat(filepath.Join(state, ConfigFile))
	must(t, err)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	loaded, _, err := Load(state)
	must(t, err)
	if len(loaded.Shares) != 2 || loaded.Shares[1].Password != "hunter2" {
		t.Fatalf("loaded %+v", loaded)
	}
	dup := *loaded
	dup.Shares = append(dup.Shares, dup.Shares[0])
	if dup.Validate() == nil {
		t.Fatal("duplicate share accepted")
	}
	bad := *DefaultConfig()
	bad.FTPPort = bad.HTTPPort
	if bad.Validate() == nil {
		t.Fatal("port clash accepted")
	}
	if user := uniqueUser(loaded, "Holiday Photos 2026!"); user != "holiday-photos-2026" {
		t.Fatalf("user %q", user)
	}
}

type ftpClient struct {
	t    *testing.T
	conn net.Conn
	r    *bufio.Reader
}

func (c *ftpClient) cmd(line string) (int, string) {
	c.t.Helper()
	if line != "" {
		fmt.Fprintf(c.conn, "%s\r\n", line)
	}
	var text strings.Builder
	for {
		l, err := c.r.ReadString('\n')
		if err != nil {
			c.t.Fatalf("%s: %v", line, err)
		}
		text.WriteString(l)
		if len(l) >= 4 && l[3] == ' ' {
			code, _ := strconv.Atoi(l[:3])
			return code, text.String()
		}
	}
}

func (c *ftpClient) data(command string) (int, string) {
	c.t.Helper()
	code, text := c.cmd("EPSV")
	if code != 229 {
		c.t.Fatalf("EPSV: %s", text)
	}
	port := text[strings.Index(text, "|||")+3 : strings.LastIndex(text, "|")]
	data, err := net.Dial("tcp", "127.0.0.1:"+port)
	must(c.t, err)
	if code, text := c.cmd(command); code != 150 {
		data.Close()
		return code, text
	}
	body, _ := io.ReadAll(data)
	data.Close()
	code, _ = c.cmd("")
	return code, string(body)
}

func TestFTPReadOnlySession(t *testing.T) {
	f := newFixture(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.server.ServeFTP(ctx, ln) }()
	defer func() { cancel(); <-done }()

	conn, err := net.Dial("tcp", ln.Addr().String())
	must(t, err)
	defer conn.Close()
	c := &ftpClient{t: t, conn: conn, r: bufio.NewReader(conn)}
	if code, _ := c.cmd(""); code != 220 {
		t.Fatal("greeting")
	}
	if code, _ := c.cmd("LIST"); code != 530 {
		t.Fatal("listing before login")
	}
	c.cmd("USER " + f.file.User)
	if code, _ := c.cmd("PASS wrong"); code != 530 {
		t.Fatal("wrong password accepted")
	}
	c.cmd("USER " + f.folder.User)
	if code, text := c.cmd("PASS anything"); code != 230 {
		t.Fatalf("login: %s", text)
	}
	code, listing := c.data("LIST -la")
	if code != 226 || !strings.Contains(listing, "a.txt") || strings.Contains(listing, "escape") {
		t.Fatalf("list %d: %s", code, listing)
	}
	code, _ = c.data("RETR a.txt")
	if code != 226 {
		t.Fatal("retr")
	}
	c.cmd("REST 2")
	if code, body := c.data("RETR /a.txt"); code != 226 || body != "pha" {
		t.Fatalf("resume: %d %q", code, body)
	}
	if code, text := c.cmd("CWD sub dir"); code != 250 {
		t.Fatalf("cwd: %s", text)
	}
	if code, text := c.cmd("SIZE b.bin"); code != 213 || !strings.Contains(text, "4096") {
		t.Fatalf("size: %s", text)
	}
	for _, escape := range []string{"CWD ../../..", "CWD /escape-dir", "SIZE /escape.txt", "SIZE ../../secret.txt"} {
		code, text := c.cmd(escape)
		if strings.HasPrefix(escape, "CWD ../") {
			// Clamped to the share root.
			if code != 250 || !strings.Contains(text, "to /.") {
				t.Fatalf("%s: %s", escape, text)
			}
			continue
		}
		if code < 500 {
			t.Fatalf("%s escaped: %s", escape, text)
		}
	}
	if code, _ := c.cmd("STOR x"); code != 550 {
		t.Fatal("upload accepted")
	}
	if code, _ := c.cmd("PORT 127,0,0,1,4,1"); code != 502 {
		t.Fatal("active mode accepted")
	}
	c.cmd("QUIT")
}

func TestRunElectsOneServer(t *testing.T) {
	f := newFixture(t)
	state := t.TempDir()
	httpLn, _ := net.Listen("tcp", "127.0.0.1:0")
	ftpLn, _ := net.Listen("tcp", "127.0.0.1:0")
	f.config.HTTPPort = httpLn.Addr().(*net.TCPAddr).Port
	f.config.FTPPort = ftpLn.Addr().(*net.TCPAddr).Port
	httpLn.Close()
	ftpLn.Close()
	must(t, Save(state, f.config))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, 2)
	for range 2 {
		go func() { Run(ctx, state, nil); done <- struct{}{} }()
	}
	deadline := time.Now().Add(5 * time.Second)
	var status *Status
	for time.Now().Before(deadline) {
		if status = ReadStatus(state); status != nil && status.HTTP.Running && status.FTP.Running {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if status == nil || !status.HTTP.Running || !status.FTP.Running || !status.Fresh(time.Now()) {
		t.Fatalf("status %+v", status)
	}
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/s/%s/a.txt", f.config.HTTPPort, f.folder.Token))
	must(t, err)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "alpha" {
		t.Fatalf("live body %q", body)
	}
	// Disabling every share stops the server completely: no listener and no
	// status heartbeat until the configuration changes again.
	for i := range f.config.Shares {
		f.config.Shares[i].Disabled = true
	}
	must(t, Save(state, f.config))
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && ReadStatus(state) != nil {
		time.Sleep(100 * time.Millisecond)
	}
	if status = ReadStatus(state); status != nil {
		t.Fatalf("idle server still reports: %+v", status)
	}
	if conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", f.config.HTTPPort), time.Second); err == nil {
		conn.Close()
		t.Fatal("HTTP port still open while nothing is shared")
	}
	// The desktop helper exits at once while another server holds the lock
	// and when nothing is shared.
	idleDone := make(chan struct{})
	go func() { ServeUntilIdle(ctx, state); close(idleDone) }()
	select {
	case <-idleDone:
	case <-time.After(5 * time.Second):
		t.Fatal("ServeUntilIdle kept running")
	}
	// Sharing again wakes the idle server.
	f.config.Shares[0].Disabled = false
	must(t, Save(state, f.config))
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if status = ReadStatus(state); status != nil && status.HTTP.Running {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if status == nil || !status.HTTP.Running {
		t.Fatalf("server did not wake: %+v", status)
	}
	cancel()
	<-done
	<-done
}

func TestServeUntilIdleExitsWithoutShares(t *testing.T) {
	state := t.TempDir()
	must(t, Save(state, DefaultConfig()))
	done := make(chan struct{})
	go func() { ServeUntilIdle(context.Background(), state); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ServeUntilIdle kept running with nothing shared")
	}
	if ReadStatus(state) != nil {
		t.Fatal("no status should be written while idle")
	}
}

func TestPasswordlessFTPUserIsNotGuessable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Photos")
	must(t, os.Mkdir(path, 0o755))
	config := DefaultConfig()
	open, err := NewShare(config, path, "Photos", "", false, true, 0)
	must(t, err)
	if !strings.HasPrefix(open.User, "photos-") || len(open.User) != len("photos-")+8 || !validUser(open.User) {
		t.Fatalf("passwordless FTP user %q should carry a random suffix", open.User)
	}
	locked, err := NewShare(config, path, "Photos", "secret", false, true, 0)
	must(t, err)
	if locked.User != "photos" {
		t.Fatalf("password-protected FTP user = %q, want the readable name", locked.User)
	}
	long, err := NewShare(config, path, strings.Repeat("abcdefghij", 4), "", true, true, 0)
	must(t, err)
	if !validUser(long.User) {
		t.Fatalf("long passwordless FTP user %q is invalid", long.User)
	}
}

func TestLookupsSurviveConcurrentConfigSwap(t *testing.T) {
	f := newFixture(t)
	small := *f.config
	small.Shares = small.Shares[:1]
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 2000; i++ {
			f.server.SetConfig(&small)
			f.server.SetConfig(f.config)
		}
	}()
	for i := 0; i < 2000; i++ {
		_ = f.server.byToken(f.file.Token)
		_ = f.server.byUser(f.file.User)
	}
	<-done
}

func TestShortCodeLinks(t *testing.T) {
	f := newFixture(t)
	h := f.server.HTTPHandler()
	if !ValidCode(f.folder.Code) || f.folder.Code == f.file.Code {
		t.Fatalf("codes: %q %q", f.folder.Code, f.file.Code)
	}
	rec := get(t, h, "/"+f.folder.Code)
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/"+f.folder.Code+"/" {
		t.Fatalf("redirect: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = get(t, h, "/"+strings.ToUpper(f.folder.Code)+"/a.txt")
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/"+f.folder.Code+"/a.txt" {
		t.Fatalf("upper case: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = get(t, h, "/"+f.folder.Code+"/a.txt")
	if rec.Code != 200 || rec.Body.String() != "alpha" {
		t.Fatalf("file: %d %q", rec.Code, rec.Body)
	}
	if rec = get(t, h, "/"+f.folder.Code+"/"); !strings.Contains(rec.Body.String(), `href="/`+f.folder.Code+`/sub%20dir/"`) {
		t.Fatalf("listing links must keep the short prefix: %s", rec.Body)
	}
	// Probes that are not codes never lock a browser out.
	for i := 0; i < 20; i++ {
		get(t, h, "/apple-touch-icon.png")
	}
	if rec = get(t, h, "/"+f.folder.Code+"/a.txt"); rec.Code != 200 {
		t.Fatalf("icon probes blocked the peer: %d", rec.Code)
	}
	// Guessing well-formed codes is limited per peer.
	for i := 0; i < maxFailures; i++ {
		if rec = get(t, h, "/zzzzzz/"); rec.Code != 404 {
			t.Fatalf("unknown code: %d", rec.Code)
		}
	}
	if rec = get(t, h, "/"+f.folder.Code+"/a.txt"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("guessing must be limited: %d", rec.Code)
	}
	other := func(r *http.Request) { r.RemoteAddr = "192.168.1.21:5000" }
	if rec = get(t, h, "/"+f.folder.Code+"/a.txt", other); rec.Code != 200 {
		t.Fatalf("another peer: %d", rec.Code)
	}
}

func TestAliasNamesSharedFile(t *testing.T) {
	dir := t.TempDir()
	apk := filepath.Join(dir, "base.apk")
	must(t, os.WriteFile(apk, []byte("package"), 0o644))
	config := DefaultConfig()
	share, err := NewShare(config, apk, "DeviceBridge app", "", true, false, 0)
	must(t, err)
	share.Alias = "DeviceBridge-1.0.13.apk"
	config.Shares = append(config.Shares, share)
	must(t, config.Validate())
	h := NewServer(config).HTTPHandler()
	base := "/" + share.Code + "/"
	rec := get(t, h, base)
	if !strings.Contains(rec.Body.String(), "DeviceBridge-1.0.13.apk") || strings.Contains(rec.Body.String(), "base.apk") {
		t.Fatalf("listing must show the alias: %s", rec.Body)
	}
	if rec = get(t, h, base+"DeviceBridge-1.0.13.apk"); rec.Code != 200 || rec.Body.String() != "package" {
		t.Fatalf("alias download: %d %q", rec.Code, rec.Body)
	}
	if rec = get(t, h, base+"base.apk"); rec.Code != 404 {
		t.Fatalf("the real name stays hidden: %d", rec.Code)
	}
	bad := *config
	bad.Shares = []Share{share}
	bad.Shares[0].Alias = "../x"
	if bad.Validate() == nil {
		t.Fatal("an alias with a slash must be rejected")
	}
}
