// Tests Maintain over the real Agent SSH server with a temporary HOME and stub systemd tools.
package bootstrap

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"covey/internal/sshserver"

	"github.com/cespare/xxhash/v2"
)

// fakeCLIEnv makes this test binary act as covey-core for the scripts under test.
const fakeCLIEnv = "COVEY_TEST_FAKE_CLI"

func init() {
	if os.Getenv(fakeCLIEnv) == "" {
		return
	}
	args := os.Args[1:]
	log := os.Getenv("COVEY_TEST_LOG")
	if f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintln(f, strings.Join(args, " "))
		f.Close()
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--state":
			i++
		case "version":
			fmt.Println(`{"name":"covey-core"}`)
			os.Exit(0)
		case "checksum":
			f, err := os.Open(args[i+1])
			if err != nil {
				os.Exit(1)
			}
			h := xxhash.New()
			_, _ = io.Copy(h, f)
			fmt.Printf("{\"xxh64\":\"%016x\"}\n", h.Sum64())
			os.Exit(0)
		default:
			fmt.Println("{}")
			os.Exit(0)
		}
	}
	os.Exit(0)
}

type maintainEnv struct {
	home, state, artifacts, log string
	self                        string
}

// thisLinux is the artifact folder of the computer the test runs on.
func thisLinux() string {
	if runtime.GOARCH == "arm64" {
		return "linux-aarch64"
	}
	return "linux-x86_64"
}

func newMaintainEnv(t *testing.T) maintainEnv {
	t.Helper()
	root := t.TempDir()
	e := maintainEnv{home: filepath.Join(root, "home"), artifacts: filepath.Join(root, "artifacts"), log: filepath.Join(root, "calls.log")}
	e.state = filepath.Join(e.home, ".local", "share", "covey")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	e.self = self
	stubs := filepath.Join(root, "stubs")
	for _, dir := range []string{stubs, filepath.Join(e.state, "bin"), filepath.Join(e.home, ".config", "systemd", "user"), filepath.Join(e.artifacts, thisLinux())} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cli := fmt.Sprintf("#!/bin/sh\n# installed build\n%s=1 COVEY_TEST_LOG=%s exec %s \"$@\"\n", fakeCLIEnv, e.log, self)
	write(t, filepath.Join(e.state, "bin", "covey-core"), cli, 0o755)
	write(t, filepath.Join(e.artifacts, thisLinux(), "covey-core"), strings.Replace(cli, "installed build", "new build", 1), 0o755)
	for _, tool := range []string{"systemd-run", "systemctl"} {
		write(t, filepath.Join(stubs, tool), "#!/bin/sh\necho \""+tool+" $*\" >> "+e.log+"\n", 0o755)
	}
	t.Setenv("HOME", e.home)
	t.Setenv("SHELL", "/bin/bash")
	t.Setenv("PATH", stubs+":"+os.Getenv("PATH"))
	t.Setenv("XDG_DATA_HOME", "")
	return e
}

func (e maintainEnv) managed(t *testing.T) {
	write(t, filepath.Join(e.home, ".config", "systemd", "user", AgentUnit),
		"[Service]\nExecStart="+e.state+"/bin/covey-core agent --state "+e.state+" --interface auto --lan-cidr auto --port 8731\n", 0o644)
}

func write(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// maintainOverAgentSSH runs Maintain against the in-process Agent SSH server, as a paired
// device's stream would.
func maintainOverAgentSSH(t *testing.T, e maintainEnv, req MaintainRequest) (MaintainResult, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		server, err := ln.Accept()
		if err != nil {
			return
		}
		_ = sshserver.HandleMTLSConn(ctx, server, filepath.Join(e.home, "var"), "peer-1")
	}()
	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	req.LocalArtifacts = e.artifacts
	res, err := Maintain(ctx, client, req)
	_ = client.Close()
	<-done
	return res, err
}

func TestMaintainUpgradesCoreVerifiedAndRestartsOutsideTheAgent(t *testing.T) {
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("needs bash")
	}
	e := newMaintainEnv(t)
	e.managed(t)
	res, err := maintainOverAgentSSH(t, e, MaintainRequest{Core: true})
	if err != nil {
		t.Fatal(err)
	}
	installed, _ := os.ReadFile(filepath.Join(e.state, "bin", "covey-core"))
	if !strings.Contains(string(installed), "new build") {
		t.Fatalf("covey-core was not replaced: %q", installed)
	}
	want, _ := fileXXH64(filepath.Join(e.artifacts, thisLinux(), "covey-core"))
	if res.CoreXXH64 != want || !res.Restarting {
		t.Fatalf("result %+v, want XXH64 %s and a restart", res, want)
	}
	if _, err := os.Stat(filepath.Join(e.state, "bin", ".covey-upgrade")); !os.IsNotExist(err) {
		t.Fatalf("staged upload left behind: %v", err)
	}
	calls, _ := os.ReadFile(e.log)
	if !strings.Contains(string(calls), "systemd-run --user --quiet --collect --on-active=2 systemctl --user restart covey-agent.service") {
		t.Fatalf("restart was not scheduled outside the agent: %s", calls)
	}
	if strings.Contains(string(calls), "\nsystemctl --user restart") || strings.HasPrefix(string(calls), "systemctl --user restart") {
		t.Fatalf("restarted the agent from its own session: %s", calls)
	}
}

