// Stops coding-agent CLIs updating themselves: keys in their own settings files (edited in place, other keys and their order kept) and environment variables exported for shells and chats.
package toolupdate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// HoldResult is what one hold did.
type HoldResult struct {
	Tool  string `json:"tool"`
	Where string `json:"where"`
	Done  bool   `json:"done"` // the file now holds it (changed or already so)
	Error string `json:"error,omitempty"`
}

// holdEnv is every tool's hold variables, sorted.
func holdEnv() []string {
	var out []string
	for _, t := range Tools {
		for k, v := range t.Env {
			out = append(out, k+"="+v)
		}
	}
	sort.Strings(out)
	return out
}

// HoldEnv is the environment that stops the CLIs updating themselves, for agent processes.
func HoldEnv() []string { return holdEnv() }

// applyHolds writes every hold for the tools whose configuration folder exists, and the shell
// drop-ins. home is HOME; prefix is Termux's $PREFIX on Android (else empty).
func applyHolds(home, prefix string, android bool) []HoldResult {
	var out []HoldResult
	for _, t := range Tools {
		for _, s := range t.Settings {
			for _, path := range settingPaths(home, s.File) {
				if _, err := os.Stat(filepath.Dir(path)); err != nil {
					continue // the tool was never used here
				}
				out = append(out, holdSetting(t.ID, path, s))
			}
		}
	}
	out = append(out, holdStamps(home, "")...)
	return append(out, holdShells(home, prefix, android)...)
}

// stampFresh is how old a hold stamp may get before it is renewed. The tools skip their own
// update check while the stamp is younger than their interval (agy: 15 minutes); a stamp in
// the future does not work (agy takes it as invalid, checks and resets it).
const stampFresh = time.Minute

// holdStamps dates every tool's update-check stamp now, for the tools whose folder exists;
// only bin's tool when bin is set. Covey's own updates run the tools' update commands, which
// ignore it.
func holdStamps(home, bin string) []HoldResult {
	var out []HoldResult
	if home == "" {
		return nil
	}
	for _, t := range Tools {
		if bin != "" && t.Bin != bin {
			continue
		}
		for _, rel := range t.Stamps {
			path := filepath.Join(home, rel)
			if _, err := os.Stat(filepath.Dir(path)); err != nil {
				continue // the tool was never used here
			}
			out = append(out, holdStamp(t.ID, path, time.Now()))
		}
	}
	return out
}

func holdStamp(tool, path string, now time.Time) HoldResult {
	r := HoldResult{Tool: tool, Where: path}
	if st, err := os.Stat(path); err == nil {
		if age := now.Sub(st.ModTime()); age >= 0 && age < stampFresh {
			r.Done = true
			return r
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		err = f.Close()
	}
	if err == nil {
		err = os.Chtimes(path, now, now)
	}
	r.Done = err == nil
	if err != nil {
		r.Error = err.Error()
	}
	return r
}

// HoldStampsBefore renews the update-check stamp of the tool program is, right before Covey
// starts it (a limits reading, a chat), unless the owner let the CLIs update themselves.
func HoldStampsBefore(state, home, program string) {
	if state != "" && !on((&Manager{State: state}).Settings().Hold) {
		return
	}
	holdStamps(home, filepath.Base(program))
}

// settingPaths expands a pattern in the folder part (one per profile home); the file itself
// may not exist yet.
func settingPaths(home, file string) []string {
	path := filepath.Join(home, file)
	if !strings.ContainsAny(filepath.Dir(file), "*?[") {
		return []string{path}
	}
	dirs, _ := filepath.Glob(filepath.Dir(path))
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		out = append(out, filepath.Join(d, filepath.Base(path)))
	}
	return out
}

func holdSetting(tool, path string, s Setting) HoldResult {
	r := HoldResult{Tool: tool, Where: path}
	var err error
	if strings.HasSuffix(path, ".toml") {
		err = editFile(path, func(b []byte) ([]byte, error) { return setTOMLTop(b, s.Key[0], s.Value) })
	} else {
		err = editFile(path, func(b []byte) ([]byte, error) { return setJSON(b, s.Key, s.Value) })
	}
	r.Done = err == nil
	if err != nil {
		r.Error = err.Error()
	}
	return r
}

func holdShells(home, prefix string, android bool) []HoldResult {
	var out []HoldResult
	env := holdEnv()
	var files map[string]string
	if android {
		files = map[string]string{
			filepath.Join(prefix, "etc/profile.d/covey-tool-holds.sh"):     shellExports(env),
			filepath.Join(prefix, "etc/fish/conf.d/covey-tool-holds.fish"): fishExports(env),
		}
	} else {
		files = map[string]string{
			filepath.Join(home, ".config/environment.d/60-covey-tool-holds.conf"): envLines(env),
			filepath.Join(home, ".config/fish/conf.d/covey-tool-holds.fish"):      fishExports(env),
		}
	}
	for path, body := range files {
		if _, err := os.Stat(filepath.Dir(filepath.Dir(path))); err != nil {
			continue // no such shell here
		}
		r := HoldResult{Tool: "shell", Where: path}
		if err := writeIfChanged(path, []byte(body)); err != nil {
			r.Error = err.Error()
		} else {
			r.Done = true
		}
		out = append(out, r)
	}
	return out
}

