package bootstrap

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"covey/internal/platform"
	"covey/internal/pty"
	"covey/internal/sshserver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const androidNativeShellCommand = `unset LD_LIBRARY_PATH LD_PRELOAD; exec "$@"`

type LocalTerminalRequest struct {
	Columns int                   `json:"columns"`
	Rows    int                   `json:"rows"`
	Shell   string                `json:"shell,omitempty"`
	Remote  *RemoteTerminalTarget `json:"remote,omitempty"`
}

type RemoteTerminalTarget struct {
	Peer         string `json:"peer"`
	Name         string `json:"name"`
	Transport    string `json:"transport,omitempty"`
	Endpoint     string `json:"endpoint,omitempty"`
	Interface    string `json:"interface,omitempty"`
	CIDR         string `json:"cidr,omitempty"`
	SSHHost      string `json:"ssh_host,omitempty"`
	GuestSession string `json:"guest_session,omitempty"`
	Workspace    bool   `json:"terminal_workspace,omitempty"`
	GuestCredentials
}

func extractTermuxBootstrap(ctx context.Context, zr *zip.Reader, prefix, installedPrefix string) error {
	if err := os.MkdirAll(prefix, 0o755); err != nil {
		return err
	}
	var symlinksRaw string
	const maxUnpacked = 512 << 20
	var unpacked uint64
	for _, f := range zr.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.UncompressedSize64 > maxUnpacked-unpacked {
			return errors.New("Termux bootstrap exceeds unpacked size limit")
		}
		unpacked += f.UncompressedSize64
		if f.Name == "SYMLINKS.txt" {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			b, err := io.ReadAll(io.LimitReader(rc, (1<<20)+1))
			_ = rc.Close()
			if err != nil || len(b) > 1<<20 {
				return errors.New("invalid Termux bootstrap symlink manifest")
			}
			symlinksRaw = string(b)
			continue
		}
		clean := filepath.Clean(f.Name)
		if clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			continue
		}
		target := filepath.Join(prefix, clean)
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := f.Mode()
		if mode == 0 {
			mode = 0o644
		}
		if strings.HasPrefix(clean, "bin/") || strings.HasPrefix(clean, "libexec/") || strings.HasPrefix(clean, "lib/apt/") || strings.HasSuffix(clean, ".so") || strings.Contains(clean, ".so.") {
			mode = 0o755
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		closeErr := out.Close()
		_ = rc.Close()
		if err := errors.Join(copyErr, closeErr); err != nil {
			return err
		}
	}

	root, err := os.OpenRoot(prefix)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, line := range strings.Split(symlinksRaw, "\n") {
		if err := ctx.Err(); err != nil {
			return err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "←", 2)
		if len(parts) != 2 {
			continue
		}
		oldname := strings.ReplaceAll(strings.TrimSpace(parts[0]), "/data/data/com.termux/files/usr", installedPrefix)
		relLink := filepath.Clean(strings.TrimSpace(parts[1]))
		if oldname == "" || relLink == "." || strings.HasPrefix(relLink, "..") || filepath.IsAbs(relLink) {
			continue
		}
		if err := root.MkdirAll(filepath.Dir(relLink), 0o755); err != nil {
			return err
		}
		if err := root.Symlink(oldname, relLink); err != nil {
			return err
		}
	}
	return nil
}

type termuxAdaptContext struct {
	AppRoot  string
	AppPkg   string
	TermRoot string
	Prefix   string
	Home     string
	CacheDir string
	AdaptSo  string
}

// androidAppDataDir returns the app's data folder for an Android state
// directory (<data>/files/covey). For the primary user it is spelled
// /data/data/<package>, the form compiled into Termux's packages
// (/data/user/0 is a link to /data/data).
func androidAppDataDir(stateDir string) string {
	dir := filepath.Dir(filepath.Dir(filepath.Clean(stateDir)))
	if pkg, ok := strings.CutPrefix(dir, "/data/user/0/"); ok && pkg != "" && !strings.Contains(pkg, "/") {
		return "/data/data/" + pkg
	}
	return dir
}

// androidTermuxDirs returns the built-in Termux's folders on Android. Covey
// installs as com.termux (docs/WHY_COM_TERMUX.md), so they are Termux's own:
// <data>/files/usr, <data>/files/home and <data>/cache, the paths compiled
// into every Termux package. termRoot is the app data folder.
func androidTermuxDirs(stateDir string) (termRoot, prefix, home, cacheDir string) {
	data := androidAppDataDir(stateDir)
	return data, filepath.Join(data, "files", "usr"), filepath.Join(data, "files", "home"), filepath.Join(data, "cache")
}

func resolveTermuxAdaptContext(stateDir, cliBin, termRoot, prefix, home, cacheDir string) termuxAdaptContext {
	appRoot := filepath.Clean(termRoot)
	appPkg := strings.TrimSpace(os.Getenv("COVEY_APP_PACKAGE"))
	if strings.Contains(appPkg, "/") {
		appPkg = "" // the agent receives the APK path in this variable
	}
	if appPkg == "" {
		base := filepath.Base(appRoot)
		if strings.Contains(base, ".") {
			appPkg = base
		}
	}
	adaptSo := ""
	var candidates []string
	if nativeDir := strings.TrimSpace(os.Getenv("COVEY_NATIVE_LIB_DIR")); nativeDir != "" {
		candidates = append(candidates, filepath.Join(nativeDir, "libcovey_termux_adapt.so"))
	}
	if cliBin != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(cliBin), "libcovey_termux_adapt.so"))
	}
	if inherited := os.Getenv("COVEY_TERMUX_ADAPT_SO"); filepath.IsAbs(inherited) {
		candidates = append(candidates, inherited)
	}
	candidates = append(candidates, filepath.Join(prefix, "lib", "libcovey_termux_adapt.so"))
	for _, cand := range candidates {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			adaptSo = cand
			break
		}
	}
	if adaptSo != "" {
		adaptSo = stableTermuxAdapter(termRoot, adaptSo)
	}
	return termuxAdaptContext{
		AppRoot:  appRoot,
		AppPkg:   appPkg,
		TermRoot: termRoot,
		Prefix:   prefix,
		Home:     home,
		CacheDir: cacheDir,
		AdaptSo:  adaptSo,
	}
}

