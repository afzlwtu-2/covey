package bootstrap

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRunLocalTerminalRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	stateDir := t.TempDir()
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()

	done := make(chan error, 1)
	go func() {
		defer outWriter.Close()
		done <- RunLocalTerminal(ctx, stateDir, LocalTerminalRequest{
			Columns: 80,
			Rows:    24,
			Shell:   "/bin/sh",
		}, bufio.NewScanner(inReader), outWriter)
	}()

	scanner := bufio.NewScanner(outReader)
	if !scanner.Scan() {
		t.Fatalf("expected ready frame, err=%v", scanner.Err())
	}
	var first TerminalFrame
	if err := json.Unmarshal(scanner.Bytes(), &first); err != nil || first.State != "ready" {
		t.Fatalf("unexpected first frame: %s (%v)", scanner.Text(), err)
	}

	// Type only after the shell printed its prompt: input that arrives while
	// the shell is still starting can be discarded, which made this flaky.
	var output bytes.Buffer
	for output.Len() == 0 && scanner.Scan() {
		var f TerminalFrame
		if err := json.Unmarshal(scanner.Bytes(), &f); err != nil {
			t.Fatalf("decode output frame: %v", err)
		}
		output.Write(f.Data)
	}
	cmdFrame, _ := json.Marshal(TerminalFrame{
		Data:    []byte("echo LOCAL_PTY_OK_42; exit\n"),
		Columns: 100,
		Rows:    30,
	})
	if _, err := inWriter.Write(append(cmdFrame, '\n')); err != nil {
		t.Fatalf("write input frame: %v", err)
	}

	for scanner.Scan() {
		var f TerminalFrame
		if err := json.Unmarshal(scanner.Bytes(), &f); err != nil {
			t.Fatalf("decode output frame: %v", err)
		}
		output.Write(f.Data)
		if strings.Contains(output.String(), "LOCAL_PTY_OK_42") {
			break
		}
	}
	_ = inWriter.Close()
	// Drain remaining terminal frames so outWriter (unbuffered io.Pipe) cannot block readDone on exit.
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		for scanner.Scan() {
		}
	}()
	defer func() {
		_ = outReader.Close()
		<-drainDone
	}()
	if !strings.Contains(output.String(), "LOCAL_PTY_OK_42") {
		t.Fatalf("expected LOCAL_PTY_OK_42 in output, got %q", output.String())
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunLocalTerminal returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for RunLocalTerminal exit")
	}
}

