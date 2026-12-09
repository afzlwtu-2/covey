package bootstrap

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	termuxStarshipSentinel  = "# COVEY_STARSHIP_V2"
	termuxFastfetchSentinel = "// COVEY_FASTFETCH_V2"
	termuxBashSentinel      = "# COVEY_BASH_V2"
	termuxFastfetchWrapper  = "# COVEY_FASTFETCH_LAUNCHER"
)

func termuxSystemLibDir() string {
	switch runtime.GOARCH {
	case "amd64", "arm64":
		return "/system/lib64"
	default:
		return "/system/lib"
	}
}

func termuxLDLibraryPath(prefix string) string {
	// Termux and Android can ship different versions of the same library.
	return filepath.Join(prefix, "lib") + ":" + termuxSystemLibDir()
}

// fastfetch loads Android media libraries. Their libunwindstack needs Android's
// liblzma, which exports symbols the Termux liblzma of the same name lacks.
func installTermuxFastfetchLauncher(prefix, home string) error {
	launcher := filepath.Join(prefix, "bin", "covey-fastfetch")
	script := "#!/system/bin/sh\n" + termuxFastfetchWrapper + "\n" +
		"export LD_LIBRARY_PATH=" + shellSingleQuote(termuxSystemLibDir()+":"+filepath.Join(prefix, "lib")) + "\n" +
		"exec " + shellSingleQuote(filepath.Join(prefix, "bin", "fastfetch")) + " \"$@\"\n"
	if err := writeTermuxConfig(launcher, []byte(script), 0o755); err != nil {
		return err
	}
	shortcut := filepath.Join(home, ".local", "bin", "fastfetch")
	info, err := os.Lstat(shortcut)
	if err == nil {
		if !info.Mode().IsRegular() {
			return nil
		}
		existing, err := os.ReadFile(shortcut)
		if err != nil || !bytes.HasPrefix(existing, []byte("#!/system/bin/sh\n"+termuxFastfetchWrapper+"\n")) {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	script = "#!/system/bin/sh\n" + termuxFastfetchWrapper + "\nexec " + shellSingleQuote(launcher) + " \"$@\"\n"
	return writeTermuxConfig(shortcut, []byte(script), 0o755)
}

func refreshFastfetchCommand(config, indent string) string {
	for _, args := range []string{"", ` --config "$HOME/.config/fastfetch/config.jsonc"`} {
		config = strings.ReplaceAll(config, "\n"+indent+"fastfetch"+args+"\n",
			"\n"+indent+`"$PREFIX/bin/covey-fastfetch"`+args+"\n")
	}
	return config
}

func termuxStarshipConfig() string {
	return termuxStarshipSentinel + ` — Covey Terminal prompt (JetBrainsMono Nerd Font + theme-adaptive ANSI colors)
"$schema" = 'https://starship.rs/config-schema.json'

add_newline = true
command_timeout = 800
scan_timeout = 30

format = """
[╭─](bold cyan)$os$username$hostname$directory$git_branch$git_status$python$nodejs$golang$rust$cmd_duration$jobs
[╰─](bold cyan)$character"""

[os]
disabled = false
style = "bold cyan"
format = "[$symbol ]($style)"

[os.symbols]
Android = ""
Linux = ""

[username]
show_always = false
style_user = "bold blue"
format = "[$user]($style) "

[hostname]
ssh_only = true
ssh_symbol = "󰣀 "
style = "bold magenta"
format = "[@$ssh_symbol$hostname]($style) "

[directory]
truncation_length = 3
truncation_symbol = "…/"
home_symbol = " ~"
style = "bold cyan"
read_only = " 󰌾"
read_only_style = "red"
format = "[$path]($style)[$read_only]($read_only_style) "

[git_branch]
symbol = " "
style = "bold purple"
format = "[on $symbol$branch(:$remote_branch)]($style) "

[git_status]
style = "bold yellow"
format = '([\[$all_status$ahead_behind\]]($style) )'

[python]
symbol = " "
style = "yellow"
format = "[$symbol$pyenv_prefix($version )]($style)"

[nodejs]
symbol = " "
style = "green"
format = "[$symbol($version )]($style)"

[golang]
symbol = " "
style = "cyan"
format = "[$symbol($version )]($style)"

[rust]
symbol = " "
style = "red"
format = "[$symbol($version )]($style)"

[cmd_duration]
min_time = 2000
style = "bold yellow"
format = "[󱎫 $duration]($style) "

[jobs]
symbol = "✦"
style = "bold blue"
format = "[$symbol$number]($style) "

[character]
success_symbol = "[❯](bold green)"
error_symbol = "[❯](bold red)"
vimcmd_symbol = "[❮](bold yellow)"
`
}

func termuxFastfetchConfig() string {
	diskFolders := "/"
	if runtime.GOOS == "android" {
		diskFolders = "/data"
	}
	const animeLogo = "     \x1b[38;5;213m▄█████▄ ▄████▄\x1b[0m\n" +
		"    \x1b[38;5;213m██\x1b[38;5;219m▓▓▓▓▓\x1b[38;5;213m███\x1b[38;5;219m▓▓▓▓\x1b[38;5;213m██\x1b[0m\n" +
		"   \x1b[38;5;213m█\x1b[38;5;223m ╭───────────╮ \x1b[38;5;213m█\x1b[0m\n" +
		"   \x1b[38;5;213m█\x1b[38;5;223m │ \x1b[38;5;45m◉\x1b[38;5;223m       \x1b[38;5;45m◉\x1b[38;5;223m │ \x1b[38;5;213m█\x1b[0m\n" +
		"   \x1b[38;5;213m█\x1b[38;5;223m │ \x1b[38;5;211m〃\x1b[38;5;223m  ╰─╯  \x1b[38;5;211m〃\x1b[38;5;223m │ \x1b[38;5;213m█\x1b[0m\n" +
		"    \x1b[38;5;147m╭┴─────────┴╮\x1b[0m\n" +
		"   \x1b[38;5;81m▄█│ \x1b[1;38;5;117mTermux\x1b[0;38;5;81m   │█▄\x1b[0m\n" +
		"   \x1b[38;5;81m▀ ╰───────────╯ ▀\x1b[0m"
	// Escape as JSON string literal for fastfetch inline data logo.
	escapedLogo := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\x1b", `\u001b`, "\n", `\n`).Replace(animeLogo)
	return termuxFastfetchSentinel + ` — 49-col portrait-safe layout (top ANSI logo + compact card)
{
  "$schema": "https://github.com/fastfetch-cli/fastfetch/raw/dev/doc/json_schema.json",
  "logo": {
    "type": "data",
    "source": "` + escapedLogo + `",
    "position": "top",
    "padding": {
      "top": 0,
      "left": 2,
      "bottom": 1
    }
  },
  "display": {
    "separator": " "
  },
  "modules": [
    {
      "key": "╭──────────╮",
      "type": "custom"
    },
    {
      "key": "│ {#36} user   {#keys}│",
      "type": "title",
      "format": "{user-name}@{host-name}"
    },
    {
      "key": "│ {#34} os     {#keys}│",
      "type": "os",
      "format": "{name} {arch}"
    },
    {
      "key": "│ {#35} kernel {#keys}│",
      "type": "kernel",
      "format": "{release:-30}"
    },
    {
      "key": "│ {#33}󰅐 uptime {#keys}│",
      "type": "uptime",
      "format": "{days}d {hours}h {minutes}m"
    },
    {
      "key": "│ {#32} shell  {#keys}│",
      "type": "shell",
      "format": "{process-name} {version}"
    },
    {
      "key": "│ {#36} term   {#keys}│",
      "type": "terminal",
      "format": "{pretty-name}"
    },
    {
      "key": "│ {#34}󰏖 pkgs   {#keys}│",
      "type": "packages"
    },
    {
      "key": "│ {#35} memory {#keys}│",
      "type": "memory",
      "format": "{used} / {total}"
    },
    {
      "key": "│ {#33}󰉉 disk   {#keys}│",
      "type": "disk",
      "folders": "` + diskFolders + `",
      "format": "{size-used} / {size-total}"
    },
    {
      "key": "│ {#32}󰩟 ip     {#keys}│",
      "type": "localip",
      "showPrefixLen": false,
      "format": "{ipv4}"
    },
    {
      "key": "├──────────┤",
      "type": "custom"
    },
    {
      "key": "│ {#39} colors {#keys}│",
      "type": "colors",
      "symbol": "circle"
    },
    {
      "key": "╰──────────╯",
      "type": "custom"
    }
  ]
}
`
}

func configureTermuxShellExperience(prefix, home string) error {
	configDir := filepath.Join(home, ".config")
	fastfetchDir := filepath.Join(configDir, "fastfetch")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(fastfetchDir, 0o755); err != nil {
		return err
	}

	starshipPath := filepath.Join(configDir, "starship.toml")
	if existing, err := os.ReadFile(starshipPath); os.IsNotExist(err) || strings.HasPrefix(string(existing), "# COVEY_STARSHIP_V") {
		if err := writeTermuxConfig(starshipPath, []byte(termuxStarshipConfig()), 0o644); err != nil {
			return err
		}
	}

	fastfetchPath := filepath.Join(fastfetchDir, "config.jsonc")
	if existing, err := os.ReadFile(fastfetchPath); os.IsNotExist(err) || strings.HasPrefix(string(existing), "// COVEY_FASTFETCH_V") {
		if err := writeTermuxConfig(fastfetchPath, []byte(termuxFastfetchConfig()), 0o644); err != nil {
			return err
		}
	}

	if prefix != "" {
		bashrcPath := filepath.Join(home, ".bashrc")
		existing, err := os.ReadFile(bashrcPath)
		if strings.HasPrefix(string(existing), termuxBashSentinel+"\n") {
			old := fmt.Sprintf("export LD_LIBRARY_PATH=%q", termuxSystemLibDir()+":$PREFIX/lib")
			updated := strings.ReplaceAll(string(existing), old, fmt.Sprintf("export LD_LIBRARY_PATH=%q", termuxLDLibraryPath("$PREFIX")))
			updated = strings.ReplaceAll(updated, "if command -v fastfetch >/dev/null 2>&1; then", `if [ -x "$PREFIX/bin/fastfetch" ]; then`)
			updated = refreshFastfetchCommand(updated, "        ")
			if updated != string(existing) {
				if err := writeTermuxConfig(bashrcPath, []byte(updated), 0o644); err != nil {
					return err
				}
			}
		} else if os.IsNotExist(err) || strings.HasPrefix(string(existing), "# COVEY_BASH_V") {
			bashrc := fmt.Sprintf(`%s
export PREFIX=%q
export LD_LIBRARY_PATH=%q
export APT_CONFIG="$PREFIX/etc/covey/apt.conf"
export DPKG_ADMINDIR="$PREFIX/var/lib/dpkg"
export SSL_CERT_FILE="$PREFIX/etc/tls/cert.pem"
export CURL_CA_BUNDLE="$PREFIX/etc/tls/cert.pem"
export STARSHIP_CONFIG="$HOME/.config/starship.toml"
case ":$PATH:" in
  *":$HOME/.local/bin:"*) ;;
  *) export PATH="$HOME/.local/bin:$PREFIX/bin:/system/bin:$PATH" ;;
esac
case $- in
  *i*)
    alias ll='ls -lh'
    alias la='ls -lha'
    alias cls='clear'
    if [ -x "$PREFIX/bin/fastfetch" ]; then
      if [ -f "$HOME/.config/fastfetch/config.jsonc" ]; then
        "$PREFIX/bin/covey-fastfetch" --config "$HOME/.config/fastfetch/config.jsonc"
      else
        "$PREFIX/bin/covey-fastfetch"
      fi
    fi
    if command -v starship >/dev/null 2>&1; then
      eval "$(starship init bash)"
    else
      PS1='\[\033[1;36m\]\w\[\033[0m\] \[\033[1;32m\]❯\[\033[0m\] '
    fi
    if command -v zoxide >/dev/null 2>&1; then
      eval "$(zoxide init bash)"
    fi
    ;;
esac
`, termuxBashSentinel, prefix, termuxLDLibraryPath("$PREFIX"))
			if err := writeTermuxConfig(bashrcPath, []byte(bashrc), 0o644); err != nil {
				return err
			}
		}

		bashProfilePath := filepath.Join(home, ".bash_profile")
		if existing, err := os.ReadFile(bashProfilePath); os.IsNotExist(err) || strings.HasPrefix(string(existing), "# COVEY_BASH_V") {
			bashProfile := termuxBashSentinel + "\nif [ -r \"$HOME/.bashrc\" ]; then\n  . \"$HOME/.bashrc\"\nfi\n"
			if err := writeTermuxConfig(bashProfilePath, []byte(bashProfile), 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

func termuxBasePresent(prefix string) bool {
	return isExecutableFile(filepath.Join(prefix, "bin", "bash")) &&
		isExecutableFile(filepath.Join(prefix, "bin", "apt-get"))
}

func installTermuxBase(ctx context.Context, archivePath, expectedDigest, prefix string) error {
	expected, err := hex.DecodeString(expectedDigest)
	if err != nil || len(expected) != sha256.Size || archivePath == "" {
		return errors.New("a verified Termux release archive is required")
	}
	archive, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer archive.Close()
	info, err := archive.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 128<<20 {
		return errors.New("invalid Termux release archive")
	}
	digest := sha256.New()
	if _, err := io.Copy(digest, io.LimitReader(archive, (128<<20)+1)); err != nil {
		return err
	}
	if hex.EncodeToString(digest.Sum(nil)) != strings.ToLower(expectedDigest) {
		return errors.New("Termux release archive checksum mismatch")
	}
	zr, err := zip.NewReader(archive, info.Size())
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(prefix), ".covey-bootstrap-")
	if err != nil {
		return err
	}
	keepPrevious := false
	defer func() {
		if !keepPrevious {
			_ = os.RemoveAll(stage)
		}
	}()
	if err := extractTermuxBootstrap(ctx, zr, stage, prefix); err != nil {
		return fmt.Errorf("extract Termux bootstrap: %w", err)
	}
	if !termuxBasePresent(stage) {
		return errors.New("Termux release archive is missing base executables")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	err = unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, prefix, unix.RENAME_NOREPLACE)
	if errors.Is(err, os.ErrExist) {
		if st, err := os.Lstat(prefix); err != nil || !st.IsDir() {
			return errors.New("existing Termux prefix is not a directory")
		}
		err = unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, prefix, unix.RENAME_EXCHANGE)
		if err == nil {
			keepPrevious = true
		}
	}
	return err
}

func isExecutableFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}

// SetupTermuxEnvironment extracts a staged Termux bootstrap archive if needed, keeps the
// fastest few package mirrors, upgrades a fresh bootstrap's packages, installs missing default
// terminal tools (fish, tmux, openssh, starship, fastfetch, zoxide),
// adapts paths to the app package, and writes fish/starship/fastfetch/bash configs.
func SetupTermuxEnvironment(ctx context.Context, stateDir, cliBin, mode, archivePath, archiveDigest string, progress func(string)) error {
	if runtime.GOOS != "android" {
		return nil
	}
	emit := func(line string) {
		if progress != nil && strings.TrimSpace(line) != "" {
			progress(line)
		}
	}
	appFilesDir := filepath.Dir(filepath.Clean(stateDir))
	termRoot := filepath.Join(appFilesDir, "terminal")
	prefix := filepath.Join(termRoot, "files", "usr")
	home := filepath.Join(termRoot, "files", "home")
	tmpDir := filepath.Join(prefix, "tmp")
	cacheDir := filepath.Join(termRoot, "cache")

	if mode != "base" && mode != "tools" && mode != "openssh" && mode != "ssh-client" {
		return errors.New("unsupported Termux setup mode")
	}
	for _, d := range []string{home, cacheDir} {
		if err := os.MkdirAll(d, 0700); err != nil {
			return err
		}
	}
	guard, err := lockTermuxBackup(filepath.Dir(home))
	if err != nil {
		return err
	}
	defer guard.Close()

	freshBase := false
	if !termuxBasePresent(prefix) {
		emit("Extracting Termux base environment...")
		if err := installTermuxBase(ctx, archivePath, archiveDigest, prefix); err != nil {
			return err
		}
		freshBase = true
	}
	if err := os.MkdirAll(tmpDir, 0700); err != nil {
		return err
	}

	if err := configureTermuxPrefix(stateDir, cliBin, termRoot, prefix, home, cacheDir); err != nil {
		return fmt.Errorf("configure Termux prefix: %w", err)
	}
	// Keep only the fastest few mirrors (checked once; later runs just prune again).
	selectTermuxMirrors(ctx, prefix, &http.Client{Timeout: 10 * time.Second}, emit)

	// Ensure default shells and prompt/diagnostic packages are installed via APT.
	requiredBins := []struct {
		bin string
		pkg string
	}{
		{filepath.Join(prefix, "bin", "fish"), "fish"},
		{filepath.Join(prefix, "bin", "tmux"), "tmux"},
		{filepath.Join(prefix, "bin", "ssh"), "openssh"},
		{filepath.Join(prefix, "bin", "starship"), "starship"},
		{filepath.Join(prefix, "bin", "fastfetch"), "fastfetch"},
		{filepath.Join(prefix, "bin", "zoxide"), "zoxide"},
	}
	if mode == "base" {
		requiredBins = nil
	}
	if mode == "ssh-client" || mode == "openssh" {
		requiredBins = requiredBins[2:3]
		if mode == "openssh" {
			requiredBins[0].bin = filepath.Join(prefix, "bin", "sshd")
		}
	}
	var missingPkgs []string
	for _, item := range requiredBins {
		if !isExecutableFile(item.bin) {
			missingPkgs = append(missingPkgs, item.pkg)
		}
	}

	aptGet := filepath.Join(prefix, "bin", "apt-get")
	if (len(missingPkgs) > 0 || freshBase) && isExecutableFile(aptGet) {
		adaptCtx := resolveTermuxAdaptContext(stateDir, cliBin, termRoot, prefix, home, cacheDir)
		aptEnv := []string{
			"HOME=" + home,
			"PREFIX=" + prefix,
			"TMPDIR=" + tmpDir,
			"TERMUX_CACHE_DIR=" + cacheDir,
			"TERMUX__CACHE_DIR=" + cacheDir,
			"TERMUX__PREFIX=" + prefix,
			"TERMUX__HOME=" + home,
			"TERMUX__ROOTFS=" + filepath.Join(termRoot, "files"),
			"TERMUX_APP__DATA_DIR=" + adaptCtx.AppRoot,
			"TERMUX_APP__PACKAGE_NAME=" + adaptCtx.AppPkg,
			"APT_CONFIG=" + termuxAPTConfig(prefix),
			"DPKG_ADMINDIR=" + filepath.Join(prefix, "var", "lib", "dpkg"),
			"SSL_CERT_FILE=" + filepath.Join(prefix, "etc", "tls", "cert.pem"),
			"CURL_CA_BUNDLE=" + filepath.Join(prefix, "etc", "tls", "cert.pem"),
			"DEBIAN_FRONTEND=noninteractive",
			"LD_LIBRARY_PATH=" + termuxLDLibraryPath(prefix),
			"PATH=" + filepath.Join(home, ".local", "bin") + ":" + filepath.Join(prefix, "bin") + ":/system/bin",
			"LANG=en_US.UTF-8",
		}
		if adaptCtx.AdaptSo != "" {
			aptEnv = append(aptEnv, "LD_PRELOAD="+adaptCtx.AdaptSo, "COVEY_TERMUX_ADAPT_SO="+adaptCtx.AdaptSo)
		}

		runAPT := func(desc string, args ...string) error {
			emit(desc)
			cmd := exec.CommandContext(ctx, aptGet, args...)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
			cmd.Dir = home
			cmd.Env = aptEnv
			pr, pw, err := os.Pipe()
			if err != nil {
				return err
			}
			cmd.Stdout = pw
			cmd.Stderr = pw
			if err := cmd.Start(); err != nil {
				_ = pr.Close()
				_ = pw.Close()
				return err
			}
			_ = pw.Close()
			stopRead := context.AfterFunc(ctx, func() { _ = pr.Close() })
			defer stopRead()
			scanner := bufio.NewScanner(pr)
			var tail []string
			for scanner.Scan() {
				line := strings.TrimSpace(scanner.Text())
				if line == "" {
					continue
				}
				tail = append(tail, line)
				if len(tail) > 8 {
					tail = tail[1:]
				}
				if strings.HasPrefix(line, "Get:") || strings.HasPrefix(line, "Setting up ") ||
					strings.HasPrefix(line, "Unpacking ") || strings.HasPrefix(line, "Fetched ") ||
					strings.HasPrefix(line, "E:") {
					emit("  " + line)
				}
			}
			_, _ = io.Copy(io.Discard, pr)
			_ = pr.Close()
			if err := cmd.Wait(); err != nil {
				return fmt.Errorf("%w (%s)", err, strings.Join(tail, " | "))
			}
			return nil
		}

		if err := runAPT("Updating Termux package repositories...", "update"); err != nil {
			return fmt.Errorf("apt-get update: %w", err)
		}
		keepConfig := []string{"-y", "-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold"}
		// A new bootstrap is a snapshot: bring every package up to date before adding tools.
		if freshBase {
			if err := runAPT("Upgrading Termux packages...", append([]string{"full-upgrade"}, keepConfig...)...); err != nil {
				return fmt.Errorf("apt-get full-upgrade: %w", err)
			}
		}
		if len(missingPkgs) > 0 {
			installArgs := append(append([]string{"install", "--no-install-recommends"}, keepConfig...), missingPkgs...)
			if err := runAPT("Installing "+strings.Join(missingPkgs, ", ")+"...", installArgs...); err != nil {
				return fmt.Errorf("apt-get install: %w", err)
			}
		}
	}

	// An upgraded termux-tools can bring the full mirror list back.
	if c, ok := readTermuxMirrorChoice(prefix); ok {
		pruneTermuxMirrors(prefix, c.Chosen)
	}

	sshKeygen := filepath.Join(prefix, "bin", "ssh-keygen")
	hostKey := filepath.Join(prefix, "etc", "ssh", "ssh_host_ed25519_key")
	if (mode == "tools" || mode == "openssh") && isExecutableFile(sshKeygen) {
		if _, err := os.Stat(hostKey); os.IsNotExist(err) {
			emit("Generating OpenSSH host keys...")
			adaptCtx := resolveTermuxAdaptContext(stateDir, cliBin, termRoot, prefix, home, cacheDir)
			kg := exec.CommandContext(ctx, sshKeygen, "-A")
			kg.Dir = home
			kg.Env = []string{
				"PREFIX=" + prefix,
				"HOME=" + home,
				"LD_LIBRARY_PATH=" + termuxLDLibraryPath(prefix),
				"PATH=" + filepath.Join(prefix, "bin") + ":/system/bin",
			}
			if adaptCtx.AdaptSo != "" {
				kg.Env = append(kg.Env, "LD_PRELOAD="+adaptCtx.AdaptSo, "COVEY_TERMUX_ADAPT_SO="+adaptCtx.AdaptSo)
			}
			if err := kg.Run(); err != nil {
				return fmt.Errorf("generate OpenSSH host keys: %w", err)
			}
		}
	}

	if err := EnsureTermuxAdapted(stateDir, cliBin); err != nil {
		return fmt.Errorf("adapt Termux installation: %w", err)
	}
	if err := configureTermuxPrefix(stateDir, cliBin, termRoot, prefix, home, cacheDir); err != nil {
		return fmt.Errorf("finalize Termux config: %w", err)
	}
	for _, item := range requiredBins {
		if !isExecutableFile(item.bin) {
			return fmt.Errorf("Termux package %s did not install its executable", item.pkg)
		}
	}
	emit("Termux environment ready.")
	return nil
}