// stableTermuxAdapter copies the LD_PRELOAD adapter from the APK's native
// library directory, whose path changes on every app update, to a fixed path
// in the app's files. Shells and tmux servers that outlive an update keep a
// path that still exists. The copy is replaced atomically, so running
// processes keep their mapped version. On failure the source path is used.
func stableTermuxAdapter(termRoot, source string) string {
	// Not <data>/lib: Android links that to the APK's native libraries.
	dir := filepath.Join(termRoot, "files", "covey-lib")
	stable := filepath.Join(dir, "libcovey_termux_adapt.so")
	if filepath.Clean(source) == stable {
		return stable
	}
	want, err := os.ReadFile(source)
	if err != nil || len(want) == 0 {
		return source
	}
	if have, err := os.ReadFile(stable); err == nil && bytes.Equal(have, want) {
		return stable
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return source
	}
	tmp, err := os.CreateTemp(dir, ".libcovey_termux_adapt-*.so")
	if err != nil {
		return source
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.Write(want)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Chmod(tmp.Name(), 0o755) != nil || os.Rename(tmp.Name(), stable) != nil {
		return source
	}
	return stable
}

func parseConfiguredSentinel(path string) (prefix, home, cacheDir, pkg, cli string, ok bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", "", "", "", "", false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, found := strings.Cut(strings.TrimSpace(line), "=")
		if !found {
			continue
		}
		switch k {
		case "prefix":
			prefix = v
		case "home":
			home = v
		case "cache":
			cacheDir = v
		case "pkg":
			pkg = v
		case "cli":
			cli = v
		}
	}
	return prefix, home, cacheDir, pkg, cli, prefix != "" && home != ""
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func termuxFishAdapterBlock(adapter string) string {
	return fmt.Sprintf(`if not set -q COVEY_TERMUX_ADAPT_SO; or not test -r "$COVEY_TERMUX_ADAPT_SO"
    set -gx COVEY_TERMUX_ADAPT_SO %q
end
if test -r "$COVEY_TERMUX_ADAPT_SO"
    set -gx LD_PRELOAD "$COVEY_TERMUX_ADAPT_SO"
end
`, adapter)
}

func refreshTermuxFishConfig(path string, existing []byte, adapter string) error {
	original := string(existing)
	updated := strings.ReplaceAll(original, `set -gx APT_CONFIG "$PREFIX/etc/apt/apt.conf"`, `set -gx APT_CONFIG "$PREFIX/etc/covey/apt.conf"`)
	if strings.HasPrefix(updated, "# Covey integrated Terminal") {
		updated = strings.ReplaceAll(updated,
			fmt.Sprintf("set -gx LD_LIBRARY_PATH %q", termuxSystemLibDir()+":$PREFIX/lib"),
			fmt.Sprintf("set -gx LD_LIBRARY_PATH %q", termuxLDLibraryPath("$PREFIX")))
		updated = strings.ReplaceAll(updated, "if command -q fastfetch", `if test -x "$PREFIX/bin/fastfetch"`)
		updated = refreshFastfetchCommand(updated, "            ")
	}
	if strings.HasPrefix(updated, "# Covey integrated Terminal") && adapter != "" {
		lines := strings.SplitAfter(updated, "\n")
		for i, line := range lines {
			if strings.HasPrefix(line, "    set -gx COVEY_TERMUX_ADAPT_SO ") {
				lines[i] = fmt.Sprintf("    set -gx COVEY_TERMUX_ADAPT_SO %q\n", adapter)
				break
			}
			if strings.HasPrefix(line, "set -gx LD_PRELOAD ") &&
				i+1 < len(lines) && strings.HasPrefix(lines[i+1], "set -gx COVEY_TERMUX_ADAPT_SO ") {
				lines[i], lines[i+1] = termuxFishAdapterBlock(adapter), ""
				break
			}
		}
		updated = strings.Join(lines, "")
	}
	if updated == original {
		return nil
	}
	return writeTermuxConfig(path, []byte(updated), 0o644)
}

func refreshTmuxAdapter(config, adapter string) string {
	for _, name := range []string{"LD_PRELOAD", "COVEY_TERMUX_ADAPT_SO"} {
		prefix := "set-environment -g " + name + " "
		lines := strings.SplitAfter(config, "\n")
		for index, line := range lines {
			if !strings.HasPrefix(line, prefix) {
				continue
			}
			lines[index] = ""
			if adapter != "" {
				lines[index] = prefix + fmt.Sprintf("%q\n", adapter)
			}
		}
		config = strings.Join(lines, "")
	}
	return config
}

// Keep the marker version in sync with TermuxBootstrap on Android.
const termuxConfiguredMarker = ".covey-configured-v6"

func previousTermuxConfiguration(prefix string) (oldPrefix, home, cacheDir, pkg, cli string, ok bool) {
	for _, marker := range []string{".covey-configured-v5", ".covey-configured-v4"} {
		oldPrefix, home, cacheDir, pkg, cli, ok = parseConfiguredSentinel(filepath.Join(prefix, marker))
		if ok {
			break
		}
	}
	return
}

func configureTermuxPrefix(stateDir, cliBin, termRoot, prefix, home, cacheDir string) error {
	_ = os.MkdirAll(filepath.Join(home, ".config", "fish", "conf.d"), 0o755)
	_ = os.MkdirAll(filepath.Join(home, ".local", "bin"), 0o755)
	_ = os.MkdirAll(filepath.Join(home, ".termux"), 0o755)
	_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	_ = os.MkdirAll(filepath.Join(prefix, "bin"), 0o755)
	_ = os.MkdirAll(filepath.Join(prefix, "etc", "ssh"), 0o755)
	_ = os.MkdirAll(filepath.Join(prefix, "var", "empty"), 0o755)
	_ = os.MkdirAll(filepath.Join(prefix, "var", "run"), 0o755)

	ctx := resolveTermuxAdaptContext(stateDir, cliBin, termRoot, prefix, home, cacheDir)
	sentinel := filepath.Join(prefix, termuxConfiguredMarker)
	prevPrefix, prevHome, prevCache, prevPkg, prevCLI, current := parseConfiguredSentinel(sentinel)
	if !current {
		prevPrefix, prevHome, prevCache, prevPkg, prevCLI, _ = previousTermuxConfiguration(prefix)
	}
	pathChanged := prevPrefix != prefix || prevHome != home || prevCache != cacheDir || (ctx.AppPkg != "" && prevPkg != ctx.AppPkg)

	tailnetSock := filepath.Join(stateDir, "tailnet", "control.sock")

	// Install shared tsnet / tailscale CLI wrappers that talk directly to Covey's shared tsnet sidecar.
	// Clear Termux LD_LIBRARY_PATH and LD_PRELOAD so Android's dynamic linker loads /system/lib64 for covey-core.
	tsnetScript := fmt.Sprintf(`#!/system/bin/sh
unset LD_LIBRARY_PATH LD_PRELOAD
STATE=${COVEY_STATE:-%q}
FALLBACK_CLI=%q
CLI=${COVEY_CLI:-$FALLBACK_CLI}
if [ ! -x "$CLI" ]; then
  CLI="$FALLBACK_CLI"
fi
if [ ! -x "$CLI" ]; then
  for cand in "$STATE"/hotbin/cli_*.bin; do
    if [ -x "$cand" ]; then
      CLI="$cand"
    fi
  done
fi
SOCK=${COVEY_TAILNET_SOCKET:-%q}
CMD=${1:-status}
case "$CMD" in
  proxy|nc|dial)
    shift
    exec "$CLI" --state "$STATE" --tailnet-socket "$SOCK" tsnet-proxy "$@"
    ;;
  match-host|match)
    shift
    exec "$CLI" --state "$STATE" --tailnet-socket "$SOCK" tsnet-match "$@"
    ;;
  agent-ssh-match|agent-ssh-proxy)
    shift
    exec "$CLI" --state "$STATE" --tailnet-socket "$SOCK" "$CMD" "$@"
    ;;
  ping|probe)
    shift
    exec "$CLI" --state "$STATE" --tailnet-socket "$SOCK" tailnet probe "$@"
    ;;
  ip|ips)
    exec "$CLI" --state "$STATE" --tailnet-socket "$SOCK" tailnet status
    ;;
  status|login|logout|stop)
    shift
    exec "$CLI" --state "$STATE" --tailnet-socket "$SOCK" tailnet "$CMD" "$@"
    ;;
  *)
    exec "$CLI" --state "$STATE" --tailnet-socket "$SOCK" tailnet "$@"
    ;;
esac
`, stateDir, cliBin, tailnetSock)
	tsnetBin := filepath.Join(prefix, "bin", "tsnet")
	_ = os.WriteFile(tsnetBin, []byte(tsnetScript), 0o755)
	tailscaleBin := filepath.Join(prefix, "bin", "tailscale")
	_ = os.WriteFile(tailscaleBin, []byte(tsnetScript), 0o755)

	// `covey …` runs Covey's CLI on this app's state, for example `covey notify` from an agent hook.
	coveyScript := fmt.Sprintf(`#!/system/bin/sh
# covey-cli-wrapper (managed by Covey)
unset LD_LIBRARY_PATH LD_PRELOAD
STATE=${COVEY_STATE:-%q}
FALLBACK_CLI=%q
CLI=${COVEY_CLI:-$FALLBACK_CLI}
if [ ! -x "$CLI" ]; then
  CLI="$FALLBACK_CLI"
fi
exec "$CLI" --state "$STATE" "$@"
`, stateDir, cliBin)
	_ = os.WriteFile(filepath.Join(prefix, "bin", "covey"), []byte(coveyScript), 0o755)

	// `shudo COMMAND` runs COMMAND as Android's shell user through the Covey app's Shizuku or root access.
	shudoScript := fmt.Sprintf(`#!/system/bin/sh
# covey-shudo-wrapper (managed by Covey)
exec %q shell-user -- "$@"
`, filepath.Join(prefix, "bin", "covey"))
	_ = os.WriteFile(filepath.Join(prefix, "bin", "shudo"), []byte(shudoScript), 0o755)

	// Install package-adaptive sudo and tsu wrappers that preserve the current app's $PREFIX, $HOME, and LD_PRELOAD across Android su.
	installTermuxRootWrappers(ctx)

	// Configure shared OpenSSH client/server; only run Termux sshd on 127.0.0.1:8022 when explicitly enabled.
	if err := configureTermuxSSH(stateDir, cliBin, termRoot, prefix, home, tsnetBin, pathChanged || prevCLI != cliBin); err != nil {
		return err
	}

	// Configure ~/.tmux.conf ported from laptop ~/.tmux.conf for Android touchscreen ergonomics.
	tmuxCfgPath := filepath.Join(home, ".tmux.conf")
	fishBin := filepath.Join(prefix, "bin", "fish")
	bashBin := filepath.Join(prefix, "bin", "bash")
	defaultShell := "/system/bin/sh"
	defaultCmd := "/system/bin/sh -l"
	if isExecutableFile(fishBin) {
		defaultShell = fishBin
		defaultCmd = fishBin + " -l"
	} else if isExecutableFile(bashBin) {
		defaultShell = bashBin
		defaultCmd = bashBin + " -l"
	}
	tmpDir := filepath.Join(prefix, "tmp")
	ldPreloadLine := ""
	fishLdPreloadLine := ""
	if ctx.AdaptSo != "" {
		ldPreloadLine = fmt.Sprintf("set-environment -g LD_PRELOAD %q\nset-environment -g COVEY_TERMUX_ADAPT_SO %q\n", ctx.AdaptSo, ctx.AdaptSo)
		fishLdPreloadLine = termuxFishAdapterBlock(ctx.AdaptSo)
	}
	existingTmux, tmuxErr := os.ReadFile(tmuxCfgPath)
	expectedDefaultShellLine := fmt.Sprintf("set -g default-shell %q", defaultShell)
	if os.IsNotExist(tmuxErr) || pathChanged || !strings.Contains(string(existingTmux), "COVEY_TMUX_V9") || !strings.Contains(string(existingTmux), expectedDefaultShellLine) || !strings.Contains(string(existingTmux), "STARSHIP_CONFIG") {
		tmuxCfg := fmt.Sprintf(`# COVEY_TMUX_V9 (ported from laptop ~/.tmux.conf for Android touchscreen)
# -------------------------------------------------------------------
# 0. Covey / Termux Environment Propagation
# -------------------------------------------------------------------
set -g default-shell %q
set -g default-command %q
set-environment -g PREFIX %q
set-environment -g HOME %q
set-environment -g STARSHIP_CONFIG "%s/.config/starship.toml"
set-environment -g TMPDIR %q
set-environment -g TMUX_TMPDIR %q
set-environment -g TERMINFO "%s/share/terminfo"
set-environment -g LD_LIBRARY_PATH %q
%sset-environment -g TERMUX_CACHE_DIR %q
set-environment -g TERMUX__CACHE_DIR %q
set-environment -g TERMUX__PREFIX %q
set-environment -g TERMUX__HOME %q
set-environment -g TERMUX__ROOTFS %q
set-environment -g TERMUX_APP__DATA_DIR %q
set-environment -g TERMUX_APP__PACKAGE_NAME %q
set-environment -g APT_CONFIG %q
set-environment -g DPKG_ADMINDIR "%s/var/lib/dpkg"
set-environment -g SSL_CERT_FILE "%s/etc/tls/cert.pem"
set-environment -g CURL_CA_BUNDLE "%s/etc/tls/cert.pem"
set-environment -g PKG_CONFIG_PATH "%s/lib/pkgconfig:%s/share/pkgconfig"
set-environment -g XDG_CONFIG_HOME "%s/.config"
set-environment -g XDG_DATA_HOME "%s/.local/share"
set-environment -g XDG_CACHE_HOME %q
set-environment -g COVEY_STATE %q
set-environment -g COVEY_TAILNET_SOCKET %q
set-environment -g PATH "%s/.local/bin:%s/bin:/system/bin"

# -------------------------------------------------------------------
# 1. Terminal Performance, Colors & OSC 52 Bridge (xterm3)
# -------------------------------------------------------------------
set -g default-terminal "tmux-256color"
set -as terminal-features ",*:RGB:clipboard"
set -as terminal-overrides ",xterm*:Ms=\\E]52;%%p1%%s;%%p2%%s\\007"
set -s escape-time 0
set -g history-limit 50000
set -g base-index 1
setw -g pane-base-index 1
set -g renumber-windows on

# -------------------------------------------------------------------
# 1b. Status Bar: the laptop's window list, compact for a phone
# -------------------------------------------------------------------
# Same layout as the laptop's tmux bar under Alacritty: no left part, one tab per window
# ("<agent icon> <topic or directory>"), the current tab bold with a ▍ marker. Only text
# colours are set, as ANSI names, so it follows Covey's terminal theme; names are cut short
# and the right part is left empty to keep the bar to one short line.
set -g status on
set -g status-position bottom
set -g status-interval 5
set -g status-style 'fg=brightblack,bg=default'
set -g message-style 'fg=magenta,bg=default'
set -g message-command-style 'fg=magenta,bg=default'
set -g status-left-length 0
set -g status-left ''
set -g status-right-length 0
set -g status-right ''
set -g window-status-style 'default'
set -g window-status-current-style 'default'
set -g window-status-bell-style 'fg=yellow,bold'
set -g window-status-activity-style 'default'
set -g window-status-separator '#[fg=brightblack]│'
set -g window-status-format '#{?#{@agent_icon},#[#{@agent_icon_style}]#{@agent_icon} ,}#[#{?#{@agent_style},#{@agent_style},fg=brightblack}]#{=12:#{?#{@agent_label},#{@agent_label},#{b:pane_current_path}}}#[default]'
set -g window-status-current-format '#[fg=magenta,bold]▍#{?#{@agent_icon},#[#{@agent_icon_style}]#{@agent_icon} ,}#{=16:#{?#{@agent_label_cur},#{@agent_label_cur},#{b:pane_current_path}}}#[default]'

# -------------------------------------------------------------------
# 2. Touchscreen Ergonomics & Smooth Finger Scrolling
# -------------------------------------------------------------------
set -g mouse on

# Prevent accidental screen slides from triggering yellow copy-mode selection.
# Finger slides scroll via wheel events; use Prefix+[ (or Alt+v / Command Palette) to enter selection mode.
unbind-key -T root MouseDrag1Pane
unbind-key -T copy-mode-vi MouseDrag1Pane
unbind-key -T copy-mode-vi MouseDragEnd1Pane
bind-key -T root MouseDrag1Pane if-shell -F "#{||:#{pane_in_mode},#{mouse_any_flag}}" "send-keys -M" ""
bind-key -T copy-mode-vi MouseDown1Pane select-pane \; send-keys -X clear-selection
bind-key -T copy-mode-vi DoubleClick1Pane select-pane \; send-keys -X select-word \; send-keys -X copy-pipe-no-clear
bind-key -T copy-mode-vi TripleClick1Pane select-pane \; send-keys -X select-line \; send-keys -X copy-pipe-no-clear

# Smooth finger scrolling (2 lines per touch scroll tick instead of desktop wheel's 5)
bind-key -T copy-mode-vi WheelUpPane select-pane \; send-keys -X -N 2 scroll-up
bind-key -T copy-mode-vi WheelDownPane select-pane \; send-keys -X -N 2 scroll-down

# -------------------------------------------------------------------
# 3. Modal Selection & Clipboard (Local + SSH via OSC 52)
# -------------------------------------------------------------------
setw -g mode-keys vi
set -s set-clipboard on

# Selection activation & bindings (Prefix+[ or Alt+v enters copy-mode; v/V/C-v select; y yanks)
bind-key -n M-v copy-mode
bind-key Space copy-mode
bind-key -T copy-mode-vi v send-keys -X begin-selection
bind-key -T copy-mode-vi x send-keys -X select-line
bind-key -T copy-mode-vi V send-keys -X select-line
bind-key -T copy-mode-vi C-v send-keys -X rectangle-toggle
bind-key -T copy-mode-vi \; send-keys -X clear-selection

# Yanking
bind-key -T copy-mode-vi y send-keys -X copy-pipe-and-cancel

# Window navigation & pasting
bind-key p previous-window
bind-key n next-window
bind-key ] paste-buffer -p

# Exit / Cancel copy mode
bind-key -T copy-mode-vi Escape send-keys -X cancel
bind-key -T copy-mode-vi q send-keys -X cancel

# -------------------------------------------------------------------
# 4. Helix-Style 'goto' (g) Key Table
# -------------------------------------------------------------------
bind-key -T copy-mode-vi g switch-client -T helix-goto

bind-key -T helix-goto g send-keys -X history-top
bind-key -T helix-goto e send-keys -X history-bottom
bind-key -T helix-goto h send-keys -X start-of-line
bind-key -T helix-goto l send-keys -X end-of-line
bind-key -T helix-goto s send-keys -X back-to-indentation
bind-key -T helix-goto Escape switch-client -T copy-mode-vi

# -------------------------------------------------------------------
# Floating Scratchpad Popup (Zellij style)
# -------------------------------------------------------------------
# Prefix + f opens a persistent floating terminal popup
bind-key f display-popup -w 85%% -h 85%% -E "tmux new-session -A -s scratch"

# Forward terminal BEL from every pane/window to attached terminals.
set -g bell-action any
set -g visual-bell off
setw -g monitor-bell on
`, defaultShell, defaultCmd, prefix, home, home, tmpDir, tmpDir, prefix, termuxLDLibraryPath(prefix), ldPreloadLine,
			cacheDir, cacheDir, prefix, home, filepath.Join(termRoot, "files"), ctx.AppRoot, ctx.AppPkg,
			termuxAPTConfig(prefix), prefix, prefix, prefix, prefix, prefix, home, home, cacheDir, stateDir, tailnetSock, home, prefix)
		_ = os.WriteFile(tmuxCfgPath, []byte(tmuxCfg), 0o644)
	} else {
		oldLine := fmt.Sprintf("set-environment -g APT_CONFIG %q", filepath.Join(prefix, "etc", "apt", "apt.conf"))
		newLine := fmt.Sprintf("set-environment -g APT_CONFIG %q", termuxAPTConfig(prefix))
		updated := strings.ReplaceAll(string(existingTmux), oldLine, newLine)
		if strings.HasPrefix(updated, "# COVEY_TMUX_V9") {
			updated = strings.ReplaceAll(updated,
				fmt.Sprintf("set-environment -g LD_LIBRARY_PATH %q", termuxSystemLibDir()+":"+filepath.Join(prefix, "lib")),
				fmt.Sprintf("set-environment -g LD_LIBRARY_PATH %q", termuxLDLibraryPath(prefix)))
			updated = refreshTmuxAdapter(updated, ctx.AdaptSo)
		}
		if updated != string(existingTmux) {
			if err := writeTermuxConfig(tmuxCfgPath, []byte(updated), 0o644); err != nil {
				return err
			}
		}
	}

	if err := installTermuxFastfetchLauncher(prefix, home); err != nil {
		return fmt.Errorf("configure fastfetch launcher: %w", err)
	}
	if err := configureTermuxShellExperience(prefix, home); err != nil {
		return err
	}

	fishCfg := filepath.Join(home, ".config", "fish", "config.fish")
	existingFish, fishErr := os.ReadFile(fishCfg)
	if os.IsNotExist(fishErr) || pathChanged || strings.Contains(string(existingFish), "# Commands to run in interactive sessions can go here") || !strings.Contains(string(existingFish), "TMUX_TMPDIR") || !strings.Contains(string(existingFish), "if not set -q COVEY_CLI") || !strings.Contains(string(existingFish), "TERMUX_APP__PACKAGE_NAME") || (strings.HasPrefix(string(existingFish), "# Covey integrated Terminal") && !strings.Contains(string(existingFish), "COVEY_FISH_V3")) {
		cfg := fmt.Sprintf(`# Covey integrated Terminal (COVEY_FISH_V3: fish + starship + tmux + Nerd Fonts + shared tsnet & OpenSSH)
set -gx PREFIX %q
set -gx HOME %q
set -gx TMPDIR %q
set -gx TMUX_TMPDIR %q
set -gx TERMINFO "$PREFIX/share/terminfo"
set -gx SHELL "$PREFIX/bin/fish"
set -gx LD_LIBRARY_PATH %q
%sset -gx TERMUX_CACHE_DIR %q
set -gx TERMUX__CACHE_DIR %q
set -gx TERMUX__PREFIX "$PREFIX"
set -gx TERMUX__HOME "$HOME"
set -gx TERMUX__ROOTFS %q
set -gx TERMUX_APP__DATA_DIR %q
set -gx TERMUX_APP__PACKAGE_NAME %q
set -gx APT_CONFIG "$PREFIX/etc/covey/apt.conf"
set -gx DPKG_ADMINDIR "$PREFIX/var/lib/dpkg"
set -gx SSL_CERT_FILE "$PREFIX/etc/tls/cert.pem"
set -gx CURL_CA_BUNDLE "$PREFIX/etc/tls/cert.pem"
set -gx PKG_CONFIG_PATH "$PREFIX/lib/pkgconfig:$PREFIX/share/pkgconfig"
set -gx XDG_CONFIG_HOME "$HOME/.config"
set -gx XDG_DATA_HOME "$HOME/.local/share"
set -gx XDG_CACHE_HOME %q
set -gx STARSHIP_CONFIG "$HOME/.config/starship.toml"
set -gx COVEY_STATE %q
if not set -q COVEY_CLI
    set -gx COVEY_CLI %q
end
set -gx COVEY_TAILNET_SOCKET %q
set -gx fish_greeting ""

if not contains "$HOME/.local/bin" $PATH
    set -gx PATH "$HOME/.local/bin" $PATH
end
if not contains "$PREFIX/bin" $PATH
    set -gx PATH "$PREFIX/bin" /system/bin $PATH
end

if status is-interactive
    set -g fish_color_command cyan --bold
    set -g fish_color_param normal
    set -g fish_color_error red --bold
    set -g fish_color_autosuggestion brblack

    alias ll "ls -lh"
    alias la "ls -lha"
    alias cls "clear"

    if test -x "$PREFIX/bin/fastfetch"
        if test -f "$HOME/.config/fastfetch/config.jsonc"
            "$PREFIX/bin/covey-fastfetch" --config "$HOME/.config/fastfetch/config.jsonc"
        else
            "$PREFIX/bin/covey-fastfetch"
        end
    end
    if command -q starship
        starship init fish | source
    end
    if command -q zoxide
        zoxide init fish | source
    end
end

if not command -q starship
    function fish_prompt
        set -l last_status $status
        set -l cwd (prompt_pwd)
        set_color --bold cyan
        printf "\uf120 %%s" $cwd
        if test $last_status -ne 0
            set_color --bold red
            printf " [%%d]" $last_status
        end
        set_color --bold brgreen
        printf " ❯ "
        set_color normal
    end
end
`, prefix, home, tmpDir, tmpDir, termuxLDLibraryPath("$PREFIX"), fishLdPreloadLine, cacheDir, cacheDir, filepath.Join(termRoot, "files"), ctx.AppRoot, ctx.AppPkg, cacheDir, stateDir, cliBin, tailnetSock)
		_ = os.WriteFile(fishCfg, []byte(cfg), 0o644)
	} else if fishErr == nil {
		if err := refreshTermuxFishConfig(fishCfg, existingFish, ctx.AdaptSo); err != nil {
			return err
		}
	}

	if err := configureTermuxAPT(stateDir, cliBin, ctx); err != nil {
		return err
	}
	if current && !pathChanged && prevCLI == cliBin {
		return nil
	}
	if pathChanged {
		adaptTermuxInstallation(ctx, prevPrefix, prevHome, prevCache)
	}
	sentinelContent := fmt.Sprintf("prefix=%s\nhome=%s\ncache=%s\npkg=%s\ncli=%s\n", prefix, home, cacheDir, ctx.AppPkg, cliBin)
	return writeTermuxConfig(sentinel, []byte(sentinelContent), 0o644)
}

func installTermuxRootWrappers(ctx termuxAdaptContext) {
	localBin := filepath.Join(ctx.Home, ".local", "bin")
	_ = os.MkdirAll(localBin, 0o755)
	wrapper := fmt.Sprintf(`#!/system/bin/sh
# Covey adaptive sudo/tsu wrapper for non-com.termux package names.
set -u

TARGET_USER="root"
PRESERVE_HOME=1
LOGIN_SHELL=0
INTERACTIVE_SHELL=0
USER_SET=0
SHOW_HELP=0

while [ "$#" -gt 0 ]; do
  case "$1" in
    -h|--help)
      SHOW_HELP=1
      shift
      ;;
    -E|--preserve-env)
      shift
      ;;
    -H|--set-home)
      PRESERVE_HOME=0
      shift
      ;;
    -i|--login)
      LOGIN_SHELL=1
      INTERACTIVE_SHELL=1
      shift
      ;;
    -s|--shell)
      INTERACTIVE_SHELL=1
      shift
      ;;
    -u|--user)
      if [ "$#" -lt 2 ]; then
        echo "sudo: $1 requires a user" >&2
        exit 2
      fi
      TARGET_USER="$2"
      USER_SET=1
      shift
      shift
      ;;
    --user=*)
      TARGET_USER="${1#--user=}"
      USER_SET=1
      shift
      ;;
    --)
      shift
      break
      ;;
    -*)
      echo "sudo: unsupported option $1" >&2
      exit 2
      ;;
    *)
      break
      ;;
  esac
done

if [ "$SHOW_HELP" -eq 1 ]; then
  printf 'Usage: %%s [-E] [-H] [-i] [-s] [-u USER] [--] [COMMAND [ARGS...]]\n' "${0##*/}"
  exit 0
fi

SU_BIN=""
for cand in /debug_ramdisk/su /sbin/su /system/sbin/su /system/bin/su /system/xbin/su /su/bin/su /magisk/.core/bin/su; do
  if [ -x "$cand" ]; then
    SU_BIN="$cand"
    break
  fi
done
if [ -z "$SU_BIN" ]; then
  SU_BIN=$(command -v su 2>/dev/null || true)
fi
if [ -z "$SU_BIN" ]; then
  echo "sudo: su binary not found on this device" >&2
  exit 1
fi

REAL_PREFIX=${TERMUX__PREFIX:-${PREFIX:-%s}}
TERMINAL_HOME=${TERMUX__HOME:-%s}
REAL_HOME=${HOME:-"$TERMINAL_HOME"}
if [ "$PRESERVE_HOME" -eq 0 ]; then
  REAL_HOME=/data/local/tmp
fi
REAL_TMP=${TMPDIR:-"$REAL_PREFIX/tmp"}
REAL_CACHE=${TERMUX_CACHE_DIR:-%s}
REAL_ADAPT=${COVEY_TERMUX_ADAPT_SO:-%s}
REAL_TERM=${TERM:-xterm-256color}
REAL_PWD=$(pwd 2>/dev/null || printf '%%s' "$REAL_HOME")

append_quoted() {
  for value do
    INNER="$INNER '"
    while case "$value" in *"'"*) true;; *) false;; esac; do
      INNER="$INNER${value%%%%\'*}'\"'\"'"
      value=${value#*\'}
    done
    INNER="$INNER$value'"
  done
}

INNER="export"
append_quoted "PREFIX=$REAL_PREFIX" "HOME=$REAL_HOME" "TMPDIR=$REAL_TMP" "TMUX_TMPDIR=$REAL_TMP" \
  "TERMINFO=$REAL_PREFIX/share/terminfo" "TERM=$REAL_TERM" "LD_LIBRARY_PATH=`+termuxLDLibraryPath("$REAL_PREFIX")+`" \
  "TERMUX_CACHE_DIR=$REAL_CACHE" "TERMUX__CACHE_DIR=$REAL_CACHE" "TERMUX__PREFIX=$REAL_PREFIX" \
  "TERMUX__HOME=$TERMINAL_HOME" "TERMUX__ROOTFS=${REAL_PREFIX%%/*}" \
  TERMUX_APP__DATA_DIR=%s TERMUX_APP__PACKAGE_NAME=%s \
  "APT_CONFIG=$REAL_PREFIX/etc/covey/apt.conf" "DPKG_ADMINDIR=$REAL_PREFIX/var/lib/dpkg" \
  "SSL_CERT_FILE=$REAL_PREFIX/etc/tls/cert.pem" "CURL_CA_BUNDLE=$REAL_PREFIX/etc/tls/cert.pem" \
  "PKG_CONFIG_PATH=$REAL_PREFIX/lib/pkgconfig:$REAL_PREFIX/share/pkgconfig" \
  "PATH=$TERMINAL_HOME/.local/bin:$REAL_PREFIX/bin:/system/bin:/system/xbin"
if [ -n "$REAL_ADAPT" ] && [ -r "$REAL_ADAPT" ]; then
  append_quoted "LD_PRELOAD=$REAL_ADAPT" "COVEY_TERMUX_ADAPT_SO=$REAL_ADAPT"
fi
INNER="$INNER; cd"
append_quoted "$REAL_PWD"
INNER="$INNER 2>/dev/null || true; exec"
# Android su starts a clean shell. Replace it with a shell that loaded the
# adapter so the first command path and its shebang can be translated too.
if [ -n "$REAL_ADAPT" ] && [ -r "$REAL_ADAPT" ]; then
  for command_shell in "$REAL_PREFIX/bin/sh" "$REAL_PREFIX/bin/bash"; do
    if [ -x "$command_shell" ]; then
      append_quoted "$command_shell" -c 'exec "$@"' sh
      break
    fi
  done
fi

if [ "$#" -eq 1 ] && [ "$1" = su ]; then
  INTERACTIVE_SHELL=1
  shift
fi
if [ "$#" -eq 0 ]; then
  if [ "$LOGIN_SHELL" -eq 1 ] || [ "$INTERACTIVE_SHELL" -eq 1 ] || [ "${0##*/}" = "tsu" ]; then
    SHELL_BIN=""
    for shc in "$REAL_PREFIX/bin/fish" "$REAL_PREFIX/bin/bash" /system/bin/sh; do
      if [ -x "$shc" ]; then
        SHELL_BIN="$shc"
        break
      fi
    done
    set -- "$SHELL_BIN" -l
  else
    echo "Usage: sudo [OPTIONS] COMMAND [ARGS...]" >&2
    exit 1
  fi
fi
append_quoted "$@"

# Pass user before -c when targeting non-root or explicit user; MagiskSU/KernelSU/APatch default to root (0).
unset LD_PRELOAD LD_LIBRARY_PATH
export PATH=/debug_ramdisk:/sbin:/su/bin:/system/bin:/system/xbin
if [ "$USER_SET" -eq 1 ] && [ "$TARGET_USER" != "root" ] && [ "$TARGET_USER" != "0" ]; then
  exec "$SU_BIN" "$TARGET_USER" -c "$INNER"
fi
exec "$SU_BIN" -c "$INNER"
`, shellSingleQuote(ctx.Prefix), shellSingleQuote(ctx.Home), shellSingleQuote(ctx.CacheDir),
		shellSingleQuote(ctx.AdaptSo), shellSingleQuote(ctx.AppRoot), shellSingleQuote(ctx.AppPkg))
	for _, name := range []string{"sudo", "tsu"} {
		localTarget := filepath.Join(localBin, name)
		existing, err := os.ReadFile(localTarget)
		if os.IsNotExist(err) || strings.Contains(string(existing), "# Covey adaptive sudo/tsu wrapper ") {
			_ = writeTermuxConfig(localTarget, []byte(wrapper), 0o755)
		}
		// Also provide in $PREFIX/bin when not already installed by a Termux package.
		prefixTarget := filepath.Join(ctx.Prefix, "bin", name)
		existing, err = os.ReadFile(prefixTarget)
		if os.IsNotExist(err) || strings.Contains(string(existing), "# Covey adaptive sudo/tsu wrapper ") {
			_ = writeTermuxConfig(prefixTarget, []byte(wrapper), 0o755)
		}
	}
}

func relocateNestedTermuxTree(srcDir, dstDir string) {
	info, err := os.Lstat(srcDir)
	if err != nil || !info.IsDir() {
		return
	}
	src, err := os.OpenRoot(srcDir)
	if err != nil {
		return
	}
	defer src.Close()
	dst, err := os.OpenRoot(dstDir)
	if err != nil {
		return
	}
	defer dst.Close()
	var dirs []string
	_ = filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, werr error) error {
		rel, rerr := filepath.Rel(srcDir, path)
		if werr != nil || rerr != nil {
			return nil
		}
		if d.IsDir() {
			if rel != "." && dst.MkdirAll(rel, 0o755) != nil {
				return filepath.SkipDir
			}
			dirs = append(dirs, path)
			return nil
		}
		parent, name := filepath.Dir(rel), filepath.Base(rel)
		from, err := src.Open(parent)
		if err != nil {
			return nil
		}
		defer from.Close()
		to, err := dst.Open(parent)
		if err != nil {
			return nil
		}
		defer to.Close()
		// Conflicting or failed moves stay in the legacy tree for recovery.
		_ = unix.Renameat2(int(from.Fd()), name, int(to.Fd()), name, unix.RENAME_NOREPLACE)
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = unix.Rmdir(dirs[i])
	}
}

