package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"covey/internal/vault"
	"golang.org/x/sys/unix"
)

const (
	vaultRegistryFile = "vaults.json"
	passwordStoreFile = "password-vaults.json"
)

// passwordStore returns where password vaults live: app-private state by
// default, or a folder the owner chose.
func passwordStore(state string) vault.Store {
	dir := filepath.Join(state, "password-vaults")
	if raw, err := os.ReadFile(filepath.Join(state, passwordStoreFile)); err == nil {
		var config struct {
			Dir string `json:"dir"`
		}
		if json.Unmarshal(raw, &config) == nil && filepath.IsAbs(config.Dir) {
			dir = filepath.Clean(config.Dir)
		}
	}
	return vault.Store{Dir: dir}
}

type vaultRecord struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	CreatedAt int64  `json:"created_at"`
}

type vaultRequest struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Path          string   `json:"path"`
	Parent        string   `json:"parent"`
	Passphrase    string   `json:"passphrase"`
	NewPassphrase string   `json:"new_passphrase"`
	Key           string   `json:"key"`
	Paths         []string `json:"paths"`
	Sources       []string `json:"sources"`
	Target        string   `json:"target"`
	TargetDir     string   `json:"target_dir"`
}

// vaultCommand manages encrypted vaults. Passphrases and unlocked keys travel
// only on stdin, never in arguments.
func vaultCommand(state string, args []string) error {
	if len(args) != 2 {
		return errors.New("vault list|open|materialize|store|create|add|forget|unlock|passphrase|destroy|ls|mkdir|import|export|remove|move")
	}
	op := args[1]
	if op == "list" {
		records, err := readVaults(state)
		if err != nil {
			return err
		}
		out := make([]map[string]any, 0, len(records))
		for _, r := range records {
			out = append(out, map[string]any{"id": r.ID, "name": r.Name, "path": r.Path, "created_at": r.CreatedAt, "available": vault.IsVault(r.Path)})
		}
		return output(out)
	}
	var req vaultRequest
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, (256<<10)+1))
	if err != nil || len(raw) > 256<<10 || json.Unmarshal(raw, &req) != nil {
		return errors.New("invalid vault request")
	}
	defer clear(raw)
	switch op {
	case "open":
		// A password that matches no vault opens an empty one; nothing is
		// written until materialize. The reply looks the same either way.
		id, keys, err := passwordStore(state).Open(req.Passphrase)
		if err != nil {
			return err
		}
		reply := map[string]string{"id": id, "name": "Vault"}
		if keys != nil {
			raw := keys.Raw()
			reply["key"] = base64.StdEncoding.EncodeToString(raw)
			clear(raw)
			keys.Wipe()
		}
		return output(reply)
	case "materialize":
		id, keys, err := passwordStore(state).Materialize(req.Passphrase)
		if err != nil {
			return err
		}
		defer keys.Wipe()
		raw := keys.Raw()
		defer clear(raw)
		return output(map[string]string{"id": id, "name": "Vault", "key": base64.StdEncoding.EncodeToString(raw)})
	case "store":
		if req.Path == "" {
			return output(map[string]string{"dir": passwordStore(state).Dir})
		}
		dir := filepath.Clean(req.Path)
		if !filepath.IsAbs(dir) {
			return errors.New("choose an absolute folder")
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		raw, _ := json.Marshal(map[string]string{"dir": dir})
		return outputOr(writeFileAtomic(filepath.Join(state, passwordStoreFile), raw), map[string]string{"dir": dir})
	case "create":
		name := strings.TrimSpace(req.Name)
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
			return errors.New("choose a vault name without slashes")
		}
		if !filepath.IsAbs(req.Parent) {
			return errors.New("choose a folder for the vault")
		}
		dir := filepath.Join(filepath.Clean(req.Parent), name)
		if err := vault.Create(dir, req.Passphrase); err != nil {
			return err
		}
		record, err := registerVault(state, name, dir)
		if err != nil {
			return err
		}
		return output(record)
	case "add":
		dir := filepath.Clean(req.Path)
		if !filepath.IsAbs(dir) || !vault.IsVault(dir) {
			return errors.New("that folder is not a vault (vault.cryptomator and masterkey.cryptomator are required)")
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			name = filepath.Base(dir)
		}
		record, err := registerVault(state, name, dir)
		if err != nil {
			return err
		}
		return output(record)
	case "forget":
		return editVaults(state, func(records []vaultRecord) ([]vaultRecord, error) {
			for i, r := range records {
				if r.ID == req.ID {
					return append(records[:i], records[i+1:]...), nil
				}
			}
			return nil, errors.New("vault not found")
		}, true)
	}
	record, err := findVault(state, req.ID)
	if err != nil {
		return err
	}
	switch op {
	case "unlock":
		keys, err := vault.Unlock(record.Path, req.Passphrase)
		if err != nil {
			return err
		}
		defer keys.Wipe()
		raw := keys.Raw()
		defer clear(raw)
		return output(map[string]string{"key": base64.StdEncoding.EncodeToString(raw)})
	case "passphrase":
		if vault.IsPasswordID(record.ID) {
			id, err := passwordStore(state).ChangePassphrase(record.ID, req.Passphrase, req.NewPassphrase)
			return outputOr(err, map[string]string{"id": id})
		}
		if err := vault.ChangePassphrase(record.Path, req.Passphrase, req.NewPassphrase); err != nil {
			return err
		}
		return output(true)
	}
	rawKey, err := base64.StdEncoding.DecodeString(req.Key)
	if err != nil {
		return errors.New("unlock the vault first")
	}
	keys, err := vault.NewKeys(rawKey)
	clear(rawKey)
	if err != nil {
		return errors.New("unlock the vault first")
	}
	defer keys.Wipe()
	if op == "destroy" {
		if !vault.IsPasswordID(record.ID) {
			return errors.New("only password vaults can be destroyed here")
		}
		return outputOr(passwordStore(state).Destroy(record.ID, keys), true)
	}
	v, err := vault.Open(record.Path, keys)
	if err != nil {
		return err
	}
	defer v.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch op {
	case "ls":
		entries, err := v.List(req.Path)
		if err != nil {
			return err
		}
		return output(map[string]any{"entries": entries})
	case "mkdir":
		if req.Name == "" || req.Name == "." || req.Name == ".." || strings.ContainsAny(req.Name, "/\\\x00") {
			return errors.New("choose a folder name without slashes")
		}
		return outputOr(v.Mkdir(strings.TrimRight(req.Path, "/")+"/"+req.Name), true)
	case "import":
		var sum vault.Summary
		for _, source := range req.Sources {
			if !filepath.IsAbs(source) {
				return errors.New("import needs absolute local paths")
			}
			// Importing the vault folder (or a folder holding it) would keep
			// reading the encrypted files it is writing.
			if overlaps(filepath.Clean(source), record.Path) {
				return errors.New("a vault cannot be imported into itself")
			}
			if err := v.Import(ctx, filepath.Clean(source), req.Path, &sum); err != nil {
				return err
			}
		}
		return output(sum)
	case "export":
		if !filepath.IsAbs(req.Target) {
			return errors.New("choose a local folder to export into")
		}
		// Decrypted files inside the vault folder would sync as plain text
		// wherever the vault is synced.
		if within(filepath.Clean(req.Target), record.Path) {
			return errors.New("export to a folder outside the vault")
		}
		var sum vault.Summary
		for _, p := range req.Paths {
			if err := v.Export(ctx, p, filepath.Clean(req.Target), &sum); err != nil {
				return err
			}
		}
		return output(sum)
	case "preview":
		const limit = textPreviewLimit
		var buf limitedBuffer
		buf.limit = limit + 1
		if _, _, err := v.ReadFile(req.Path, &buf); err != nil && !errors.Is(err, errPreviewFull) {
			return err
		}
		data := buf.data
		shown := data[:min(len(data), limit)]
		// A preview cut can split a multi-byte character; drop that partial rune.
		for i := 0; i < 3 && len(data) > limit && !utf8.Valid(shown); i++ {
			shown = shown[:len(shown)-1]
		}
		text := "Binary file. Export it to open it with another app."
		if !bytes.ContainsRune(shown, 0) && utf8.Valid(shown) {
			text = string(shown)
		}
		return output(map[string]any{"text": text, "truncated": len(data) > limit, "limit": limit})
	case "remove":
		for _, p := range req.Paths {
			if err := v.Remove(p); err != nil {
				return err
			}
		}
		return output(true)
	case "move":
		if len(req.Paths) != 1 {
			return errors.New("move one item at a time")
		}
		return outputOr(v.Move(req.Paths[0], req.TargetDir, req.Name), true)
	default:
		return errors.New("unknown vault operation")
	}
}

