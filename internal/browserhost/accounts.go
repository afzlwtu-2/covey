// The owner's signed-in browser profile for agents: finding Chromium's, Chrome's, Edge's or Brave's last-used profile, copying it (without caches) into Covey's state because Chromium refuses remote control of its default profile folder, and the desktop session (keyring bus, display) the browser needs to read the copied cookies or show a window.
package browserhost

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// AccountsSource is a signed-in profile Covey can copy.
type AccountsSource struct {
	Browser string `json:"browser"` // chromium, chrome, edge, brave-origin, brave, firefox
	Bin     string `json:"bin"`
	Data    string `json:"data"`    // the browser's user-data folder
	Profile string `json:"profile"` // the profile folder in it
	Name    string `json:"name,omitempty"`
	// Cookies: Firefox, whose cookies Covey loads into Chromium (and writes back) because
	// Firefox cannot be driven over CDP.
	Cookies bool `json:"cookies,omitempty"`
}

// Profiles lists the signed-in profiles for a screen or a paired device: browser, profile
// folder and name only.
func Profiles() []map[string]any {
	var out []map[string]any
	for _, s := range AccountsSources() {
		m := map[string]any{"browser": s.Browser, "profile": s.Profile, "name": s.Name}
		if s.Cookies {
			m["how"] = "cookies copied into Chromium, refreshed ones written back while Firefox is closed"
		}
		out = append(out, m)
	}
	return out
}

type flavor struct {
	id   string
	data string // under ~/.config
	bins []string
}

var flavors = []flavor{
	{"chromium", "chromium", []string{"chromium", "chromium-browser"}},
	{"chrome", "google-chrome", []string{"google-chrome-stable", "google-chrome"}},
	{"edge", "microsoft-edge", []string{"microsoft-edge-stable", "microsoft-edge"}},
	{"brave-origin", "BraveSoftware/Brave-Origin", []string{"brave-origin", "brave-origin-browser"}},
	{"brave", "BraveSoftware/Brave-Browser", []string{"brave-browser", "brave"}},
}

type localState struct {
	Profile struct {
		LastUsed  string `json:"last_used"`
		InfoCache map[string]struct {
			Name string `json:"name"`
		} `json:"info_cache"`
	} `json:"profile"`
}

// AccountsSources lists the signed-in profiles on this device, the most recently used
// browser first.
func AccountsSources() []AccountsSource {
	home, _ := os.UserHomeDir()
	type found struct {
		AccountsSource
		used int64
	}
	var all []found
	for _, f := range flavors {
		data := filepath.Join(home, ".config", f.data)
		st, err := os.Stat(filepath.Join(data, "Local State"))
		if err != nil {
			continue
		}
		bin := ""
		for _, b := range f.bins {
			if p, err := exec.LookPath(b); err == nil {
				bin = p
				break
			}
		}
		if bin == "" {
			continue
		}
		var ls localState
		if b, err := os.ReadFile(filepath.Join(data, "Local State")); err == nil {
			_ = json.Unmarshal(b, &ls)
		}
		names := make([]string, 0, len(ls.Profile.InfoCache))
		for dir := range ls.Profile.InfoCache {
			names = append(names, dir)
		}
		sort.Strings(names)
		last := ls.Profile.LastUsed
		if last == "" {
			last = "Default"
		}
		// The last-used profile first, then the others.
		sort.SliceStable(names, func(i, j int) bool { return names[i] == last && names[j] != last })
		if len(names) == 0 {
			names = []string{last}
		}
		for i, dir := range names {
			if _, err := os.Stat(filepath.Join(data, dir)); err != nil {
				continue
			}
			used := st.ModTime().UnixNano()
			if i > 0 {
				used -= int64(i) // keep this browser's profiles together, last-used first
			}
			all = append(all, found{AccountsSource{Browser: f.id, Bin: bin, Data: data, Profile: dir, Name: ls.Profile.InfoCache[dir].Name}, used})
		}
	}
	for i, s := range firefoxSources() {
		all = append(all, found{s, usedAt(filepath.Join(s.Data, "cookies.sqlite")) - int64(i)})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].used > all[j].used })
	out := make([]AccountsSource, len(all))
	for i, f := range all {
		out[i] = f.AccountsSource
	}
	return out
}