func TestMaintainRefusesAnUnmanagedAgent(t *testing.T) {
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("needs bash")
	}
	e := newMaintainEnv(t)
	if _, err := maintainOverAgentSSH(t, e, MaintainRequest{Core: true}); err == nil || !strings.Contains(err.Error(), "systemd user service") {
		t.Fatalf("an agent outside covey-agent.service was replaced: %v", err)
	}
	installed, _ := os.ReadFile(filepath.Join(e.state, "bin", "covey-core"))
	if !strings.Contains(string(installed), "installed build") {
		t.Fatal("covey-core changed")
	}
}

func TestMaintainGhostRemovesOnlyTheDesktopApp(t *testing.T) {
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("needs bash")
	}
	e := newMaintainEnv(t)
	e.managed(t)
	data := filepath.Join(e.home, ".local", "share")
	write(t, filepath.Join(e.state, "app", "covey"), "#!/bin/sh\n", 0o755)
	write(t, filepath.Join(data, "applications", "covey.desktop"), "[Desktop Entry]\n", 0o644)
	write(t, filepath.Join(e.home, ".local", "bin", "covey"), "#!/bin/sh\n# covey-cli-wrapper (managed by Covey)\n", 0o755)
	write(t, filepath.Join(e.home, ".local", "bin", "other"), "#!/bin/sh\n", 0o755)
	res, err := maintainOverAgentSSH(t, e, MaintainRequest{Ghost: true, Access: []string{"ssh", "files:read"}, Me: "me-1"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Ghost || !res.AccessSet {
		t.Fatalf("result %+v", res)
	}
	for _, gone := range []string{filepath.Join(e.state, "app"), filepath.Join(data, "applications", "covey.desktop"), filepath.Join(e.home, ".local", "bin", "covey")} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%s still exists", gone)
		}
	}
	for _, kept := range []string{filepath.Join(e.state, "bin", "covey-core"), filepath.Join(e.home, ".config", "systemd", "user", AgentUnit), filepath.Join(e.home, ".local", "bin", "other")} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("%s was removed: %v", kept, err)
		}
	}
	calls, _ := os.ReadFile(e.log)
	if !strings.Contains(string(calls), "access me-1 set ssh,files:read") || !strings.Contains(string(calls), "tray autostart off") {
		t.Fatalf("calls: %s", calls)
	}
}

func TestMaintainInstallsTheAppFromThisComputersBundle(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("the desktop app is only bundled for Linux x86_64")
	}
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("needs bash")
	}
	e := newMaintainEnv(t)
	bundle := filepath.Join(t.TempDir(), "bundle")
	write(t, filepath.Join(bundle, "covey"), "#!/bin/sh\necho app\n", 0o755)
	write(t, filepath.Join(bundle, "lib", "libapp.so"), "elf", 0o644)
	if err := os.Symlink("libapp.so", filepath.Join(bundle, "lib", "libapp.so.1")); err != nil {
		t.Fatal(err)
	}
	res, err := maintainOverAgentSSH(t, e, MaintainRequest{App: true, AppBundleDir: bundle})
	if err != nil {
		t.Fatal(err)
	}
	if !res.AppInstalled || res.AppError != "" {
		t.Fatalf("result %+v", res)
	}
	app := filepath.Join(e.state, "app")
	if st, err := os.Stat(filepath.Join(app, "covey")); err != nil || st.Mode()&0o111 == 0 {
		t.Fatalf("app executable missing: %v", err)
	}
	if target, err := os.Readlink(filepath.Join(app, "lib", "libapp.so.1")); err != nil || target != "libapp.so" {
		t.Fatalf("symlink not kept: %q %v", target, err)
	}
	if _, err := maintainOverAgentSSH(t, e, MaintainRequest{App: true, Ghost: true}); err == nil {
		t.Fatal("app and ghost together were accepted")
	}
}

func TestGhostInstallNeedsPairing(t *testing.T) {
	_, err := Bootstrap(context.Background(), nil, nil, Request{Host: "lab", Ghost: true, InstallSystemd: true})
	if err == nil || !strings.Contains(err.Error(), "ghost mode") {
		t.Fatalf("ghost install without pairing: %v", err)
	}
}