func TestConfigureTermuxPrefixUpgradesSSHConfigAndTsnetWrapper(t *testing.T) {
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	termRoot := filepath.Join(tmp, "terminal")
	prefix := filepath.Join(termRoot, "files", "usr")
	home := filepath.Join(termRoot, "files", "home")
	cache := filepath.Join(termRoot, "cache")
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	legacySSH := "# Shared Covey tsnet ProxyCommand for Tailscale peers\nHost 100.* *.ts.net\n    ProxyCommand \"/old/tsnet\" proxy %h %p\n\nHost custombox\n    User alice\n"
	if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte(legacySSH), 0o600); err != nil {
		t.Fatal(err)
	}
	configureTermuxPrefix(stateDir, "/app/cli.bin", termRoot, prefix, home, cache)

	tsnetRaw, err := os.ReadFile(filepath.Join(prefix, "bin", "tsnet"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tsnetRaw), "unset LD_LIBRARY_PATH") || !strings.Contains(string(tsnetRaw), "tsnet-match") || !strings.Contains(string(tsnetRaw), `[ ! -x "$CLI" ]`) || !strings.Contains(string(tsnetRaw), "hotbin/cli_") {
		t.Fatalf("unexpected tsnet wrapper: %s", string(tsnetRaw))
	}

	coveyRaw, err := os.ReadFile(filepath.Join(prefix, "bin", "covey"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(coveyRaw), `exec "$CLI" --state "$STATE" "$@"`) || !strings.Contains(string(coveyRaw), "/app/cli.bin") {
		t.Fatalf("unexpected covey wrapper: %s", coveyRaw)
	}

	shudoRaw, err := os.ReadFile(filepath.Join(prefix, "bin", "shudo"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(shudoRaw), filepath.Join(prefix, "bin", "covey")+`" shell-user -- "$@"`) {
		t.Fatalf("unexpected shudo wrapper: %s", shudoRaw)
	}

	sshWrapperRaw, err := os.ReadFile(filepath.Join(home, ".local", "bin", "ssh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sshWrapperRaw), `-F "$CFG"`) || !strings.Contains(string(sshWrapperRaw), "REAL_SSH=") {
		t.Fatalf("unexpected ssh wrapper: %s", string(sshWrapperRaw))
	}

	fishRaw, err := os.ReadFile(filepath.Join(home, ".config", "fish", "config.fish"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(fishRaw), "if not set -q COVEY_CLI") {
		t.Fatalf("expected guarded COVEY_CLI in fish config: %s", string(fishRaw))
	}

	sshCfgRaw, err := os.ReadFile(filepath.Join(home, ".ssh", "config"))
	if err != nil {
		t.Fatal(err)
	}
	sshCfg := string(sshCfgRaw)
	if !strings.Contains(sshCfg, "COVEY_TSNET_SSH_V5") || !strings.Contains(sshCfg, "agent-ssh-proxy") || !strings.Contains(sshCfg, "agent-ssh-match") || !strings.Contains(sshCfg, "*,!*.*,!*:*,!localhost") || !strings.Contains(sshCfg, "match-host %h") || !strings.Contains(sshCfg, "Host custombox") {
		t.Fatalf("unexpected ssh config upgrade: %s", sshCfg)
	}
	if _, err := os.Stat(filepath.Join(prefix, "etc", "ssh", "sshd_config")); !os.IsNotExist(err) {
		t.Fatalf("shell setup should leave ordinary OpenSSH configuration alone: %v", err)
	}
	if isOpenSSHEnabled(stateDir) {
		t.Fatal("expected OpenSSH disabled by default when tsnet-config.json is absent")
	}
	if err := os.MkdirAll(filepath.Join(stateDir, "tailnet"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "tailnet", "tsnet-config.json"), []byte(`{"openssh_enabled":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !isOpenSSHEnabled(stateDir) {
		t.Fatal("expected OpenSSH enabled when tsnet-config.json sets openssh_enabled=true")
	}
	if _, err := os.Stat(filepath.Join(prefix, "bin", "covey-ssh-shell")); err != nil {
		t.Fatalf("missing covey-ssh-shell: %v", err)
	}
	tmuxRaw, err := os.ReadFile(filepath.Join(home, ".tmux.conf"))
	if err != nil {
		t.Fatal(err)
	}
	tmuxCfg := string(tmuxRaw)
	if !strings.Contains(tmuxCfg, "COVEY_TMUX_V9") || !strings.Contains(tmuxCfg, "set -g status on") || !strings.Contains(tmuxCfg, "unbind-key -T root MouseDrag1Pane") || !strings.Contains(tmuxCfg, "bind-key -n M-v copy-mode") || !strings.Contains(tmuxCfg, filepath.Join(prefix, "lib")+":"+termuxSystemLibDir()) {
		t.Fatalf("unexpected tmux config: %s", tmuxCfg)
	}
}

func TestConfigureTermuxPrefixRefreshesAnExistingEnvironment(t *testing.T) {
	files := t.TempDir()
	state := filepath.Join(files, "covey")
	terminal := filepath.Join(files, "terminal")
	prefix := filepath.Join(terminal, "files", "usr")
	home := filepath.Join(terminal, "files", "home")
	cache := filepath.Join(terminal, "cache")
	t.Setenv("COVEY_APP_PACKAGE", "com.afzaltahir.covey")
	prepare := func(core string) {
		t.Helper()
		if err := configureTermuxPrefix(state, core, terminal, prefix, home, cache); err != nil {
			t.Fatal(err)
		}
	}
	prepare("/old/libcovey_core.so")
	marker := filepath.Join(prefix, termuxConfiguredMarker)
	if err := os.Rename(marker, filepath.Join(prefix, ".covey-configured-v4")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".bashrc", ".config/fish/config.fish", ".tmux.conf"} {
		path := filepath.Join(home, name)
		contents, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		libraryPrefix := "$PREFIX"
		if name == ".tmux.conf" {
			libraryPrefix = prefix
		}
		old := termuxSystemLibDir() + ":" + filepath.Join(libraryPrefix, "lib")
		legacy := strings.ReplaceAll(string(contents), termuxLDLibraryPath(libraryPrefix), old)
		if err := os.WriteFile(path, []byte(legacy+"\n# user customization\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	const activeCore = "/new/libcovey_core.so"
	prepare(activeCore)
	_, _, _, pkg, cli, ok := parseConfiguredSentinel(marker)
	if !ok || pkg != "com.afzaltahir.covey" || cli != activeCore {
		t.Fatalf("configuration marker did not record the active app and core: %q %q", pkg, cli)
	}
	for _, name := range []string{".bashrc", ".config/fish/config.fish", ".tmux.conf"} {
		contents, err := os.ReadFile(filepath.Join(home, name))
		if err != nil {
			t.Fatal(err)
		}
		libraryPrefix := "$PREFIX"
		if name == ".tmux.conf" {
			libraryPrefix = prefix
		}
		if !strings.Contains(string(contents), termuxLDLibraryPath(libraryPrefix)) ||
			!strings.Contains(string(contents), "# user customization") {
			t.Errorf("%s did not refresh the library order and preserve user configuration", name)
		}
	}
}

func TestConfigureTermuxPrefixAdaptsPackagesSudoAndPackageRename(t *testing.T) {
	tmp := t.TempDir()
	appDir1 := filepath.Join(tmp, "data", "user", "0", "com.example.alpha")
	state1 := filepath.Join(appDir1, "files", "covey")
	termRoot1 := filepath.Join(appDir1, "files", "terminal")
	prefix1 := filepath.Join(termRoot1, "files", "usr")
	home1 := filepath.Join(termRoot1, "files", "home")
	cache1 := filepath.Join(termRoot1, "cache")

	if err := os.MkdirAll(filepath.Join(prefix1, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(prefix1, "data", "data", "com.termux", "files", "usr", "share", "doc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prefix1, "data", "data", "com.termux", "files", "usr", "share", "doc", "note.txt"), []byte("from /data/data/com.termux/files/usr"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prefix1, "bin", "pkg"), []byte("#!/data/data/com.termux/files/usr/bin/bash\nPREFIX=/data/data/com.termux/files/usr\nHOME=/data/data/com.termux/files/home\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/data/data/com.termux/files/usr/bin/pkg", filepath.Join(prefix1, "bin", "pkg-alias")); err != nil {
		t.Fatal(err)
	}

	t.Setenv("COVEY_APP_PACKAGE", "com.example.alpha")
	if err := configureTermuxPrefix(state1, "/app/cli.bin", termRoot1, prefix1, home1, cache1); err != nil {
		t.Fatal(err)
	}

	pkgBytes, err := os.ReadFile(filepath.Join(prefix1, "bin", "pkg"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(pkgBytes), "com.termux") || !strings.Contains(string(pkgBytes), prefix1) || !strings.Contains(string(pkgBytes), home1) {
		t.Fatalf("pkg script was not adapted to %s: %s", prefix1, string(pkgBytes))
	}
	if linkTarget, err := os.Readlink(filepath.Join(prefix1, "bin", "pkg-alias")); err != nil || linkTarget != filepath.Join(prefix1, "bin", "pkg") {
		t.Fatalf("unexpected adapted symlink target: %q (%v)", linkTarget, err)
	}
	relocated, err := os.ReadFile(filepath.Join(prefix1, "share", "doc", "note.txt"))
	if err != nil || string(relocated) != "from "+prefix1 {
		t.Fatalf("unexpected relocated doc: %q (%v)", string(relocated), err)
	}
	aptConf, err := os.ReadFile(termuxAPTConfig(prefix1))
	if err != nil || !strings.Contains(string(aptConf), "DPkg::Post-Invoke") || !strings.Contains(string(aptConf), "termux-adapt") {
		t.Fatalf("expected DPkg::Post-Invoke termux-adapt in apt.conf: %s (%v)", string(aptConf), err)
	}
	sudoBytes, err := os.ReadFile(filepath.Join(home1, ".local", "bin", "sudo"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sudoBytes), prefix1) || !strings.Contains(string(sudoBytes), `exec "$SU_BIN" "$TARGET_USER" -c "$INNER"`) {
		t.Fatalf("unexpected sudo wrapper: %s", string(sudoBytes))
	}

	// Simulate future app package rename (com.example.alpha -> com.example.beta) with migrated terminal dir.
	appDir2 := filepath.Join(tmp, "data", "user", "0", "com.example.beta")
	state2 := filepath.Join(appDir2, "files", "covey")
	termRoot2 := filepath.Join(appDir2, "files", "terminal")
	prefix2 := filepath.Join(termRoot2, "files", "usr")
	home2 := filepath.Join(termRoot2, "files", "home")
	cache2 := filepath.Join(termRoot2, "cache")
	if err := os.MkdirAll(filepath.Join(appDir2, "files"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(termRoot1, termRoot2); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COVEY_APP_PACKAGE", "com.example.beta")
	if err := configureTermuxPrefix(state2, "/app2/cli.bin", termRoot2, prefix2, home2, cache2); err != nil {
		t.Fatal(err)
	}

	pkgBytes2, err := os.ReadFile(filepath.Join(prefix2, "bin", "pkg"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(pkgBytes2), "com.example.alpha") || !strings.Contains(string(pkgBytes2), prefix2) {
		t.Fatalf("pkg script did not re-adapt after package rename: %s", string(pkgBytes2))
	}
	if linkTarget2, err := os.Readlink(filepath.Join(prefix2, "bin", "pkg-alias")); err != nil || linkTarget2 != filepath.Join(prefix2, "bin", "pkg") {
		t.Fatalf("symlink did not re-adapt after package rename: %q (%v)", linkTarget2, err)
	}
	fish2, err := os.ReadFile(filepath.Join(home2, ".config", "fish", "config.fish"))
	if err != nil || !strings.Contains(string(fish2), "com.example.beta") || strings.Contains(string(fish2), "com.example.alpha") {
		t.Fatalf("fish config did not re-adapt after package rename: %s (%v)", string(fish2), err)
	}
}

func TestTermuxAPTHookInvokesAndroidPathAndKeepsUserConfig(t *testing.T) {
	root := t.TempDir()
	ctx := termuxAdaptContext{
		Prefix:   filepath.Join(root, "files", "usr"),
		CacheDir: filepath.Join(root, "cache"),
	}
	state := filepath.Join(root, "covey's state")
	cli := filepath.Join(root, "~~test== cli")
	legacy := filepath.Join(ctx.Prefix, "etc", "apt", "apt.conf")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	const userConfig = "APT::Get::Assume-Yes \"true\";\n"
	oldHook := "DPkg::Post-Invoke { \"env -u LD_LIBRARY_PATH -u LD_PRELOAD /app/cli --state /app/state termux-adapt || true\"; };\n"
	if err := os.WriteFile(legacy, []byte(userConfig+oldHook), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := configureTermuxAPT(state, cli, ctx); err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(termuxAPTConfig(ctx.Prefix))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(config), "\n") {
		if body, ok := strings.CutPrefix(line, "DPkg::Post-Invoke { "); ok {
			command, err := strconv.Unquote(strings.TrimSuffix(body, "; };"))
			if err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("sh", "-c", command).CombinedOutput()
			if want := "--state\n" + state + "\ntermux-adapt\n"; err != nil || string(out) != want {
				t.Fatalf("APT hook output %q (%v), want %q", out, err, want)
			}
			preserved, err := os.ReadFile(legacy)
			if err != nil || string(preserved) != userConfig {
				t.Fatalf("user config %q (%v), want %q", preserved, err, userConfig)
			}
			return
		}
	}
	t.Fatal("APT hook missing")
}

func TestTermuxSudoKeepsArgumentsAndTerminalHome(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires host Linux shell")
	}
	root := t.TempDir()
	ctx := termuxAdaptContext{
		AppPkg: "org.example.terminal",
		Prefix: filepath.Join(root, "files", "usr"),
		Home:   filepath.Join(root, "files", "home"),
	}
	bin := filepath.Join(ctx.Prefix, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "su"), []byte("#!/bin/sh\n[ \"$1\" = -c ] || exit 1\nexec /bin/sh -c \"$2\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	installTermuxRootWrappers(ctx)
	wrapper := filepath.Join(bin, "sudo")
	source, err := os.ReadFile(wrapper)
	if err != nil {
		t.Fatal(err)
	}
	// Route superuser through a fixture on the host. Android exercises discovery.
	script := strings.Replace(string(source), "/debug_ramdisk/su", shellSingleQuote(filepath.Join(bin, "su")), 1)
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	argument := "arg with 'quote' and trailing newline\n"
	cmd := exec.Command("sh", wrapper, "-H", "--", "/bin/sh", "-c",
		`printf '<%s>\n' "$1" "$HOME" "$TERMUX__HOME" "$TERMUX_APP__PACKAGE_NAME"`, "command", argument)
	cmd.Env = []string{"PATH=" + bin}
	out, err := cmd.CombinedOutput()
	want := fmt.Sprintf("<%s>\n</data/local/tmp>\n<%s>\n<%s>\n", argument, ctx.Home, ctx.AppPkg)
	if err != nil || string(out) != want {
		t.Fatalf("sudo output %q (%v), want %q", out, err, want)
	}
}

func TestPrepareLocalTerminalEnvironmentConfiguresLinuxSSH(t *testing.T) {
	stateDir := t.TempDir()
	_, _, homeDir, env, err := PrepareLocalTerminalEnvironment(stateDir, "/bin/sh")
	if err != nil {
		t.Fatalf("PrepareLocalTerminalEnvironment failed: %v", err)
	}
	if !strings.HasSuffix(homeDir, filepath.Join("terminal", "home")) {
		t.Fatalf("unexpected homeDir: %s", homeDir)
	}
	if len(env) == 0 {
		t.Fatal("expected non-empty terminal env")
	}
	sshCfgRaw, err := os.ReadFile(filepath.Join(homeDir, ".ssh", "config"))
	if err != nil {
		t.Fatalf("expected Linux terminal ssh config: %v", err)
	}
	sshCfg := string(sshCfgRaw)
	if !strings.Contains(sshCfg, "COVEY_LINUX_TSNET_SSH_V2") ||
		!strings.Contains(sshCfg, "agent-ssh-proxy") ||
		!strings.Contains(sshCfg, "agent-ssh-match") ||
		!strings.Contains(sshCfg, "Host 100.* *.ts.net fd7a:115c:a1e0:*") ||
		!strings.Contains(sshCfg, "tsnet-match") ||
		!strings.Contains(sshCfg, "tsnet-proxy") {
		t.Fatalf("unexpected Linux terminal ssh config: %s", sshCfg)
	}
}

func TestTermuxSSHDUsesSelectedLANAddress(t *testing.T) {
	address, err := termuxSSHListenAddress("wlan0", "192.168.1.10/24")
	if err != nil {
		t.Fatal(err)
	}
	config := termuxSSHDConfig("/prefix", "/home", address)
	if !strings.Contains(config, "ListenAddress 192.168.1.10\n") ||
		strings.Count(config, "ListenAddress ") != 1 {
		t.Fatal(config)
	}
	for _, name := range []string{"rmnet0", "tun0", "wg0", "tailscale0"} {
		if _, err := termuxSSHListenAddress(name, "192.168.1.10/24"); err == nil {
			t.Errorf("accepted non-LAN interface %s", name)
		}
	}
}

func TestConfigureTermuxPrefixInstallsStarshipFastfetchAndBash(t *testing.T) {
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	termRoot := filepath.Join(tmp, "terminal")
	prefix := filepath.Join(termRoot, "files", "usr")
	home := filepath.Join(termRoot, "files", "home")
	cache := filepath.Join(termRoot, "cache")
	if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	// First run with bash only (no fish yet) -> tmux defaults to bash.
	if err := os.WriteFile(filepath.Join(prefix, "bin", "bash"), []byte("#!/system/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := configureTermuxPrefix(stateDir, "/app/cli.bin", termRoot, prefix, home, cache); err != nil {
		t.Fatal(err)
	}
	tmuxBefore, err := os.ReadFile(filepath.Join(home, ".tmux.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tmuxBefore), filepath.Join(prefix, "bin", "bash")) {
		t.Fatalf("expected bash default-shell before fish is installed: %s", string(tmuxBefore))
	}

	// Install executable fish -> re-running configureTermuxPrefix upgrades tmux default-shell to fish.
	if err := os.WriteFile(filepath.Join(prefix, "bin", "fish"), []byte("#!/system/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := configureTermuxPrefix(stateDir, "/app/cli.bin", termRoot, prefix, home, cache); err != nil {
		t.Fatal(err)
	}
	tmuxAfter, err := os.ReadFile(filepath.Join(home, ".tmux.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tmuxAfter), filepath.Join(prefix, "bin", "fish")) {
		t.Fatalf("expected fish default-shell after fish is installed: %s", string(tmuxAfter))
	}

	starshipCfg, err := os.ReadFile(filepath.Join(home, ".config", "starship.toml"))
	if err != nil || !strings.Contains(string(starshipCfg), termuxStarshipSentinel) {
		t.Fatalf("missing starship.toml: %v", err)
	}
	fastfetchCfg, err := os.ReadFile(filepath.Join(home, ".config", "fastfetch", "config.jsonc"))
	if err != nil || !strings.Contains(string(fastfetchCfg), termuxFastfetchSentinel) {
		t.Fatalf("missing fastfetch config.jsonc: %v", err)
	}
	bashrc, err := os.ReadFile(filepath.Join(home, ".bashrc"))
	if err != nil || !strings.Contains(string(bashrc), "starship init bash") {
		t.Fatalf("missing bashrc starship init: %v", err)
	}
	fishCfg, err := os.ReadFile(filepath.Join(home, ".config", "fish", "config.fish"))
	if err != nil || !strings.Contains(string(fishCfg), "starship init fish | source") || !strings.Contains(string(fishCfg), "fastfetch") {
		t.Fatalf("unexpected fish config: %s (%v)", string(fishCfg), err)
	}
}

func TestTermuxManagedConfigRefreshesAfterAPKReplacement(t *testing.T) {
	root := t.TempDir()
	termRoot := filepath.Join(root, "terminal")
	prefix := filepath.Join(termRoot, "files", "usr")
	home := filepath.Join(termRoot, "files", "home")
	cache := filepath.Join(termRoot, "cache")
	state := filepath.Join(root, "covey")
	for _, version := range []string{"old-apk", "new-apk"} {
		native := filepath.Join(root, version)
		if err := os.Mkdir(native, 0700); err != nil {
			t.Fatal(err)
		}
		adapter := filepath.Join(native, "libcovey_termux_adapt.so")
		if err := os.WriteFile(adapter, nil, 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("COVEY_NATIVE_LIB_DIR", native)
		cli := filepath.Join(native, "libcovey_core.so")
		if err := configureTermuxPrefix(state, cli, termRoot, prefix, home, cache); err != nil {
			t.Fatal(err)
		}
	}
	for _, pair := range [][2]string{
		{filepath.Join(home, ".tmux.conf"), "libcovey_termux_adapt.so"},
		{filepath.Join(prefix, "bin", "tsnet"), "libcovey_core.so"},
	} {
		config, err := os.ReadFile(pair[0])
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(config), "old-apk") || !strings.Contains(string(config), filepath.Join(root, "new-apk", pair[1])) {
			t.Fatalf("%s did not refresh its APK path", pair[0])
		}
	}
	global, err := os.ReadFile(filepath.Join(prefix, "etc", "ssh", "ssh_config"))
	if err != nil || strings.Contains(string(global), "ProxyCommand") ||
		!strings.Contains(string(global), filepath.Join(home, ".ssh", "config")) {
		t.Fatalf("system SSH config should include the managed user rules once: %v", err)
	}
}

func TestTermuxFastfetchMigrationKeepsUserLauncher(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "covey")
	terminal := filepath.Join(root, "terminal")
	prefix := filepath.Join(terminal, "files", "usr")
	home := filepath.Join(terminal, "files", "home")
	cache := filepath.Join(terminal, "cache")
	configure := func() {
		t.Helper()
		if err := configureTermuxPrefix(state, "/app/libcovey_core.so", terminal, prefix, home, cache); err != nil {
			t.Fatal(err)
		}
	}
	configure()
	marker := filepath.Join(prefix, termuxConfiguredMarker)
	if err := os.Rename(marker, filepath.Join(prefix, ".covey-configured-v5")); err != nil {
		t.Fatal(err)
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	launcher := filepath.Join(prefix, "bin", "covey-fastfetch")
	if err := os.Remove(launcher); err != nil {
		t.Fatal(err)
	}
	configs := []string{filepath.Join(home, ".bashrc"), filepath.Join(home, ".config", "fish", "config.fish")}
	for _, path := range configs {
		data := strings.ReplaceAll(read(path), `"$PREFIX/bin/covey-fastfetch"`, "fastfetch")
		if err := os.WriteFile(path, []byte(data+"\n# custom setting\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	shortcut := filepath.Join(home, ".local", "bin", "fastfetch")
	const userLauncher = "#!/system/bin/sh\n# custom fastfetch\n"
	if err := os.WriteFile(shortcut, []byte(userLauncher), 0o755); err != nil {
		t.Fatal(err)
	}
	configure()
	if !isExecutableFile(launcher) || !strings.Contains(read(launcher), termuxSystemLibDir()+":"+filepath.Join(prefix, "lib")) {
		t.Fatal("migration did not install the Android-first launcher")
	}
	if read(shortcut) != userLauncher {
		t.Fatal("migration overwrote the user's launcher")
	}
	for _, path := range configs {
		data := read(path)
		if strings.Count(data, `"$PREFIX/bin/covey-fastfetch"`) != 2 ||
			!strings.Contains(data, "# custom setting") || !strings.Contains(data, termuxLDLibraryPath("$PREFIX")) {
			t.Fatalf("migration did not preserve %s while updating the startup banner", path)
		}
	}
}

func TestReconnectPaneOnlyRetriesAConnectionThatWorked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	dir := t.TempDir()
	fake := filepath.Join(dir, "ssh")
	run := func(body string) (string, int) {
		t.Helper()
		if err := os.WriteFile(fake, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("/bin/sh", "-c", reconnectSSHInPane, "covey", "/bin/sh", fake)
		cmd.Stdin = strings.NewReader("")
		out, _ := cmd.CombinedOutput()
		return string(out), cmd.ProcessState.ExitCode()
	}
	// A clean exit (the remote shell ended or detached) closes the tab.
	if out, code := run("exit 0"); code != 0 || strings.Contains(out, "Reconnecting") {
		t.Fatalf("clean exit: %d %q", code, out)
	}
	// A first attempt that never connects keeps the diagnostic instead of looping.
	if out, code := run("exit 255"); code != 255 || strings.Contains(out, "Reconnecting") || !strings.Contains(out, "SSH exited (255)") {
		t.Fatalf("failed first connection: %d %q", code, out)
	}
	// A remote command's own status is not a lost connection.
	if out, code := run("exit 3"); code != 3 || strings.Contains(out, "Reconnecting") {
		t.Fatalf("remote status: %d %q", code, out)
	}
}

func TestAgentSSHKeepsConnectionsAliveBrieflyAndPeerLast(t *testing.T) {
	if runtime.GOOS == "android" {
		t.Skip("uses the host OpenSSH")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no OpenSSH")
	}
	peer := strings.Repeat("a", 64)
	_, args, err := agentSSHCommand(t.TempDir(), t.TempDir(), RemoteTerminalTarget{Peer: peer})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "ServerAliveInterval=20") || !strings.Contains(joined, "ServerAliveCountMax=6") || args[len(args)-1] != "db."+peer {
		t.Fatalf("unexpected ssh args: %v", args)
	}
}