func termuxAPTConfig(prefix string) string {
	return filepath.Join(prefix, "etc", "covey", "apt.conf")
}

func writeTermuxConfig(path string, data []byte, mode fs.FileMode) error {
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, data) {
		return nil
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".covey-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return err
	}
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func configureTermuxAPT(stateDir, cliBin string, ctx termuxAdaptContext) error {
	prefix := ctx.Prefix
	cacheDir := ctx.CacheDir
	aptConf := termuxAPTConfig(prefix)
	for _, dir := range []string{
		filepath.Dir(aptConf),
		filepath.Join(prefix, "etc", "apt", "sources.list.d"),
		filepath.Join(prefix, "etc", "apt", "apt.conf.d"),
		filepath.Join(prefix, "var", "lib", "dpkg", "info"),
		filepath.Join(prefix, "var", "lib", "dpkg", "updates"),
		filepath.Join(prefix, "var", "lib", "apt", "lists", "partial"),
		filepath.Join(prefix, "var", "log", "apt"),
		filepath.Join(cacheDir, "apt", "archives", "partial"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}

	statusFile := filepath.Join(prefix, "var", "lib", "dpkg", "status")
	if _, err := os.Stat(statusFile); os.IsNotExist(err) {
		_ = os.WriteFile(statusFile, []byte(""), 0o644)
	}
	availFile := filepath.Join(prefix, "var", "lib", "dpkg", "available")
	if _, err := os.Stat(availFile); os.IsNotExist(err) {
		_ = os.WriteFile(availFile, []byte(""), 0o644)
	}

	sourcesList := filepath.Join(prefix, "etc", "apt", "sources.list")
	if _, err := os.Stat(sourcesList); os.IsNotExist(err) {
		_ = os.WriteFile(sourcesList, []byte("deb https://mirror.autkin.net/termux/termux-main stable main\n"), 0o644)
	}
	rootList := filepath.Join(prefix, "etc", "apt", "sources.list.d", "root.list")
	if _, err := os.Stat(rootList); os.IsNotExist(err) {
		_ = os.WriteFile(rootList, []byte("deb https://mirror.autkin.net/termux/termux-root root stable\n"), 0o644)
	}

	postInvoke := ""
	if cliBin != "" && stateDir != "" {
		// Android's extracted native library paths can contain '='. Invoke the
		// executable through the hook shell so env(1) cannot parse it as NAME=VALUE.
		command := "unset LD_LIBRARY_PATH LD_PRELOAD; exec " + shellSingleQuote(cliBin) +
			" --state " + shellSingleQuote(stateDir) + " termux-adapt"
		command = strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(command)
		postInvoke = fmt.Sprintf("DPkg::Post-Invoke { \"%s\"; };\n", command)
	}
	aptConfContent := fmt.Sprintf(`Dir "%s";
Dir::State "%s/var/lib/apt";
Dir::State::status "%s/var/lib/dpkg/status";
Dir::Cache "%s/apt";
Dir::Etc "%s/etc/apt";
Dir::Etc::trusted "%s/etc/apt/trusted.gpg";
Dir::Etc::trustedparts "%s/etc/apt/trusted.gpg.d";
Dir::Bin::dpkg "%s/bin/dpkg";
Dir::Bin::gpg "%s/bin/gpgv";
Dir::Bin::apt-key "%s/bin/apt-key";
Dir::Bin::Methods "%s/lib/apt/methods";
Dir::Log "%s/var/log/apt";
DPkg::Path "%s/bin:/system/bin";
Acquire::https::CaInfo "%s/etc/tls/cert.pem";
Acquire::AllowInsecureRepositories "false";
%s`, prefix, prefix, prefix, cacheDir, prefix, prefix, prefix, prefix, prefix, prefix, prefix, prefix, prefix, prefix, postInvoke)
	if err := writeTermuxConfig(aptConf, []byte(aptConfContent), 0o644); err != nil {
		return err
	}
	// Preserve user directives while removing the hook installed by older builds.
	legacy := filepath.Join(prefix, "etc", "apt", "apt.conf")
	if raw, err := os.ReadFile(legacy); err == nil {
		lines := strings.Split(string(raw), "\n")
		kept := lines[:0]
		for _, line := range lines {
			if !strings.HasPrefix(line, `DPkg::Post-Invoke { "env -u LD_LIBRARY_PATH -u LD_PRELOAD `) ||
				!strings.HasSuffix(line, ` termux-adapt || true"; };`) {
				kept = append(kept, line)
			}
		}
		return writeTermuxConfig(legacy, []byte(strings.Join(kept, "\n")), 0o644)
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

func adaptTermuxInstallation(ctx termuxAdaptContext, prevPrefix, prevHome, prevCache string) {
	prefix, home, cacheDir := ctx.Prefix, ctx.Home, ctx.CacheDir
	for _, base := range []string{"/data/data/com.termux", "/data/user/0/com.termux"} {
		relocateNestedTermuxTree(filepath.Join(prefix, strings.TrimPrefix(base, "/"), "files", "usr"), prefix)
		relocateNestedTermuxTree(filepath.Join(prefix, strings.TrimPrefix(base, "/"), "files", "home"), home)
	}

	// Rewrite hardcoded /data/{data,user/0}/com.termux and any previous package paths in symlinks and text files across $PREFIX.
	replacements := [][2]string{
		{"/data/data/com.termux/files/usr", prefix},
		{"/data/user/0/com.termux/files/usr", prefix},
		{"/data/data/com.termux/files/home", home},
		{"/data/user/0/com.termux/files/home", home},
		{"/data/data/com.termux/cache", cacheDir},
		{"/data/user/0/com.termux/cache", cacheDir},
	}
	if prevPrefix != "" && prevPrefix != prefix {
		replacements = append(replacements, [2]string{prevPrefix, prefix})
	}
	if prevHome != "" && prevHome != home {
		replacements = append(replacements, [2]string{prevHome, home})
	}
	if prevCache != "" && prevCache != cacheDir {
		replacements = append(replacements, [2]string{prevCache, cacheDir})
	}

	rewriteString := func(in string) string {
		out := in
		for _, pair := range replacements {
			if pair[0] != "" && pair[0] != pair[1] {
				out = strings.ReplaceAll(out, pair[0], pair[1])
			}
		}
		return out
	}

	for _, sub := range []string{"bin", "libexec", "lib", "etc", "share", "include", "var/lib/dpkg/info"} {
		root := filepath.Join(prefix, sub)
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				if target, lerr := os.Readlink(p); lerr == nil {
					if updated := rewriteString(target); updated != target {
						_ = os.Remove(p)
						_ = os.Symlink(updated, p)
					}
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if sub == "var/lib/dpkg/info" {
				switch filepath.Ext(p) {
				case ".preinst", ".postinst", ".prerm", ".postrm", ".config":
				default:
					return nil
				}
			}
			if p == termuxAPTConfig(prefix) {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil || info.Size() == 0 || info.Size() > 1<<20 {
				return nil
			}
			// Avoid touching binary files outside known text scripts/configs/maintainer files.
			raw, rerr := os.ReadFile(p)
			if rerr != nil || len(raw) == 0 || bytes.HasPrefix(raw, []byte("\x7fELF")) || bytes.IndexByte(raw, 0) >= 0 {
				return nil
			}
			text := string(raw)
			if !strings.Contains(text, "com.termux") && (prevPrefix == "" || !strings.Contains(text, prevPrefix)) && (prevHome == "" || !strings.Contains(text, prevHome)) {
				return nil
			}
			if updated := rewriteString(text); updated != text {
				_ = os.WriteFile(p, []byte(updated), info.Mode())
			}
			return nil
		})
	}
}

// EnsureTermuxAdapted adapts the isolated Termux prefix (including newly installed apt/dpkg packages and sudo/tsu)
// to the current app package name.
func EnsureTermuxAdapted(stateDir, cliBin string) error {
	if strings.TrimSpace(stateDir) == "" {
		return errors.New("state directory required")
	}
	termRoot, prefix, home, cacheDir := androidTermuxDirs(stateDir)
	if st, err := os.Stat(prefix); err != nil || !st.IsDir() {
		return nil
	}
	ctx := resolveTermuxAdaptContext(stateDir, cliBin, termRoot, prefix, home, cacheDir)
	prevPrefix, prevHome, prevCache, _, _, ok := parseConfiguredSentinel(filepath.Join(prefix, termuxConfiguredMarker))
	if !ok {
		prevPrefix, prevHome, prevCache, _, _, _ = previousTermuxConfiguration(prefix)
	}
	adaptTermuxInstallation(ctx, prevPrefix, prevHome, prevCache)
	return configureTermuxPrefix(stateDir, cliBin, termRoot, prefix, home, cacheDir)
}

func patchFixedCString(filePath, oldStr, newStr string) {
	if len(newStr) > len(oldStr) {
		return
	}
	raw, err := os.ReadFile(filePath)
	if err != nil || !bytes.Contains(raw, []byte(oldStr)) {
		return
	}
	padded := make([]byte, len(oldStr))
	copy(padded, []byte(newStr))
	updated := bytes.ReplaceAll(raw, []byte(oldStr), padded)
	if info, stErr := os.Stat(filePath); stErr == nil {
		_ = os.WriteFile(filePath, updated, info.Mode())
	}
}

func configureTermuxSSH(stateDir, cliBin, termRoot, prefix, home, tsnetBin string, forceRewrite bool) error {
	tailnetSock := filepath.Join(stateDir, "tailnet", "control.sock")
	cacheDir := filepath.Join(termRoot, "cache")
	ctx := resolveTermuxAdaptContext(stateDir, cliBin, termRoot, prefix, home, cacheDir)
	_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	_ = os.MkdirAll(filepath.Join(prefix, "etc", "ssh"), 0o755)
	_ = os.MkdirAll(filepath.Join(prefix, "var", "empty"), 0o755)
	_ = os.MkdirAll(filepath.Join(prefix, "var", "run"), 0o755)

	sshClientCfg := filepath.Join(home, ".ssh", "config")
	if existingSSH, err := os.ReadFile(sshClientCfg); os.IsNotExist(err) || forceRewrite || !strings.Contains(string(existingSSH), "COVEY_TSNET_SSH_V5") {
		var preserved []string
		inManaged := false
		bounded := strings.Contains(string(existingSSH), "# END COVEY_TSNET_SSH")
		for _, line := range strings.Split(string(existingSSH), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "# Shared Covey tsnet") || strings.HasPrefix(trimmed, "# COVEY_TSNET_SSH_") {
				inManaged = true
				continue
			}
			if trimmed == "# END COVEY_TSNET_SSH" {
				inManaged = false
				continue
			}
			if inManaged {
				if bounded || trimmed == "" || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") ||
					trimmed == "Host 100.* *.ts.net" || strings.HasPrefix(trimmed, "Host 100.* *.ts.net ") ||
					trimmed == "Host *" || trimmed == "Host db.*" || strings.HasPrefix(trimmed, "Match host ") {
					continue
				}
				inManaged = false
			}
			preserved = append(preserved, line)
		}
		block := fmt.Sprintf(`# COVEY_TSNET_SSH_V5 — Shared Covey agent & tsnet ProxyCommand
Host db.*
    ProxyCommand %q agent-ssh-proxy %%h
    StrictHostKeyChecking accept-new

Match host *,!*.*,!*:*,!localhost exec "%s agent-ssh-match %%h"
    ProxyCommand %q agent-ssh-proxy %%h
    StrictHostKeyChecking accept-new

Host 100.* *.ts.net fd7a:115c:a1e0:*
    ProxyCommand %q proxy %%h %%p

Match host *,!*.*,!*:*,!localhost exec "%s match-host %%h"
    ProxyCommand %q proxy %%h %%p

Host *
    IdentityFile %s/.ssh/id_ed25519
    IdentityFile %s/.ssh/id_rsa
    UserKnownHostsFile %s/.ssh/known_hosts
# END COVEY_TSNET_SSH
`, tsnetBin, tsnetBin, tsnetBin, tsnetBin, tsnetBin, tsnetBin, home, home, home)
		tail := strings.TrimSpace(strings.Join(preserved, "\n"))
		if tail != "" {
			block += "\n" + tail + "\n"
		}
		_ = os.WriteFile(sshClientCfg, []byte(block), 0o600)
	}

	globalSSHConfig := filepath.Join(prefix, "etc", "ssh", "ssh_config")
	if existingGlobal, err := os.ReadFile(globalSSHConfig); os.IsNotExist(err) || forceRewrite || !strings.Contains(string(existingGlobal), "COVEY_TSNET_SSH_V5") {
		globalCfg := fmt.Sprintf("# COVEY_TSNET_SSH_V5\nInclude %q\n", sshClientCfg)
		_ = os.WriteFile(globalSSHConfig, []byte(globalCfg), 0o644)
	}

	coveyShellPreload := fmt.Sprintf(`adapt=%q
adapt="${COVEY_SSH_ADAPT_SO:-$adapt}"
if [ -r "$adapt" ]; then
  export LD_PRELOAD="$adapt"
  export COVEY_TERMUX_ADAPT_SO="$adapt"
fi
`, ctx.AdaptSo)
	coveyShellPath := filepath.Join(prefix, "bin", "covey-ssh-shell")
	coveyShell := fmt.Sprintf(`#!/system/bin/sh
export PREFIX=%q
export HOME=%q
export TMPDIR="%s/tmp"
export TMUX_TMPDIR="%s/tmp"
export TERMINFO="%s/share/terminfo"
export LD_LIBRARY_PATH=%q
%sexport TERMUX_CACHE_DIR=%q
export TERMUX__CACHE_DIR=%q
export TERMUX__PREFIX=%q
export TERMUX__HOME=%q
export TERMUX__ROOTFS=%q
export TERMUX_APP__DATA_DIR=%q
export TERMUX_APP__PACKAGE_NAME=%q
export APT_CONFIG=%q
export DPKG_ADMINDIR="%s/var/lib/dpkg"
export SSL_CERT_FILE="%s/etc/tls/cert.pem"
export CURL_CA_BUNDLE="%s/etc/tls/cert.pem"
export PKG_CONFIG_PATH="%s/lib/pkgconfig:%s/share/pkgconfig"
export XDG_CONFIG_HOME="%s/.config"
export XDG_DATA_HOME="%s/.local/share"
export XDG_CACHE_HOME=%q
export COVEY_STATE=%q
export COVEY_CLI=%q
export COVEY_TAILNET_SOCKET=%q
export PATH="%s/.local/bin:%s/bin:/system/bin"
export TERM="${TERM:-xterm-256color}"
export LANG=en_US.UTF-8
cd "$HOME" || exit 1
SHELL="$PREFIX/bin/fish"
if [ ! -x "$SHELL" ]; then SHELL="$PREFIX/bin/bash"; fi
export SHELL
if [ -n "$SSH_ORIGINAL_COMMAND" ]; then
  case "$SSH_ORIGINAL_COMMAND" in
    */sftp-server*|internal-sftp*)
      exec "%s/libexec/sftp-server"
      ;;
  esac
  exec "$PREFIX/bin/bash" -c "$SSH_ORIGINAL_COMMAND"
fi
exec "$SHELL" -l
`, prefix, home, prefix, prefix, prefix, termuxLDLibraryPath(prefix), coveyShellPreload,
		cacheDir, cacheDir, prefix, home, filepath.Join(termRoot, "files"), ctx.AppRoot, ctx.AppPkg,
		termuxAPTConfig(prefix), prefix, prefix, prefix, prefix, prefix, home, home, cacheDir,
		stateDir, cliBin, tailnetSock, home, prefix, prefix)
	if err := writeTermuxConfig(coveyShellPath, []byte(coveyShell), 0o755); err != nil {
		return err
	}

	sshdCfgPath := filepath.Join(prefix, "etc", "ssh", "sshd_config")

	// Ensure `ssh` in $HOME/.local/bin always applies globalSSHConfig even if OpenSSH is upgraded or appRoot is long.
	localBinDir := filepath.Join(home, ".local", "bin")
	_ = os.MkdirAll(localBinDir, 0o755)
	sshWrapperPath := filepath.Join(localBinDir, "ssh")
	sshWrapper := fmt.Sprintf(`#!/system/bin/sh
CFG=%q
REAL_SSH=%q
HAS_F=0
for arg in "$@"; do
  case "$arg" in
    -F|-F*) HAS_F=1; break ;;
  esac
done
if [ "$HAS_F" -eq 0 ] && [ -r "$CFG" ] && [ -x "$REAL_SSH" ]; then
  exec "$REAL_SSH" -F "$CFG" "$@"
fi
exec "$REAL_SSH" "$@"
`, globalSSHConfig, filepath.Join(prefix, "bin", "ssh"))
	_ = os.WriteFile(sshWrapperPath, []byte(sshWrapper), 0o755)

	// Patch hardcoded /data/data/com.termux paths in OpenSSH binaries using short symlinks in appRoot.
	// Re-check dynamically in case OpenSSH packages were installed or upgraded after initial setup.
	// Installed as com.termux, the compiled-in paths are already right.
	appRoot := filepath.Clean(termRoot)
	native := filepath.Clean(prefix) == "/data/data/com.termux/files/usr"
	linkTargets := map[string]string{
		"s": filepath.Join(prefix, "libexec", "sshd-session"),
		"a": filepath.Join(prefix, "libexec", "sshd-auth"),
		"c": globalSSHConfig,
		"d": sshdCfgPath,
		"m": filepath.Join(prefix, "etc", "ssh", "moduli"),
		"p": filepath.Join(prefix, "var", "run", "sshd.pid"),
	}
	for shortName, dest := range linkTargets {
		if native {
			break
		}
		linkPath := filepath.Join(appRoot, shortName)
		if cur, rErr := os.Readlink(linkPath); rErr != nil || cur != dest {
			_ = os.Remove(linkPath)
			_ = os.Symlink(dest, linkPath)
		}
	}
	replacements := [][2]string{
		{"/data/data/com.termux/files/usr/bin/bash", "/system/bin/sh"},
		{"/data/data/com.termux/files/usr/bin/sh", "/system/bin/sh"},
		{"/data/data/com.termux/files/usr/bin/login", "/system/bin/sh"},
		{"/data/data/com.termux/files/home", "/"},
	}
	if !native && len(appRoot)+2 <= 46 {
		replacements = append(replacements,
			[2]string{"/data/data/com.termux/files/usr/libexec/sshd-session", filepath.Join(appRoot, "s")},
			[2]string{"/data/data/com.termux/files/usr/libexec/sshd-auth", filepath.Join(appRoot, "a")},
			[2]string{"/data/data/com.termux/files/usr/etc/ssh/ssh_config", filepath.Join(appRoot, "c")},
			[2]string{"/data/data/com.termux/files/usr/etc/ssh/sshd_config", filepath.Join(appRoot, "d")},
			[2]string{"/data/data/com.termux/files/usr/etc/ssh/moduli", filepath.Join(appRoot, "m")},
			[2]string{"/data/data/com.termux/files/usr/var/run/sshd.pid", filepath.Join(appRoot, "p")},
		)
	}
	sshBins := []string{
		filepath.Join(prefix, "bin", "ssh"),
		filepath.Join(prefix, "bin", "scp"),
		filepath.Join(prefix, "bin", "sftp"),
		filepath.Join(prefix, "bin", "sshd"),
		filepath.Join(prefix, "libexec", "sshd-session"),
		filepath.Join(prefix, "libexec", "sshd-auth"),
	}
	for _, bin := range sshBins {
		for _, rep := range replacements {
			patchFixedCString(bin, rep[0], rep[1])
		}
	}
	return nil
}

func isOpenSSHEnabled(stateDir string) bool {
	cfgPath := filepath.Join(stateDir, "tailnet", "tsnet-config.json")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return false
	}
	var cfg struct {
		OpenSSHEnabled bool `json:"openssh_enabled"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return false
	}
	return cfg.OpenSSHEnabled
}

func stopTermuxSSHDIfRunning(prefix string) {
	pidPath := filepath.Join(prefix, "var", "run", "sshd.pid")
	raw, err := os.ReadFile(pidPath)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		return
	}
	cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil || !bytes.Contains(cmdline, []byte(filepath.Join(prefix, "bin", "sshd"))) {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	for i := 0; i < 10; i++ {
		time.Sleep(50 * time.Millisecond)
		if err := syscall.Kill(pid, 0); err != nil {
			break
		}
	}
	_ = os.Remove(pidPath)
}

func termuxSSHListenAddress(iface, cidr string) (netip.Addr, error) {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil || !prefix.Addr().IsPrivate() || isTailnetIP(prefix.Addr()) ||
		strings.HasPrefix(iface, "rmnet") || strings.HasPrefix(iface, "wwan") ||
		strings.HasPrefix(iface, "tun") || strings.HasPrefix(iface, "wg") ||
		strings.HasPrefix(iface, "tailscale") {
		return netip.Addr{}, errors.New("select an active LAN link for Termux OpenSSH")
	}
	// Android may deny interface enumeration to the app UID on some builds.
	// Kotlin supplies the selected interface and address from Android's live inventory.
	// Binding to this exact IP also makes OpenSSH reject a vanished address.
	return prefix.Addr(), nil
}

func isTermuxSSHDRunning(prefix string) bool {
	pidPath := filepath.Join(prefix, "var", "run", "sshd.pid")
	raw, err := os.ReadFile(pidPath)
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		return false
	}
	cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil || !bytes.Contains(cmdline, []byte(prefix)) || !bytes.Contains(cmdline, []byte("sshd")) {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

func termuxSSHDConfig(prefix, home string, address netip.Addr) string {
	var keyLines strings.Builder
	for _, k := range []string{"ssh_host_ed25519_key", "ssh_host_rsa_key", "ssh_host_ecdsa_key"} {
		kp := filepath.Join(prefix, "etc", "ssh", k)
		if _, err := os.Stat(kp); err == nil {
			fmt.Fprintf(&keyLines, "HostKey %s\n", kp)
		}
	}
	return fmt.Sprintf(`# Covey managed LAN OpenSSH
Port 8022
ListenAddress %s
StrictModes no
%sAuthorizedKeysFile %s/.ssh/authorized_keys
PasswordAuthentication no
PubkeyAuthentication yes
KbdInteractiveAuthentication no
PidFile %s/var/run/sshd.pid
Subsystem sftp %s/libexec/sftp-server
ForceCommand %s/bin/covey-ssh-shell
`, address, keyLines.String(), home, prefix, prefix, prefix)
}

func EnsureTermuxSSHWithMode(stateDir, cliBin string, enableSSHD *bool, iface, cidr string) error {
	if runtime.GOOS != "android" {
		return nil
	}
	termRoot, prefix, home, cacheDir := androidTermuxDirs(stateDir)
	wantSSHD := isOpenSSHEnabled(stateDir)
	if enableSSHD != nil {
		wantSSHD = *enableSSHD
	}
	if !wantSSHD || iface == "" || cidr == "" {
		stopTermuxSSHDIfRunning(prefix)
		return nil
	}
	address, err := termuxSSHListenAddress(iface, cidr)
	if err != nil {
		stopTermuxSSHDIfRunning(prefix)
		return err
	}
	sshdBin := filepath.Join(prefix, "bin", "sshd")
	if !termuxBasePresent(prefix) || !isExecutableFile(sshdBin) ||
		!isExecutableFile(filepath.Join(prefix, "bin", "covey-ssh-shell")) {
		return errors.New("set up OpenSSH in Networks first")
	}
	configPath := filepath.Join(prefix, "etc", "ssh", "covey_sshd_config")
	config := termuxSSHDConfig(prefix, home, address)
	if existing, err := os.ReadFile(configPath); err != nil || string(existing) != config {
		stopTermuxSSHDIfRunning(prefix)
		if err := writeTermuxConfig(configPath, []byte(config), 0600); err != nil {
			return err
		}
	}
	if isTermuxSSHDRunning(prefix) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sshdBin, "-f", configPath)
	adapt := resolveTermuxAdaptContext(stateDir, cliBin, termRoot, prefix, home, cacheDir)
	cmd.Env = []string{
		"HOME=" + home,
		"PREFIX=" + prefix,
		"TMPDIR=" + filepath.Join(prefix, "tmp"),
		"LD_LIBRARY_PATH=" + termuxLDLibraryPath(prefix),
		"PATH=" + filepath.Join(prefix, "bin") + ":/system/bin",
		"COVEY_TERMUX_SSH_ALIAS=1",
	}
	if adapt.AdaptSo != "" {
		cmd.Env = append(cmd.Env, "LD_PRELOAD="+adapt.AdaptSo, "COVEY_TERMUX_ADAPT_SO="+adapt.AdaptSo)
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("start LAN OpenSSH on %s: %w", address, err)
	}
	if !isTermuxSSHDRunning(prefix) {
		return fmt.Errorf("LAN OpenSSH could not listen on %s", address)
	}
	return nil
}

func PrepareLocalTerminalEnvironment(stateDir, requestedShell string) (shellPath string, shellArgs []string, homeDir string, env []string, err error) {
	if runtime.GOOS == "android" {
		termRoot, prefix, home, cacheDir := androidTermuxDirs(stateDir)
		tmpDir := filepath.Join(prefix, "tmp")

		_ = os.MkdirAll(prefix, 0o755)
		_ = os.MkdirAll(home, 0o755)
		_ = os.MkdirAll(tmpDir, 0o755)
		_ = os.MkdirAll(cacheDir, 0o755)

		if !termuxBasePresent(prefix) {
			return "/system/bin/sh", nil, home, []string{"HOME=" + home, "PATH=/system/bin", "TERM=xterm-256color"}, nil
		}
		cliBin, _ := os.Executable()
		if cliBin == "" {
			cliBin = filepath.Join(stateDir, "hotbin", "cli.bin")
		}
		tailnetSock := filepath.Join(stateDir, "tailnet", "control.sock")
		if err := configureTermuxPrefix(stateDir, cliBin, termRoot, prefix, home, cacheDir); err != nil {
			return "", nil, "", nil, fmt.Errorf("configure Termux prefix: %w", err)
		}
		ctx := resolveTermuxAdaptContext(stateDir, cliBin, termRoot, prefix, home, cacheDir)

		fishBin := filepath.Join(prefix, "bin", "fish")
		tmuxBin := filepath.Join(prefix, "bin", "tmux")
		tmuxConf := filepath.Join(home, ".tmux.conf")

		env = []string{
			"HOME=" + home,
			"PREFIX=" + prefix,
			"TMPDIR=" + tmpDir,
			"TMUX_TMPDIR=" + tmpDir,
			"TERMINFO=" + filepath.Join(prefix, "share", "terminfo"),
			"SHELL=" + fishBin,
			"LD_LIBRARY_PATH=" + termuxLDLibraryPath(prefix),
			"TERMUX_CACHE_DIR=" + cacheDir,
			"TERMUX__CACHE_DIR=" + cacheDir,
			"TERMUX__PREFIX=" + prefix,
			"TERMUX__HOME=" + home,
			"TERMUX__ROOTFS=" + filepath.Join(termRoot, "files"),
			"TERMUX_APP__DATA_DIR=" + ctx.AppRoot,
			"TERMUX_APP__PACKAGE_NAME=" + ctx.AppPkg,
			"APT_CONFIG=" + termuxAPTConfig(prefix),
			"DPKG_ADMINDIR=" + filepath.Join(prefix, "var", "lib", "dpkg"),
			"SSL_CERT_FILE=" + filepath.Join(prefix, "etc", "tls", "cert.pem"),
			"CURL_CA_BUNDLE=" + filepath.Join(prefix, "etc", "tls", "cert.pem"),
			"PKG_CONFIG_PATH=" + filepath.Join(prefix, "lib", "pkgconfig") + ":" + filepath.Join(prefix, "share", "pkgconfig"),
			"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
			"XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"),
			"XDG_CACHE_HOME=" + cacheDir,
			"STARSHIP_CONFIG=" + filepath.Join(home, ".config", "starship.toml"),
			"COVEY_STATE=" + stateDir,
			"COVEY_CLI=" + cliBin,
			"COVEY_TAILNET_SOCKET=" + tailnetSock,
			"PATH=" + filepath.Join(home, ".local", "bin") + ":" + filepath.Join(prefix, "bin") + ":/system/bin",
			"TERM=xterm-256color",
			"COLORTERM=truecolor",
			"LANG=en_US.UTF-8",
		}
		if ctx.AdaptSo != "" {
			env = append(env, "LD_PRELOAD="+ctx.AdaptSo, "COVEY_TERMUX_ADAPT_SO="+ctx.AdaptSo)
		}

		type shellCandidate struct {
			path string
			args []string
		}
		candidates := []shellCandidate{
			{tmuxBin, []string{"-f", tmuxConf, "new-session", "-A", "-s", "main"}},
			{fishBin, []string{"-l"}},
			{filepath.Join(prefix, "bin", "bash"), []string{"-l"}},
			{"/system/bin/sh", nil},
		}
		if requestedShell != "" && requestedShell != "tmux" {
			var explicit shellCandidate
			switch requestedShell {
			case "fish":
				explicit = shellCandidate{fishBin, []string{"-l"}}
			case "bash":
				explicit = shellCandidate{filepath.Join(prefix, "bin", "bash"), []string{"-l"}}
			default:
				explicit = shellCandidate{requestedShell, nil}
			}
			candidates = append([]shellCandidate{explicit}, candidates...)
		}
		for _, c := range candidates {
			if st, e := os.Stat(c.path); e == nil && !st.IsDir() {
				return c.path, c.args, home, env, nil
			}
		}
		return "/system/bin/sh", nil, home, env, nil
	}

	// Linux / Desktop fresh terminal workspace
	termRoot := filepath.Join(filepath.Clean(stateDir), "terminal")
	home := filepath.Join(termRoot, "home")
	tmpDir := filepath.Join(termRoot, "tmp")
	_ = os.MkdirAll(filepath.Join(home, ".config", "fish"), 0o755)
	_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	_ = os.MkdirAll(tmpDir, 0o755)

	if exePath, exeErr := os.Executable(); exeErr == nil && exePath != "" {
		sshCfgPath := filepath.Join(home, ".ssh", "config")
		realUserSSH := ""
		if realHome, hErr := os.UserHomeDir(); hErr == nil && realHome != "" && realHome != home {
			cand := filepath.Join(realHome, ".ssh", "config")
			if _, stErr := os.Stat(cand); stErr == nil {
				realUserSSH = fmt.Sprintf("Include %q\n\n", cand)
			}
		}
		if existing, rErr := os.ReadFile(sshCfgPath); os.IsNotExist(rErr) || !strings.Contains(string(existing), "COVEY_LINUX_TSNET_SSH_V2") {
			sshCfg := fmt.Sprintf(`# COVEY_LINUX_TSNET_SSH_V2
%sHost db.*
    ProxyCommand %q --state %q agent-ssh-proxy %%h
    StrictHostKeyChecking accept-new

Match host *,!*.*,!*:*,!localhost exec "%s --state %s agent-ssh-match %%h"
    ProxyCommand %q --state %q agent-ssh-proxy %%h
    StrictHostKeyChecking accept-new

Host 100.* *.ts.net fd7a:115c:a1e0:*
    ProxyCommand %q --state %q tsnet-proxy %%h %%p

Match host *,!*.*,!*:*,!localhost exec "%s --state %s tsnet-match %%h"
    ProxyCommand %q --state %q tsnet-proxy %%h %%p
`, realUserSSH, exePath, stateDir, exePath, stateDir, exePath, stateDir, exePath, stateDir, exePath, stateDir, exePath, stateDir)
			_ = os.WriteFile(sshCfgPath, []byte(sshCfg), 0o600)
		}
	}

	_ = configureTermuxShellExperience("", home)
	fishCfg := filepath.Join(home, ".config", "fish", "config.fish")
	if existing, statErr := os.ReadFile(fishCfg); os.IsNotExist(statErr) || (strings.HasPrefix(string(existing), "# Covey integrated Ghostty-style terminal") && !strings.Contains(string(existing), "COVEY_FISH_V2")) {
		cfg := `# Covey integrated Ghostty-style terminal (COVEY_FISH_V2)
set -gx fish_greeting ""
set -gx STARSHIP_CONFIG "$HOME/.config/starship.toml"
if status is-interactive
    if command -q fastfetch
        if test -f "$HOME/.config/fastfetch/config.jsonc"
            fastfetch --config "$HOME/.config/fastfetch/config.jsonc"
        else
            fastfetch
        end
    end
    if command -q starship
        starship init fish | source
    end
    if command -q zoxide
        zoxide init fish | source
    end
end
if not command -q starship
    function fish_prompt
        set -l last_status $status
        set -l cwd (prompt_pwd)
        set_color --bold cyan
        printf "󰆍 %s" $cwd
        if test $last_status -ne 0
            set_color --bold red
            printf " [%d]" $last_status
        end
        set_color --bold brgreen
        printf " ❯ "
        set_color normal
    end
end
`
		_ = os.WriteFile(fishCfg, []byte(cfg), 0o644)
	}

	baseEnv := os.Environ()
	filtered := make([]string, 0, len(baseEnv)+4)
	for _, kv := range baseEnv {
		if strings.HasPrefix(kv, "HOME=") || strings.HasPrefix(kv, "TERM=") || strings.HasPrefix(kv, "COLORTERM=") {
			continue
		}
		filtered = append(filtered, kv)
	}
	filtered = append(filtered,
		"HOME="+home,
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
	)

	var names []string
	if requestedShell != "" {
		names = append(names, requestedShell)
	}
	names = append(names, "fish", "bash", "sh")
	for _, name := range names {
		if resolved, lookErr := exec.LookPath(name); lookErr == nil {
			var args []string
			if strings.HasSuffix(resolved, "/fish") || strings.HasSuffix(resolved, "/bash") {
				args = []string{"-l"}
			}
			return resolved, args, home, filtered, nil
		}
	}
	return "/bin/sh", nil, home, filtered, nil
}

type localTerminalSink struct {
	mu      sync.Mutex
	encoder *json.Encoder
}

func (s *localTerminalSink) emit(frame TerminalFrame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.encoder.Encode(frame)
}

func remoteTerminalCommand(ctx context.Context, stateDir, home string, env []string, target RemoteTerminalTarget) (string, []string, error) {
	if target.SSHHost != "" || target.GuestSession != "" {
		return savedTerminalCommand(ctx, stateDir, home, env, target)
	}
	sshBin, sshArgs, err := agentSSHCommand(stateDir, home, target)
	if err != nil {
		return "", nil, err
	}
	return tmuxRemoteWindow(ctx, home, env, target.Name, sshBin, sshArgs, reconnectSSHInPane)
}

// agentSSHCommand is the OpenSSH invocation for a paired device's Agent SSH, through
// covey-core agent-ssh-proxy; host keys go under db.<id> in the Covey terminal's known_hosts.
func agentSSHCommand(stateDir, home string, target RemoteTerminalTarget) (string, []string, error) {
	if len(target.Peer) != 64 || strings.IndexFunc(target.Peer, func(r rune) bool {
		return !strings.ContainsRune("0123456789abcdef", r)
	}) >= 0 {
		return "", nil, errors.New("invalid paired device identity")
	}
	cli, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	sshBin, _ := exec.LookPath("ssh")
	if runtime.GOOS == "android" {
		sshBin = filepath.Join(filepath.Dir(home), "usr", "bin", "ssh")
	}
	proxy := []string{cli, "--state", stateDir}
	for _, arg := range [][2]string{
		{"--transport", target.Transport}, {"--endpoint", target.Endpoint},
		{"--interface", target.Interface}, {"--lan-cidr", target.CIDR},
	} {
		if arg[1] != "" {
			proxy = append(proxy, arg[0], arg[1])
		}
	}
	proxy = append(proxy, "agent-ssh-proxy", target.Peer)
	if runtime.GOOS == "android" {
		// Bionic must load the native Go executable with Android libraries.
		// The surrounding OpenSSH and tmux processes still need Termux libraries.
		proxy = append([]string{"/system/bin/sh", "-c", androidNativeShellCommand, "covey"}, proxy...)
	}
	for i := range proxy {
		proxy[i] = shellQuote(strings.ReplaceAll(proxy[i], "%", "%%"))
	}
	if st, err := os.Stat(sshBin); err != nil || st.Mode()&0o111 == 0 {
		return "", nil, errors.New("OpenSSH is unavailable in the local terminal")
	}
	args := []string{"-tt", "-F", "/dev/null",
		"-o", "ProxyCommand=" + strings.Join(proxy, " "),
		"-o", "UserKnownHostsFile=" + strconv.Quote(filepath.Join(home, ".ssh", "known_hosts")),
		"-o", "HostKeyAlias=db." + target.Peer, "-o", "StrictHostKeyChecking=accept-new",
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=12",
	}
	args = append(append(args, agentSSHKeepalive...), "db."+target.Peer)
	if target.Workspace {
		args = append(args, sshserver.WorkspaceExec)
	}
	return sshBin, args, nil
}

// tmuxWindowName keeps a device name usable as a tmux window name.
func tmuxWindowName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || r == ';' {
			return -1
		}
		return r
	}, name)
	if name == "" {
		name = "SSH"
	}
	return name
}

// runSSHInPane keeps a failed connection's diagnostic visible instead of silently switching
// the attached workspace back to its previous window.
const runSSHInPane = `SHELL=$1; export SHELL; shift; "$@"; code=$?; if [ "$code" -ne 0 ]; then printf '\nSSH exited (%s). Press Enter to close this window.\n' "$code"; read -r reply; fi; exit "$code"`

// reconnectSSHInPane runs Agent SSH and reconnects it when a working connection drops (OpenSSH
// exits 255), for example when the other device dozes or changes network. The remote side
// reattaches its tmux session, so the shell continues where it was. Retries back off to a
// minute and pause after about half an hour so a forgotten tab does not keep waking a phone.
// A first attempt that fails, or any other exit status, keeps the old prompt.
const reconnectSSHInPane = `SHELL=$1; export SHELL; shift
delay=2; tries=0; connected=0
while :; do
  started=$(date +%s); "$@"; code=$?; ran=$(( $(date +%s) - started ))
  [ "$code" -eq 0 ] && exit 0
  [ "$ran" -ge 10 ] && { connected=1; delay=2; tries=0; }
  if [ "$code" -ne 255 ] || [ "$connected" -eq 0 ]; then
    printf '\nSSH exited (%s). Press Enter to close this window.\n' "$code"; read -r reply; exit "$code"
  fi
  tries=$((tries + 1))
  if [ "$tries" -gt 40 ]; then
    printf '\r\nStill no connection. Press Enter to try again, or close this tab.\r\n'; read -r reply || exit "$code"
    tries=0; delay=2; continue
  fi
  printf '\r\nConnection lost. Reconnecting in %ss (Ctrl-C stops)...\r\n' "$delay"
  sleep "$delay" || exit "$code"
  delay=$((delay * 2)); [ "$delay" -gt 60 ] && delay=60
done`

// agentSSHKeepalive notices a dead connection within about two minutes, so the pane can
// reconnect; a doze shorter than that keeps the same connection.
var agentSSHKeepalive = []string{"-o", "ServerAliveInterval=20", "-o", "ServerAliveCountMax=6"}

func tmuxRemoteWindow(ctx context.Context, home string, env []string, name, executable string, commandArgs []string, paneScript string) (string, []string, error) {
	tmuxBin, _ := exec.LookPath("tmux")
	tmuxConfig := []string{"-L", "covey"}
	if runtime.GOOS == "android" {
		tmuxBin = filepath.Join(filepath.Dir(home), "usr", "bin", "tmux")
		tmuxConfig = []string{"-f", filepath.Join(home, ".tmux.conf")}
	}
	if st, err := os.Stat(tmuxBin); err != nil || st.Mode()&0o111 == 0 {
		return executable, commandArgs, nil
	}
	if runtime.GOOS == "android" {
		recoverUnresponsiveTmux(tmuxBin, tmuxConfig, env, home, envValue(env, "TMUX_TMPDIR"))
	}
	tmux := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, tmuxBin, append(append([]string{}, tmuxConfig...), args...)...)
		cmd.Dir, cmd.Env = home, env
		return cmd
	}
	if tmux("has-session", "-t", "=main").Run() != nil {
		if output, err := tmux("new-session", "-d", "-s", "main").CombinedOutput(); err != nil &&
			tmux("has-session", "-t", "=main").Run() != nil {
			return "", nil, fmt.Errorf("start terminal workspace: %w: %s", err, strings.TrimSpace(string(output)))
		}
	}
	name = tmuxWindowName(name)
	shell := "/bin/sh"
	if runtime.GOOS == "android" {
		shell = "/system/bin/sh"
	}
	var paneEnv []string
	if runtime.GOOS == "android" {
		// A tmux server can outlive an APK update and retain the old native library path.
		for _, value := range env {
			paneEnv = append(paneEnv, "-e", value)
		}
	}
	args := append([]string{"new-window", "-d", "-P", "-F", "#{window_id}", "-t", "=main:", "-n", name}, paneEnv...)
	args = append(args, "--", shell, "-c", paneScript, "covey", shell, executable)
	args = append(args, commandArgs...)
	output, err := tmux(args...).CombinedOutput()
	if err != nil {
		return "", nil, fmt.Errorf("open SSH window: %w: %s", err, strings.TrimSpace(string(output)))
	}
	window := strings.TrimSpace(string(output))
	// Link the same window into a single-window session for the app's SSH view.
	// When SSH exits, that view detaches while the main workspace stays open.
	session := "covey-ssh-" + strings.TrimPrefix(window, "@")
	args = append([]string{"new-session", "-d", "-P", "-F", "#{window_index}", "-s", session}, paneEnv...)
	args = append(args, "--", shell, "-c", "read -r line")
	output, err = tmux(args...).CombinedOutput()
	if err != nil {
		_ = tmux("kill-window", "-t", window).Run()
		return "", nil, fmt.Errorf("prepare SSH view: %w: %s", err, strings.TrimSpace(string(output)))
	}
	slot := "=" + session + ":" + strings.TrimSpace(string(output))
	if output, err = tmux("link-window", "-k", "-s", window, "-t", slot).CombinedOutput(); err != nil {
		_ = tmux("kill-session", "-t", "="+session).Run()
		_ = tmux("kill-window", "-t", window).Run()
		return "", nil, fmt.Errorf("link SSH window: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return tmuxBin, append(tmuxConfig, "attach-session", "-t", "="+session), nil
}

func RunLocalTerminal(ctx context.Context, stateDir string, request LocalTerminalRequest, input *bufio.Scanner, output io.Writer) error {
	if strings.TrimSpace(stateDir) == "" {
		return errors.New("state directory required")
	}
	if runtime.GOOS == "android" {
		home := termuxBackupHome(stateDir)
		if err := os.MkdirAll(filepath.Dir(home), 0700); err != nil {
			return err
		}
		lock, err := platform.LockTermuxHome(home, false)
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	shellPath, shellArgs, homeDir, env, err := PrepareLocalTerminalEnvironment(stateDir, request.Shell)
	if err != nil {
		return err
	}
	recovered := false
	if runtime.GOOS == "android" && request.Remote == nil && filepath.Base(shellPath) == "tmux" {
		recovered = recoverUnresponsiveTmux(shellPath, shellArgs[:2], env, homeDir, envValue(env, "TMUX_TMPDIR"))
		refreshTmuxServerEnvironment(shellPath, shellArgs[:2], env, homeDir)
	}
	if request.Remote != nil {
		shellPath, shellArgs, err = remoteTerminalCommand(ctx, stateDir, homeDir, env, *request.Remote)
		if err != nil {
			return err
		}
	}
	master, slave, err := pty.Open(request.Columns, request.Rows)
	if err != nil {
		return err
	}
	defer master.Close()

	cmd := exec.CommandContext(ctx, shellPath, shellArgs...)
	cmd.Dir = homeDir
	cmd.Env = env
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		return fmt.Errorf("start shell %s: %w", shellPath, err)
	}
	_ = slave.Close()

	sink := &localTerminalSink{encoder: json.NewEncoder(output)}
	if err := sink.emit(TerminalFrame{State: "ready"}); err != nil {
		_ = cmd.Process.Kill()
		return err
	}
	if recovered {
		_ = sink.emit(TerminalFrame{Data: []byte(tmuxRecoveredNotice)})
	}

	readDone := make(chan error, 1)
	go func() {
		buf := make([]byte, 8192)
		for {
			n, rerr := master.Read(buf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				if e := sink.emit(TerminalFrame{Data: chunk}); e != nil {
					readDone <- e
					return
				}
			}
			if rerr != nil {
				if errors.Is(rerr, io.EOF) || errors.Is(rerr, syscall.EIO) {
					readDone <- nil
				} else {
					readDone <- rerr
				}
				return
			}
		}
	}()

	inputDone := make(chan error, 1)
	go func() {
		for input.Scan() {
			var frame TerminalFrame
			if err := json.Unmarshal(input.Bytes(), &frame); err != nil {
				inputDone <- err
				return
			}
			if frame.DirectoryRequest != "" {
				directories := terminalDirectories{}
				if runtime.GOOS == "android" && filepath.Base(shellPath) == "tmux" && len(shellArgs) >= 2 {
					directories = tmuxPaneDirectories(ctx, shellPath, shellArgs[:2], homeDir, env, slave.Name())
				}
				if err := sink.emit(TerminalFrame{DirectoryRequest: frame.DirectoryRequest, Directories: &directories}); err != nil {
					inputDone <- err
					return
				}
			}
			if len(frame.Data) > 0 {
				if _, err := master.Write(frame.Data); err != nil {
					inputDone <- err
					return
				}
			}
			if frame.Columns > 0 && frame.Rows > 0 {
				_ = pty.SetSize(master, frame.Columns, frame.Rows)
				if cmd.Process != nil {
					_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGWINCH)
				}
			}
		}
		inputDone <- input.Err()
	}()

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	select {
	case <-waitDone:
		_ = master.Close()
		<-readDone
		return nil
	case err := <-readDone:
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		}
		return err
	case err := <-inputDone:
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		}
		return err
	case <-ctx.Done():
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		}
		return nil
	}
}

// ManageAndroidTerminalWorkspace only addresses Covey's app-private tmux socket.
func ManageAndroidTerminalWorkspace(ctx context.Context, stateDir string, stop bool) error {
	_, prefix, _, _ := androidTermuxDirs(stateDir)
	tmp := filepath.Join(prefix, "tmp")
	command := "has-session"
	if stop {
		command = "kill-server"
	}
	// A frozen server must not leave this check (and its tmux client) hanging.
	ctx, cancel := context.WithTimeout(ctx, tmuxProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(prefix, "bin", "tmux"), command)
	cmd.Env = []string{"TMUX_TMPDIR=" + tmp, "TMPDIR=" + tmp, "LD_LIBRARY_PATH=" + termuxLDLibraryPath(prefix)}
	cmd.WaitDelay = time.Second
	return cmd.Run()
}
