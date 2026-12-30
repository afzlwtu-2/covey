//go:build !slim || vaults

package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"covey/internal/vault"
)

// mediaServer streams local and vault files to the app's own viewers over
// 127.0.0.1. Every URL carries a random token, because other apps on the
// device can reach loopback. Vault files decrypt only the requested chunks.
type mediaServer struct {
	state  string
	token  string
	mu     sync.Mutex
	vaults map[string]*vault.Vault
}

type mediaCommand struct {
	Op  string `json:"op"`
	ID  string `json:"id"`
	Key string `json:"key"`
}

// mediaServeCommand prints {"port":N,"token":"..."} and then reads control
// lines from stdin: {"op":"unlock","id":..,"key":..}, {"op":"lock","id":..}
// or {"op":"lock_all"}. It exits when stdin closes, so it never outlives the app.
func mediaServeCommand(state string) error {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	ms := &mediaServer{state: state, token: base64.RawURLEncoding.EncodeToString(raw), vaults: map[string]*vault.Vault{}}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: ms, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	go srv.Serve(ln)
	if err := output(map[string]any{"port": ln.Addr().(*net.TCPAddr).Port, "token": ms.token}); err != nil {
		return err
	}
	lines := bufio.NewScanner(os.Stdin)
	lines.Buffer(make([]byte, 4096), 64<<10)
	for lines.Scan() {
		var cmd mediaCommand
		if json.Unmarshal(lines.Bytes(), &cmd) != nil {
			continue
		}
		reply := map[string]any{"op": cmd.Op, "ok": true}
		if err := ms.control(cmd); err != nil {
			reply["ok"], reply["error"] = false, err.Error()
		}
		output(reply)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	srv.Shutdown(ctx)
	ms.lockAll()
	return nil
}

func (ms *mediaServer) control(cmd mediaCommand) error {
	switch cmd.Op {
	case "unlock":
		ms.mu.Lock()
		open := ms.vaults[cmd.ID] != nil
		ms.mu.Unlock()
		if open {
			// Already unlocked: replacing the handle would break in-flight streams.
			return nil
		}
		record, err := findVault(ms.state, cmd.ID)
		if err != nil {
			return err
		}
		raw, err := base64.StdEncoding.DecodeString(cmd.Key)
		if err != nil {
			return errors.New("invalid vault key")
		}
		keys, err := vault.NewKeys(raw)
		clear(raw)
		if err != nil {
			return err
		}
		v, err := vault.Open(record.Path, keys)
		if err != nil {
			keys.Wipe()
			return err
		}
		ms.mu.Lock()
		if ms.vaults[cmd.ID] != nil {
			v.Close()
		} else {
			ms.vaults[cmd.ID] = v
		}
		ms.mu.Unlock()
	case "lock":
		ms.mu.Lock()
		if v := ms.vaults[cmd.ID]; v != nil {
			v.Close()
			delete(ms.vaults, cmd.ID)
		}
		ms.mu.Unlock()
	case "lock_all":
		ms.lockAll()
	default:
		return errors.New("unknown media server command")
	}
	return nil
}

func (ms *mediaServer) lockAll() {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	for id, v := range ms.vaults {
		v.Close()
		delete(ms.vaults, id)
	}
}

func (ms *mediaServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "read-only", http.StatusMethodNotAllowed)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/"+ms.token+"/")
	if !ok || !strings.HasPrefix(r.RemoteAddr, "127.0.0.1:") {
		http.NotFound(w, r)
		return
	}
	target := r.URL.Query().Get("path")
	var (
		content io.ReadSeeker
		name    string
		mod     time.Time
	)
	switch {
	case rest == "local":
		clean := filepath.Clean(target)
		if !filepath.IsAbs(clean) {
			http.NotFound(w, r)
			return
		}
		f, err := os.Open(clean)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		content, name, mod = f, filepath.Base(clean), info.ModTime()
	case strings.HasPrefix(rest, "vault/"):
		ms.mu.Lock()
		v := ms.vaults[strings.TrimPrefix(rest, "vault/")]
		ms.mu.Unlock()
		if v == nil {
			http.Error(w, "vault is locked", http.StatusForbidden)
			return
		}
		reader, err := v.OpenReader(target)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer reader.Close()
		content, name, mod = reader, path.Base(target), time.UnixMilli(reader.Entry.Modified)
	default:
		http.NotFound(w, r)
		return
	}
	if ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename*=UTF-8''%s", strings.ReplaceAll(pathEscape(name), "'", "%27")))
	http.ServeContent(w, r, "", mod, content)
}

func pathEscape(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