var errPreviewFull = errors.New("preview limit reached")

// limitedBuffer stops decryption once a preview has enough plaintext.
type limitedBuffer struct {
	data  []byte
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	room := b.limit - len(b.data)
	if len(p) > room {
		b.data = append(b.data, p[:room]...)
		return room, errPreviewFull
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

func outputOr(err error, v any) error {
	if err != nil {
		return err
	}
	return output(v)
}

func readVaults(state string) ([]vaultRecord, error) {
	raw, err := os.ReadFile(filepath.Join(state, vaultRegistryFile))
	if errors.Is(err, os.ErrNotExist) {
		return []vaultRecord{}, nil
	}
	if err != nil {
		return nil, err
	}
	var records []vaultRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, errors.New("vault list is unreadable")
	}
	return records, nil
}

func findVault(state, id string) (vaultRecord, error) {
	if vault.IsPasswordID(id) {
		dir, err := passwordStore(state).Path(id)
		return vaultRecord{ID: id, Name: "Vault", Path: dir}, err
	}
	records, err := readVaults(state)
	if err != nil {
		return vaultRecord{}, err
	}
	for _, r := range records {
		if r.ID == id {
			return r, nil
		}
	}
	return vaultRecord{}, errors.New("vault not found")
}

func registerVault(state, name, dir string) (vaultRecord, error) {
	record := vaultRecord{Name: name, Path: dir, CreatedAt: time.Now().UnixMilli()}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return record, err
	}
	record.ID = base64.RawURLEncoding.EncodeToString(raw[:])
	err := editVaults(state, func(records []vaultRecord) ([]vaultRecord, error) {
		for _, r := range records {
			if r.Path == dir {
				record = r
				return records, nil
			}
		}
		return append(records, record), nil
	}, false)
	return record, err
}

func editVaults(state string, edit func([]vaultRecord) ([]vaultRecord, error), print bool) error {
	lock, err := os.OpenFile(filepath.Join(state, vaultRegistryFile+".lock"), os.O_CREATE|os.O_RDWR|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	defer unix.Flock(int(lock.Fd()), unix.LOCK_UN)
	records, err := readVaults(state)
	if err != nil {
		return err
	}
	if records, err = edit(records); err != nil {
		return err
	}
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(state, "."+vaultRegistryFile+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(state, vaultRegistryFile)); err != nil {
		return err
	}
	if print {
		return output(true)
	}
	return nil
}

func writeFileAtomic(path string, raw []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// within reports whether path is dir or inside it, after resolving links.
func within(path, dir string) bool {
	resolve := func(p string) string {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return real
		}
		return filepath.Clean(p)
	}
	rel, err := filepath.Rel(resolve(dir), resolve(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// overlaps reports whether either path contains the other.
func overlaps(a, b string) bool { return within(a, b) || within(b, a) }
