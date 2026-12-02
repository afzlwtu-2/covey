package agents

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeBin writes an executable script into dir.
func fakeBin(t *testing.T, dir, name, script string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

type setupRig struct {
	m     *Manager
	state string
	bin   string // a directory on the launch PATH
	runs  chan InstallStep
	fail  string // label of a step that fails
}

func newSetupRig(t *testing.T, goos string, providers []Provider) *setupRig {
	t.Helper()
	r := &setupRig{state: t.TempDir(), bin: t.TempDir(), runs: make(chan InstallStep, 16)}
	m, err := NewManager(Options{StateDir: r.state, GOOS: goos, Providers: providers,
		Env: func() []string { return []string{"PATH=" + r.bin, "HOME=" + r.bin} },
		RunStep: func(ctx context.Context, st InstallStep, env []string, log io.Writer) error {
			r.runs <- st
			fmt.Fprintf(log, "ran %s\n", st.Label)
			if st.Label == r.fail {
				return errors.New("exit status 1")
			}
			if st.Argv[0] == "npm" { // the package's command appears in Covey's prefix
				pkg := strings.TrimSuffix(st.Argv[len(st.Argv)-1], "@latest")
				for _, p := range providers {
					if p.Package == pkg {
						fakeBin(t, filepath.Join(envValue(env, "COVEY_TEST_TOOLS")), p.Command, "exit 0")
					}
				}
			}
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	r.m = m
	return r
}

func (r *setupRig) waitJob(t *testing.T, id string) InstallJob {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range r.m.Setup(context.Background()).Providers {
			if p.ID == id && p.Job != nil && (p.Job.State == "done" || p.Job.State == "failed") {
				return *p.Job
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("install of %s did not finish", id)
	return InstallJob{}
}

func argvs(steps []InstallStep) []string {
	var out []string
	for _, s := range steps {
		out = append(out, strings.Join(s.Argv, " "))
	}
	return out
}

var npmProviders = []Provider{
	{ID: "qwen", Label: "Qwen Code", Command: "qwen", Args: []string{"--acp"}, Package: "@qwen-code/qwen-code"},
	{ID: "codex", Label: "Codex", Command: "codex-acp", Package: "@agentclientprotocol/codex-acp"},
	{ID: "claude", Label: "Claude", Command: "claude-agent-acp", Package: "@agentclientprotocol/claude-agent-acp"},
	{ID: "agy", Label: "Antigravity", Command: "agy", Args: []string{"acp"}},
}

func TestSetupOffByDefaultAndSwitches(t *testing.T) {
	r := newSetupRig(t, "linux", npmProviders)
	fakeBin(t, r.bin, "qwen", "exit 0")
	st := r.m.Setup(context.Background())
	if st.Enabled {
		t.Fatal("agents must be off until the user turns them on")
	}
	if _, err := r.m.Create(CreateRequest{ProviderID: "qwen", Cwd: r.bin}); err == nil || !strings.Contains(err.Error(), "turned off") {
		t.Fatalf("create while off: %v", err)
	}
	on, off := true, false
	if _, err := r.m.UpdateSetup(context.Background(), SetupUpdate{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	// Installed providers default to on; an explicit switch wins.
	for _, p := range r.m.Providers(context.Background()) {
		if p.ID == "qwen" && !p.Enabled {
			t.Fatal("installed qwen should be on by default")
		}
		if p.ID == "codex" && p.Enabled {
			t.Fatal("uninstalled codex must not be on")
		}
	}
	if _, err := r.m.UpdateSetup(context.Background(), SetupUpdate{Providers: map[string]bool{"qwen": false}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Create(CreateRequest{ProviderID: "qwen", Cwd: r.bin}); err == nil || !strings.Contains(err.Error(), "switched off") {
		t.Fatalf("create with qwen off: %v", err)
	}
	if _, err := r.m.UpdateSetup(context.Background(), SetupUpdate{Enabled: &off, Providers: map[string]bool{"nope": true}}); err == nil {
		t.Fatal("unknown provider accepted")
	}
	raw, _ := os.ReadFile(filepath.Join(r.state, "agents", "settings.json"))
	if fi, _ := os.Stat(filepath.Join(r.state, "agents", "settings.json")); fi.Mode().Perm() != 0o600 || !strings.Contains(string(raw), `"qwen": false`) {
		t.Fatalf("settings file: %v %s", fi.Mode(), raw)
	}
}

func TestSwitchOnInstallsIntoCoveyPrefix(t *testing.T) {
	r := newSetupRig(t, "linux", npmProviders)
	fakeBin(t, r.bin, "node", "echo v24.1.0")
	fakeBin(t, r.bin, "npm", "exit 0")
	fakeBin(t, r.bin, "claude", "exit 0")
	r.m.opts.Env = func() []string {
		return []string{"PATH=" + r.bin, "HOME=" + r.bin, "COVEY_TEST_TOOLS=" + r.m.toolsBin()}
	}
	on := true
	if _, err := r.m.UpdateSetup(context.Background(), SetupUpdate{Enabled: &on, Providers: map[string]bool{"claude": true}}); err != nil {
		t.Fatal(err)
	}
	job := r.waitJob(t, "claude")
	if job.State != "done" {
		t.Fatalf("job: %+v", job)
	}
	st := <-r.runs
	want := "npm install --prefix " + r.m.ToolsDir() + " --no-fund --no-audit --loglevel=error --omit=dev --omit=optional @agentclientprotocol/claude-agent-acp@latest"
	if got := strings.Join(st.Argv, " "); got != want {
		t.Fatalf("argv\n got %s\nwant %s", got, want)
	}
	env := r.m.launchEnv()
	if envValue(env, "CLAUDE_CODE_EXECUTABLE") != filepath.Join(r.bin, "claude") || !strings.HasSuffix(envValue(env, "PATH"), r.m.toolsBin()) {
		t.Fatalf("launch env: %v", env)
	}
	for _, p := range r.m.Providers(context.Background()) {
		if p.ID == "claude" && (!p.Installed || !p.Enabled) {
			t.Fatalf("claude after install: %+v", p)
		}
	}
}

func TestInstallFailureKeepsLog(t *testing.T) {
	r := newSetupRig(t, "linux", npmProviders)
	fakeBin(t, r.bin, "node", "echo v22.3.0")
	fakeBin(t, r.bin, "npm", "exit 0")
	r.fail = "Install @qwen-code/qwen-code"
	if err := r.m.StartInstall(context.Background(), "qwen"); err != nil {
		t.Fatal(err)
	}
	job := r.waitJob(t, "qwen")
	if job.State != "failed" || !strings.Contains(job.Error, "failed: exit status 1") || !strings.Contains(job.Log, "ran Install @qwen-code/qwen-code") {
		t.Fatalf("job: %+v", job)
	}
}

func TestLinuxPlans(t *testing.T) {
	r := newSetupRig(t, "linux", npmProviders)
	ctx := context.Background()
	env := r.m.launchEnv()
	r.m.opts.GOARCH = "riscv64" // Covey has no Node download for it
	if _, err := r.m.installPlan(ctx, npmProviders[0], env); err == nil || !strings.Contains(err.Error(), "Node.js 22") {
		t.Fatalf("no node, no download: %v", err)
	}
	r.m.opts.GOARCH = "amd64"
	plan, err := r.m.installPlan(ctx, npmProviders[0], env)
	if err != nil || len(plan) != 2 || plan[0].Do == nil || !strings.Contains(plan[0].Label, "Node.js 22") {
		t.Fatalf("no node: a private Node is installed first: %+v %v", plan, err)
	}
	fakeBin(t, r.bin, "node", "echo v18.19.0")
	fakeBin(t, r.bin, "npm", "exit 0")
	if plan, err = r.m.installPlan(ctx, npmProviders[0], env); err != nil || plan[0].Do == nil {
		t.Fatalf("old node is replaced by a private one: %+v %v", plan, err)
	}
	if _, err := r.m.installPlan(ctx, npmProviders[3], env); err == nil || !strings.Contains(err.Error(), "install it yourself") {
		t.Fatalf("agy: %v", err)
	}
	if err := r.m.StartInstall(ctx, "agy"); err == nil || !strings.Contains(err.Error(), "install it yourself") {
		t.Fatalf("agy install: %v", err)
	}
}

func TestAndroidPlans(t *testing.T) {
	r := newSetupRig(t, "android", npmProviders)
	ctx := context.Background()
	st := r.m.Setup(ctx)
	if st.TerminalReady {
		t.Fatal("no apt-get: terminal is not ready")
	}
	for _, p := range st.Providers {
		switch p.ID {
		case "qwen", "codex":
			if !p.Installable || p.Note != "Covey sets up its terminal first" {
				t.Fatalf("%s before Termux: %+v", p.ID, p)
			}
		case "claude", "agy":
			if p.Installable {
				t.Fatalf("%s must not be installable on Android: %+v", p.ID, p)
			}
		}
	}
	if err := r.m.StartInstall(ctx, "qwen"); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatalf("install before Termux: %v", err)
	}
	fakeBin(t, r.bin, "apt-get", "exit 0")
	steps, err := r.m.installPlan(ctx, npmProviders[1], r.m.launchEnv())
	if err != nil {
		t.Fatal(err)
	}
	got := argvs(steps)
	if len(got) != 3 || got[0] != "apt-get update" ||
		got[1] != "apt-get install -y -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold nodejs-lts codex" ||
		!strings.HasSuffix(got[2], "@agentclientprotocol/codex-acp@latest") {
		t.Fatalf("codex plan: %q", got)
	}
	fakeBin(t, r.bin, "node", "echo v24.22.3")
	fakeBin(t, r.bin, "npm", "exit 0")
	fakeBin(t, r.bin, "codex", "exit 0")
	steps, _ = r.m.installPlan(ctx, npmProviders[1], r.m.launchEnv())
	if got := argvs(steps); len(got) != 1 || slices.Contains(got, "apt-get update") {
		t.Fatalf("plan with node and codex present: %q", got)
	}
	if v := envValue(r.m.launchEnv(), "CODEX_PATH"); v != filepath.Join(r.bin, "codex") {
		t.Fatalf("CODEX_PATH = %q", v)
	}
}

func TestSetupAPI(t *testing.T) {
	h := newHarness(t, "")
	code, out := h.do(http.MethodGet, "/setup", nil)
	if code != 200 || out["enabled"] != true || out["providers"] == nil {
		t.Fatalf("GET setup: %d %v", code, out)
	}
	code, out = h.do(http.MethodPut, "/setup", map[string]any{"enabled": false})
	if code != 200 || out["enabled"] != false {
		t.Fatalf("PUT setup: %d %v", code, out)
	}
	code, out = h.do(http.MethodPost, "/setup/providers/nope/install", nil)
	if code != 400 || out["code"] != "unknown_provider" {
		t.Fatalf("install unknown: %d %v", code, out)
	}
	code, out = h.do(http.MethodPost, "/sessions", map[string]any{"providerId": "fake", "cwd": h.cwd, "prompt": "hello"})
	if code != 409 || out["code"] != "agents_off" {
		t.Fatalf("create while off: %d %v", code, out)
	}
}

func TestExecTargetResolvesMissingInterpreters(t *testing.T) {
	bin := t.TempDir()
	node := fakeBin(t, bin, "node", "exit 0")
	env := []string{"PATH=" + bin}
	write := func(name, shebang string) string {
		p := filepath.Join(bin, name)
		if err := os.WriteFile(p, []byte(shebang+"\nconsole.log(1)\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// Android: /usr/bin/env does not exist there; simulate with a path that does not exist.
	script := write("agent", "#!/nonexistent/bin/env node")
	if target, argv := execTarget(script, []string{"--acp"}, env); target != node || !slices.Equal(argv, []string{script, "--acp"}) {
		t.Fatalf("env shebang: %s %q", target, argv)
	}
	script = write("agent2", "#!/nonexistent/bin/env -S node --no-warnings")
	if target, argv := execTarget(script, nil, env); target != node || !slices.Equal(argv, []string{"--no-warnings", script}) {
		t.Fatalf("env -S shebang: %s %q", target, argv)
	}
	script = write("agent3", "#!/nonexistent/usr/bin/node")
	if target, argv := execTarget(script, []string{"x"}, env); target != node || !slices.Equal(argv, []string{script, "x"}) {
		t.Fatalf("direct shebang: %s %q", target, argv)
	}
	// A working interpreter and a binary are left alone.
	script = write("agent4", "#!/bin/sh")
	if target, argv := execTarget(script, []string{"a"}, env); target != script || !slices.Equal(argv, []string{"a"}) {
		t.Fatalf("working shebang: %s %q", target, argv)
	}
	if target, _ := execTarget("/bin/sh", nil, env); target != "/bin/sh" {
		t.Fatalf("binary: %s", target)
	}
}