const dropInHeader = "Written by Covey: coding-agent CLIs update only when Covey says so (Agents tab → updates). Delete to undo."

func envLines(env []string) string {
	return "# " + dropInHeader + "\n" + strings.Join(env, "\n") + "\n"
}

func shellExports(env []string) string {
	var b strings.Builder
	b.WriteString("# " + dropInHeader + "\n")
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		fmt.Fprintf(&b, "export %s=%q\n", k, v)
	}
	return b.String()
}

func fishExports(env []string) string {
	var b strings.Builder
	b.WriteString("# " + dropInHeader + "\n")
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		fmt.Fprintf(&b, "set -gx %s %q\n", k, v)
	}
	return b.String()
}

func writeIfChanged(path string, body []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, body) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".covey-tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// editFile rewrites a settings file through edit, keeping its permissions; a missing file
// starts empty. Unchanged content is not written.
func editFile(path string, edit func([]byte) ([]byte, error)) error {
	// A settings file kept elsewhere (dotfiles) stays a link: its target is edited.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	old, err := os.ReadFile(path)
	mode := os.FileMode(0o600)
	if err == nil {
		if st, err := os.Stat(path); err == nil {
			mode = st.Mode().Perm()
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	b, err := edit(old)
	if err != nil {
		return err
	}
	if bytes.Equal(b, old) {
		return nil
	}
	tmp := path + ".covey-tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// setTOMLTop sets a top-level key in a TOML file: its existing line is rewritten, or the key
// goes at the very top (before any table). Comments and everything else stay.
func setTOMLTop(b []byte, key string, value any) ([]byte, error) {
	v, err := json.Marshal(value) // true/false/numbers/strings are the same in TOML
	if err != nil {
		return nil, err
	}
	line := key + " = " + string(v)
	lines := strings.Split(string(b), "\n")
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") {
			break // tables start; the key is not at the top level
		}
		if k, _, ok := strings.Cut(t, "="); ok && strings.TrimSpace(k) == key {
			if t == line {
				return b, nil
			}
			lines[i] = line
			return []byte(strings.Join(lines, "\n")), nil
		}
	}
	if len(b) == 0 {
		return []byte(line + "\n"), nil
	}
	return append([]byte(line+"\n"), b...), nil
}

// setJSON sets path to value in a JSON object, keeping the other keys, their order and their
// values (the file is re-indented with two spaces; comments are not JSON and are refused).
func setJSON(b []byte, path []string, value any) ([]byte, error) {
	if len(bytes.TrimSpace(b)) == 0 {
		b = []byte("{}")
	}
	var root orderedObject
	if err := json.Unmarshal(b, &root); err != nil {
		return nil, fmt.Errorf("not plain JSON (%v); left alone", err)
	}
	changed, err := root.set(path, value)
	if err != nil || !changed {
		return b, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, root.marshal(), "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// orderedObject is a JSON object that remembers its key order.
type orderedObject struct {
	keys []string
	vals map[string]json.RawMessage
}

func (o *orderedObject) UnmarshalJSON(b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	t, err := d.Token()
	if err != nil {
		return err
	}
	if t != json.Delim('{') {
		return errors.New("not an object")
	}
	o.vals = map[string]json.RawMessage{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return err
		}
		k := t.(string)
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return err
		}
		if _, dup := o.vals[k]; !dup {
			o.keys = append(o.keys, k)
		}
		o.vals[k] = v
	}
	if _, err := d.Token(); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

func (o *orderedObject) marshal() []byte {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		b.Write(kb)
		b.WriteByte(':')
		b.Write(o.vals[k])
	}
	b.WriteByte('}')
	return b.Bytes()
}

func (o *orderedObject) set(path []string, value any) (bool, error) {
	k := path[0]
	if len(path) == 1 {
		v, err := json.Marshal(value)
		if err != nil {
			return false, err
		}
		if old, ok := o.vals[k]; ok && jsonEqual(old, v) {
			return false, nil
		}
		if _, ok := o.vals[k]; !ok {
			o.keys = append(o.keys, k)
		}
		o.vals[k] = v
		return true, nil
	}
	var child orderedObject
	if old, ok := o.vals[k]; ok && len(bytes.TrimSpace(old)) > 0 && bytes.TrimSpace(old)[0] == '{' {
		if err := json.Unmarshal(old, &child); err != nil {
			return false, err
		}
	} else if ok && string(bytes.TrimSpace(old)) != "null" {
		return false, fmt.Errorf("%s is not an object; left alone", k)
	} else {
		child.vals = map[string]json.RawMessage{}
	}
	changed, err := child.set(path[1:], value)
	if err != nil || !changed {
		return false, err
	}
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = child.marshal()
	return true, nil
}

func jsonEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xb, _ := json.Marshal(x)
	yb, _ := json.Marshal(y)
	return bytes.Equal(xb, yb)
}
