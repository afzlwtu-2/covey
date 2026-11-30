package publicshare

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ftpIdle        = 5 * time.Minute
	ftpDataTimeout = 30 * time.Second
	ftpMaxSessions = 32
	ftpLineLimit   = 4096
)

// ServeFTP runs a read-only, passive-only FTP service. Each share is a login:
// its user name selects the share and its password, if any, authorizes it.
func (s *Server) ServeFTP(ctx context.Context, ln net.Listener) error {
	slots := make(chan struct{}, ftpMaxSessions)
	var wg sync.WaitGroup
	defer wg.Wait()
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		if !s.admit(remoteAddr(conn.RemoteAddr())) {
			conn.Close()
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			fmt.Fprint(conn, "421 Too many connections, try again later.\r\n")
			conn.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			session := &ftpSession{server: s, conn: conn, ctx: ctx, cwd: "/"}
			session.run()
		}()
	}
}

type ftpSession struct {
	server  *Server
	conn    net.Conn
	ctx     context.Context
	reader  *bufio.Reader
	user    string
	share   *Share
	fsys    *shareFS
	cwd     string
	passive net.Listener
	rest    int64
}

func (f *ftpSession) reply(code int, text string) {
	f.conn.SetWriteDeadline(time.Now().Add(ftpDataTimeout))
	fmt.Fprintf(f.conn, "%d %s\r\n", code, text)
}

func (f *ftpSession) run() {
	defer f.conn.Close()
	defer f.closePassive()
	defer func() {
		if f.fsys != nil {
			f.fsys.Close()
		}
	}()
	stop := context.AfterFunc(f.ctx, func() { f.conn.Close() })
	defer stop()
	f.reader = bufio.NewReaderSize(f.conn, ftpLineLimit)
	f.reply(220, "DeviceBridge read-only FTP. Log in with the share user name.")
	for {
		f.conn.SetReadDeadline(time.Now().Add(ftpIdle))
		line, err := f.reader.ReadSlice('\n')
		if err != nil {
			if errors.Is(err, bufio.ErrBufferFull) {
				f.reply(500, "Command line too long.")
			}
			return
		}
		command, arg, _ := strings.Cut(strings.TrimRight(string(line), "\r\n"), " ")
		command = strings.ToUpper(command)
		if !f.handle(command, arg) {
			return
		}
	}
}

func (f *ftpSession) handle(command, arg string) bool {
	switch command {
	case "USER":
		f.logout()
		f.user = strings.ToLower(strings.TrimSpace(arg))
		f.reply(331, "Password required for this share.")
		return true
	case "PASS":
		return f.login(arg)
	case "QUIT":
		f.reply(221, "Goodbye.")
		return false
	case "NOOP":
		f.reply(200, "OK.")
		return true
	case "SYST":
		f.reply(215, "UNIX Type: L8")
		return true
	case "FEAT":
		fmt.Fprint(f.conn, "211-Features:\r\n EPSV\r\n PASV\r\n SIZE\r\n MDTM\r\n REST STREAM\r\n MLST type*;size*;modify*;\r\n UTF8\r\n211 End\r\n")
		return true
	case "OPTS":
		if strings.EqualFold(strings.TrimSpace(arg), "UTF8 ON") {
			f.reply(200, "UTF8 is always on.")
		} else {
			f.reply(501, "Option not supported.")
		}
		return true
	case "AUTH":
		f.reply(502, "TLS is not available on this read-only FTP service.")
		return true
	}
	if f.share == nil {
		f.reply(530, "Please log in with USER and PASS.")
		return true
	}
	if !f.share.Active(f.server.now()) || f.server.byUser(f.share.User) == nil {
		f.reply(421, "This share has been stopped.")
		return false
	}
	switch command {
	case "TYPE":
		mode := strings.ToUpper(strings.TrimSpace(arg))
		if mode == "I" || mode == "A" || mode == "L 8" || mode == "A N" {
			f.reply(200, "Type set.")
		} else {
			f.reply(504, "Type not supported.")
		}
	case "MODE":
		f.okIf(strings.EqualFold(arg, "S"), "Mode S.")
	case "STRU":
		f.okIf(strings.EqualFold(arg, "F"), "Structure F.")
	case "PWD", "XPWD":
		f.reply(257, `"`+strings.ReplaceAll(f.cwd, `"`, `""`)+`" is the current directory.`)
	case "CWD", "XCWD":
		f.changeDir(arg)
	case "CDUP", "XCUP":
		f.changeDir("..")
	case "PASV":
		f.enterPassive(false)
	case "EPSV":
		if strings.EqualFold(strings.TrimSpace(arg), "ALL") {
			f.reply(200, "EPSV ALL accepted.")
		} else {
			f.enterPassive(true)
		}
	case "PORT", "EPRT":
		f.reply(502, "Active mode is disabled. Use passive mode.")
	case "REST":
		n, err := strconv.ParseInt(strings.TrimSpace(arg), 10, 64)
		if err != nil || n < 0 {
			f.reply(501, "Invalid restart offset.")
		} else {
			f.rest = n
			f.reply(350, "Restarting at "+strconv.FormatInt(n, 10)+".")
		}
	case "SIZE":
		if info, _, err := f.stat(arg); err != nil || info.IsDir() {
			f.reply(550, "Not a file.")
		} else {
			f.reply(213, strconv.FormatInt(info.Size(), 10))
		}
	case "MDTM":
		if info, _, err := f.stat(arg); err != nil || info.IsDir() {
			f.reply(550, "Not a file.")
		} else {
			f.reply(213, info.ModTime().UTC().Format("20060102150405"))
		}
	case "MLST":
		info, virtual, err := f.stat(arg)
		if err != nil {
			f.reply(550, "Not found.")
		} else {
			fmt.Fprintf(f.conn, "250-Listing\r\n %s %s\r\n250 End\r\n", mlsxFacts(info), virtual)
		}
	case "LIST", "NLST", "MLSD":
		f.list(command, arg)
	case "RETR":
		f.retrieve(arg)
	case "ABOR":
		f.closePassive()
		f.reply(226, "No transfer in progress.")
	case "STOR", "STOU", "APPE", "DELE", "RMD", "XRMD", "MKD", "XMKD", "RNFR", "RNTO", "SITE":
		f.reply(550, "This share is read-only.")
	default:
		f.reply(502, "Command not implemented.")
	}
	return true
}