// FindAccounts picks a signed-in profile: browser and profile narrow it (empty: the most
// recently used). Asking for "brave" also matches "brave-origin" when no standard Brave
// profile is present.
func FindAccounts(browser, profile string) (AccountsSource, error) {
	list := AccountsSources()
	matchProfile := func(s AccountsSource) bool {
		return profile == "" || strings.EqualFold(s.Profile, profile) || strings.EqualFold(s.Name, profile)
	}
	for _, s := range list {
		if (browser == "" || strings.EqualFold(s.Browser, browser)) && matchProfile(s) {
			return s, nil
		}
	}
	if strings.EqualFold(browser, "brave") {
		for _, s := range list {
			if strings.EqualFold(s.Browser, "brave-origin") && matchProfile(s) {
				return s, nil
			}
		}
	}
	if len(list) == 0 {
		return AccountsSource{}, errors.New("no signed-in Chromium, Chrome, Edge, Brave Origin, Brave or Firefox profile on this device (Firefox also needs a Chromium-based browser installed)")
	}
	var have []string
	for _, s := range list {
		have = append(have, s.Browser+"/"+s.Profile)
	}
	return AccountsSource{}, fmt.Errorf("no such profile; this device has %s", strings.Join(have, ", "))
}

// skipCopy are caches and locks a profile copy leaves out.
func skipCopy(name string) bool {
	switch name {
	case "Cache", "Code Cache", "GPUCache", "GrShaderCache", "ShaderCache", "GraphiteDawnCache", "DawnCache",
		"DawnGraphiteCache", "DawnWebGPUCache", "CacheStorage", "ScriptCache", "Crashpad", "component_crx_cache",
		"optimization_guide_model_store", "DevToolsActivePort", "SingletonLock", "SingletonCookie", "SingletonSocket":
		return true
	}
	return false
}

// copyProfile refreshes dst (a user-data folder) from src's Local State and profile, so the
// copy has the owner's current sign-ins. Sign-ins made only in the copy do not survive a
// refresh; the owner's own browser stays the source.
func copyProfile(src AccountsSource, dst string) error {
	if err := os.RemoveAll(filepath.Join(dst, src.Profile)); err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	if err := copyFile(filepath.Join(src.Data, "Local State"), filepath.Join(dst, "Local State")); err != nil {
		return err
	}
	root := filepath.Join(src.Data, src.Profile)
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			return nil // a file the running browser just removed
		}
		if skipCopy(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		out := filepath.Join(dst, src.Profile, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(out, 0o700)
		case d.Type().IsRegular():
			if err := copyFile(p, out); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		return nil // symlinks and sockets stay behind
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// DesktopEnv adds the session bus (the keyring that decrypts the copied cookies) and the
// display when the agent runs without them (a systemd service, an SSH command).
func DesktopEnv(env []string) []string {
	run := envOf(env, "XDG_RUNTIME_DIR")
	if run == "" {
		run = fmt.Sprintf("/run/user/%d", os.Getuid())
		if _, err := os.Stat(run); err == nil {
			env = append(env, "XDG_RUNTIME_DIR="+run)
		}
	}
	if envOf(env, "DBUS_SESSION_BUS_ADDRESS") == "" {
		if _, err := os.Stat(filepath.Join(run, "bus")); err == nil {
			env = append(env, "DBUS_SESSION_BUS_ADDRESS=unix:path="+filepath.Join(run, "bus"))
		}
	}
	if envOf(env, "WAYLAND_DISPLAY") == "" && envOf(env, "DISPLAY") == "" {
		if socks, _ := filepath.Glob(filepath.Join(run, "wayland-[0-9]")); len(socks) > 0 {
			env = append(env, "WAYLAND_DISPLAY="+filepath.Base(socks[0]))
		} else if xs, _ := filepath.Glob("/tmp/.X11-unix/X[0-9]"); len(xs) > 0 {
			env = append(env, "DISPLAY=:"+strings.TrimPrefix(filepath.Base(xs[0]), "X"))
		}
	}
	return env
}

// HasDisplay reports whether env names a screen to show a window on.
func HasDisplay(env []string) bool {
	return envOf(env, "WAYLAND_DISPLAY") != "" || envOf(env, "DISPLAY") != ""
}

func envOf(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], key+"="); ok {
			return v
		}
	}
	return ""
}
