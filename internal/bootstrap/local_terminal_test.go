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

	if _, err := os.Stat(filepath.Join(home, ".local", "bin", "ssh")); !os.IsNotExist(err) {
		t.Fatalf("Termux's ssh needs no wrapper: %v", err)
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
	if !strings.Contains(tmuxCfg, "COVEY_TMUX_V11") || !strings.Contains(tmuxCfg, "set -g status on") || !strings.Contains(tmuxCfg, "unbind-key -T root MouseDrag1Pane") || !strings.Contains(tmuxCfg, "bind-key -n M-v copy-mode") || strings.Contains(tmuxCfg, "LD_LIBRARY_PATH") {
		t.Fatalf("unexpected tmux config: %s", tmuxCfg)
	}
	if !strings.Contains(tmuxCfg, "set -g status-right '#("+filepath.Join(prefix, "bin", "covey")+" tmux-tabs refresh #{q:session_name})'") || strings.Contains(tmuxCfg, "%!") {
		t.Fatalf("tmux config does not run covey tmux-tabs from status-right: %s", tmuxCfg)
	}
}

// Termux sets no LD_LIBRARY_PATH and preloads termux-exec. A prefix configured
// by a com.afzaltahir.covey build is rewritten that way once.
func TestConfigureTermuxPrefixDropsTheOldPackageLayer(t *testing.T) {
	data := filepath.Join(t.TempDir(), "com.termux")
	state := filepath.Join(data, "files", "covey")
	prefix := filepath.Join(data, "files", "usr")
	home := filepath.Join(data, "files", "home")
	cache := filepath.Join(data, "cache")
	t.Setenv("COVEY_APP_PACKAGE", "com.termux")
	preload := filepath.Join(prefix, "lib", "libtermux-exec-ld-preload.so")
	legacy := map[string]string{
		filepath.Join(prefix, ".covey-configured-v6"):          "prefix=" + prefix + "\nhome=" + home + "\ncache=" + cache + "\npkg=com.termux\ncli=/old/cli\n",
		filepath.Join(prefix, "etc", "covey", "apt.conf"):      "DPkg::Post-Invoke { \"exec /old/cli termux-adapt\"; };\n",
		filepath.Join(prefix, "etc", "covey", "mirrors.json"):  "{}\n",
		filepath.Join(data, "files", "covey-lib", "libold.so"): "",
		filepath.Join(home, ".local", "bin", "ssh"):            "#!/system/bin/sh\nCFG=x\nREAL_SSH=y\nHAS_F=0\n",
		filepath.Join(home, ".tmux.conf"):                      "# COVEY_TMUX_V9\nset-environment -g LD_LIBRARY_PATH x\nset-environment -g STARSHIP_CONFIG x\n",
		filepath.Join(home, ".config", "fish", "config.fish"):  "# Covey integrated Terminal (COVEY_FISH_V3)\nset -gx LD_LIBRARY_PATH x\nset -gx COVEY_TERMUX_ADAPT_SO y\n",
		preload: "",
	}
	for path, body := range legacy {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const cli = "/new/libcovey_core.so"
	if err := configureTermuxPrefix(state, cli, data, prefix, home, cache); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{".covey-configured-v6", "etc/covey/apt.conf"} {
		if _, err := os.Stat(filepath.Join(prefix, gone)); !os.IsNotExist(err) {
			t.Errorf("%s survived (%v)", gone, err)
		}
	}
	for _, gone := range []string{filepath.Join(data, "files", "covey-lib"), filepath.Join(home, ".local", "bin", "ssh")} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%s survived (%v)", gone, err)
		}
	}
	if _, err := os.Stat(filepath.Join(prefix, "etc", "covey", "mirrors.json")); err != nil {
		t.Errorf("mirror choice was removed: %v", err)
	}
	if _, _, _, pkg, got, ok := parseConfiguredSentinel(filepath.Join(prefix, termuxConfiguredMarker)); !ok || pkg != "com.termux" || got != cli {
		t.Fatalf("marker %q %q %v", pkg, got, ok)
	}
	for _, name := range []string{".bashrc", ".config/fish/config.fish", ".tmux.conf", "../usr/bin/covey-ssh-shell", ".local/bin/sudo"} {
		raw, err := os.ReadFile(filepath.Join(home, name))
		if err != nil {
			t.Fatal(err)
		}
		for _, stale := range []string{"LD_LIBRARY_PATH=", "LD_LIBRARY_PATH ", "COVEY_TERMUX_ADAPT_SO", "APT_CONFIG", "DPKG_ADMINDIR", "termux-adapt"} {
			if strings.Contains(string(raw), stale) {
				t.Errorf("%s still sets %s", name, stale)
			}
		}
		if name != ".bashrc" && !strings.Contains(string(raw), preload) {
			t.Errorf("%s does not preload termux-exec", name)
		}
	}
}

func TestTermuxEnvironmentLeavesLibrariesToRunpath(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "usr")
	if got := termuxExecPreload(prefix); got != "" {
		t.Fatalf("preload without termux-exec: %q", got)
	}
	if err := os.MkdirAll(filepath.Join(prefix, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	v1 := filepath.Join(prefix, "lib", "libtermux-exec.so")
	if err := os.WriteFile(v1, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := termuxExecPreload(prefix); got != v1 {
		t.Fatalf("v1 preload %q", got)
	}
	v2 := filepath.Join(prefix, "lib", "libtermux-exec-ld-preload.so")
	if err := os.WriteFile(v2, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := termuxExecPreload(prefix); got != v2 {
		t.Fatalf("v2 preload %q", got)
	}
}

func TestTermuxSudoKeepsArgumentsAndTerminalHome(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires host Linux shell")
	}
	root := t.TempDir()
	ctx := termuxContext{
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
	config := termuxSSHDConfig("/prefix", "/home", address, "")
	if !strings.Contains(config, "ListenAddress 192.168.1.10\n") ||
		strings.Count(config, "ListenAddress ") != 1 {
		t.Fatal(config)
	}
	// With the device key, OpenSSH presents it instead of Termux's own ed25519 key.
	prefix := t.TempDir()
	_ = os.MkdirAll(filepath.Join(prefix, "etc", "ssh"), 0o700)
	_ = os.WriteFile(filepath.Join(prefix, "etc", "ssh", "ssh_host_ed25519_key"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(prefix, "etc", "ssh", "ssh_host_rsa_key"), []byte("x"), 0o600)
	device := filepath.Join(t.TempDir(), "covey_host_ed25519_key")
	_ = os.WriteFile(device, []byte("x"), 0o600)
	config = termuxSSHDConfig(prefix, "/home", address, device)
	if !strings.Contains(config, "HostKey "+device+"\n") ||
		strings.Contains(config, "etc/ssh/ssh_host_ed25519_key") ||
		!strings.Contains(config, "etc/ssh/ssh_host_rsa_key") {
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
		t.Setenv("COVEY_NATIVE_LIB_DIR", native)
		cli := filepath.Join(native, "libcovey_core.so")
		if err := configureTermuxPrefix(state, cli, termRoot, prefix, home, cache); err != nil {
			t.Fatal(err)
		}
	}
	for _, pair := range [][2]string{
		{filepath.Join(prefix, "bin", "tsnet"), "libcovey_core.so"},
		{filepath.Join(prefix, "bin", "covey-ssh-shell"), "libcovey_core.so"},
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