func (f *ftpSession) okIf(ok bool, text string) {
	if ok {
		f.reply(200, text)
	} else {
		f.reply(504, "Not supported.")
	}
}

func (f *ftpSession) logout() {
	if f.fsys != nil {
		f.fsys.Close()
	}
	f.fsys, f.share, f.cwd = nil, nil, "/"
}

func (f *ftpSession) login(password string) bool {
	peer := remoteAddr(f.conn.RemoteAddr())
	now := f.server.now()
	if f.user == "" {
		f.reply(503, "Send USER first.")
		return true
	}
	if f.server.limits.blocked(peer, now) {
		f.reply(421, "Too many failed logins. Try again in a minute.")
		return false
	}
	share := f.server.byUser(f.user)
	if share == nil || !share.CheckPassword(password) {
		f.server.limits.fail(peer, now)
		time.Sleep(500 * time.Millisecond)
		f.reply(530, "Login incorrect.")
		return true
	}
	fsys, err := openShareFS(share)
	if err != nil {
		f.reply(530, "The shared item is no longer available.")
		return true
	}
	f.share, f.fsys, f.cwd = share, fsys, "/"
	f.reply(230, "Logged in to "+share.Name+" (read-only).")
	return true
}

// resolve returns the virtual absolute path and its root-relative form.
func (f *ftpSession) resolve(arg string) (string, string, error) {
	arg = strings.TrimSpace(arg)
	virtual := f.cwd
	if arg != "" {
		if strings.HasPrefix(arg, "/") {
			virtual = path.Clean(arg)
		} else {
			virtual = path.Clean(path.Join(f.cwd, arg))
		}
	}
	rel, err := clean(virtual)
	return virtual, rel, err
}

func (f *ftpSession) stat(arg string) (fs.FileInfo, string, error) {
	virtual, rel, err := f.resolve(arg)
	if err != nil {
		return nil, "", err
	}
	info, err := f.fsys.Stat(rel)
	return info, virtual, err
}

func (f *ftpSession) changeDir(arg string) {
	info, virtual, err := f.stat(arg)
	if err != nil || !info.IsDir() {
		f.reply(550, "No such folder.")
		return
	}
	f.cwd = virtual
	f.reply(250, "Folder changed to "+virtual+".")
}

func (f *ftpSession) closePassive() {
	if f.passive != nil {
		f.passive.Close()
		f.passive = nil
	}
}

func (f *ftpSession) enterPassive(extended bool) {
	f.closePassive()
	local := remoteAddr(f.conn.LocalAddr())
	cfg := f.server.Config()
	ln, err := listenPassive(local, cfg.PassiveMin, cfg.PassiveMax)
	if err != nil {
		f.reply(425, "Cannot open a passive data port.")
		return
	}
	f.passive = ln
	port := ln.Addr().(*net.TCPAddr).Port
	if extended {
		f.reply(229, fmt.Sprintf("Entering Extended Passive Mode (|||%d|)", port))
		return
	}
	if !local.Is4() {
		f.closePassive()
		f.reply(425, "Use EPSV on IPv6 connections.")
		return
	}
	ip := local.As4()
	f.reply(227, fmt.Sprintf("Entering Passive Mode (%d,%d,%d,%d,%d,%d)", ip[0], ip[1], ip[2], ip[3], port>>8, port&0xff))
}

func listenPassive(local netip.Addr, lo, hi int) (net.Listener, error) {
	if lo == 0 {
		return net.Listen("tcp", net.JoinHostPort(local.String(), "0"))
	}
	start := int(time.Now().UnixNano() % int64(hi-lo+1))
	for i := 0; i <= hi-lo; i++ {
		port := lo + (start+i)%(hi-lo+1)
		if ln, err := net.Listen("tcp", net.JoinHostPort(local.String(), strconv.Itoa(port))); err == nil {
			return ln, nil
		}
	}
	return nil, errors.New("passive port range exhausted")
}

// openData accepts one data connection from the control connection's peer only.
func (f *ftpSession) openData() (net.Conn, error) {
	if f.passive == nil {
		return nil, errors.New("no passive port")
	}
	ln := f.passive
	f.passive = nil
	defer ln.Close()
	want := remoteAddr(f.conn.RemoteAddr())
	deadline := time.Now().Add(ftpDataTimeout)
	if tl, ok := ln.(*net.TCPListener); ok {
		tl.SetDeadline(deadline)
	}
	for {
		conn, err := ln.Accept()
		if err != nil {
			return nil, err
		}
		if remoteAddr(conn.RemoteAddr()) == want {
			conn.SetDeadline(time.Time{})
			return conn, nil
		}
		conn.Close()
	}
}

func (f *ftpSession) list(command, arg string) {
	// Common clients send LIST -a or LIST -la; ignore option flags.
	fields := strings.Fields(arg)
	target := ""
	for _, field := range fields {
		if !strings.HasPrefix(field, "-") {
			target = field
		}
	}
	info, _, rel, err := func() (fs.FileInfo, string, string, error) {
		virtual, rel, err := f.resolve(target)
		if err != nil {
			return nil, "", "", err
		}
		info, err := f.fsys.Stat(rel)
		return info, virtual, rel, err
	}()
	if err != nil {
		f.closePassive()
		f.reply(550, "No such file or folder.")
		return
	}
	var entries []fs.FileInfo
	if info.IsDir() {
		entries, err = f.fsys.ReadDir(rel)
		if err != nil {
			f.closePassive()
			f.reply(550, "Folder unreadable.")
			return
		}
	} else if command == "MLSD" {
		f.closePassive()
		f.reply(501, "Not a folder.")
		return
	} else {
		entries = []fs.FileInfo{info}
	}
	f.reply(150, "Opening data connection for the listing.")
	data, err := f.openData()
	if err != nil {
		f.reply(425, "Cannot open the data connection.")
		return
	}
	w := bufio.NewWriter(data)
	now := f.server.now()
	for _, e := range entries {
		switch command {
		case "NLST":
			fmt.Fprintf(w, "%s\r\n", e.Name())
		case "MLSD":
			fmt.Fprintf(w, "%s %s\r\n", mlsxFacts(e), e.Name())
		default:
			fmt.Fprintf(w, "%s\r\n", listLine(e, now))
		}
	}
	err = w.Flush()
	data.Close()
	if err != nil {
		f.reply(426, "Listing interrupted.")
		return
	}
	f.reply(226, "Listing complete.")
}

func (f *ftpSession) retrieve(arg string) {
	offset := f.rest
	f.rest = 0
	_, rel, err := f.resolve(arg)
	if err != nil {
		f.closePassive()
		f.reply(550, "No such file.")
		return
	}
	file, info, err := f.fsys.OpenFile(rel)
	if err != nil {
		f.closePassive()
		f.reply(550, "No such file.")
		return
	}
	defer file.Close()
	if offset > info.Size() {
		f.closePassive()
		f.reply(554, "Restart offset is beyond the end of the file.")
		return
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		f.closePassive()
		f.reply(554, "Cannot seek.")
		return
	}
	f.reply(150, fmt.Sprintf("Opening BINARY data connection for %s (%d bytes).", path.Base(rel), info.Size()-offset))
	data, err := f.openData()
	if err != nil {
		f.reply(425, "Cannot open the data connection.")
		return
	}
	if offset == 0 {
		f.server.recordDownload(f.share.ID)
	}
	stop := context.AfterFunc(f.ctx, func() { data.Close() })
	_, err = io.Copy(data, file)
	stop()
	closeErr := data.Close()
	if err != nil || closeErr != nil {
		f.reply(426, "Transfer aborted.")
		return
	}
	f.reply(226, "Transfer complete.")
}

func listLine(info fs.FileInfo, now time.Time) string {
	mode := "-r--r--r--"
	if info.IsDir() {
		mode = "dr-xr-xr-x"
	}
	mod := info.ModTime()
	stamp := mod.Format("Jan _2 15:04")
	if now.Sub(mod) > 180*24*time.Hour || mod.After(now.Add(time.Hour)) {
		stamp = mod.Format("Jan _2  2006")
	}
	return fmt.Sprintf("%s 1 owner group %12d %s %s", mode, info.Size(), stamp, info.Name())
}

func mlsxFacts(info fs.FileInfo) string {
	kind := "file"
	if info.IsDir() {
		kind = "dir"
	}
	return fmt.Sprintf("type=%s;size=%d;modify=%s;", kind, info.Size(), info.ModTime().UTC().Format("20060102150405"))
}
