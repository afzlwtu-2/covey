// Tests detached job discovery/state classification and verifies all four handoff paths share handoffPrompt with previous chat ID and detached job info.
package agentchat

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func stubDetachedProbes(t *testing.T, units map[string]bool, alive map[int]bool) {
	t.Helper()
	oldUnits, oldPID := detachedUnitsFn, pidAliveFn
	detachedUnitsFn = func(context.Context, string) map[string]bool { return units }
	pidAliveFn = func(pid int) bool { return alive[pid] }
	t.Cleanup(func() {
		detachedUnitsFn = oldUnits
		pidAliveFn = oldPID
	})
}

func TestParseSystemdUnits(t *testing.T) {
	raw := []byte(
		"agent-covey-scan-dubai-very-long-job-name.service loaded active running /bin/bash -c ...\n" +
			"agent-covey-watch.scope loaded activating start /bin/bash\n\n",
	)
	got := parseSystemdUnits(raw)
	if !got["agent-covey-scan-dubai-very-long-job-name.service"] || !got["agent-covey-watch.scope"] || len(got) != 2 {
		t.Fatalf("parsed units: %+v", got)
	}
}

func TestListDetachedJobsStatesAndOrdering(t *testing.T) {
	home := t.TempDir()
	proj := filepath.Join(home, "@Projects", "media-stack")
	sub := filepath.Join(proj, "scripts")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}

	jobsRoot := filepath.Join(home, ".local", "state", "agent-jobs", "media-stack")
	mkJob := func(name string, files map[string]string) {
		dir := filepath.Join(jobsRoot, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for k, v := range files {
			if err := os.WriteFile(filepath.Join(dir, k), []byte(v), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	mkJob(".hidden", map[string]string{"brief.md": "ignored"})
	mkJob("scan-systemd", map[string]string{"brief.md": "scan", "run.sh": "sleep 60"})
	mkJob("scan-pid", map[string]string{"brief.md": "termux", "pid": "4242\n"})
	mkJob("done-exit", map[string]string{"exit": "0\n", "pid": "4242\n"}) // exit wins over reused PID
	mkJob("done-subagent", map[string]string{"brief.md": "sub", "notes.md": "ok", "result.md": "done"})
	mkJob("failed-build", map[string]string{"exit": "17\n", "log": "boom"})
	mkJob("cut-work", map[string]string{"brief.md": "sub", "notes.md": "halfway"})
	mkJob("dead-pid", map[string]string{"pid": "9999\n"})

	stubDetachedProbes(t,
		map[string]bool{"agent-media-stack-scan-systemd.service": true},
		map[int]bool{4242: true},
	)

	// Subfolder inside a coding project resolves to the project root slug.
	dir, jobs := ListDetachedJobs(context.Background(), home, sub)
	if dir != jobsRoot {
		t.Fatalf("dir = %q, want %q", dir, jobsRoot)
	}
	byName := map[string]DetachedJob{}
	for _, j := range jobs {
		byName[j.Name] = j
	}
	if len(jobs) != 7 {
		t.Fatalf("expected 7 non-hidden jobs, got %d: %+v", len(jobs), jobs)
	}
	if _, hidden := byName[".hidden"]; hidden {
		t.Fatal("hidden directory should be skipped")
	}

	wantState := map[string]string{
		"scan-systemd":  JobRunning,
		"scan-pid":      JobRunning,
		"cut-work":      JobInterrupted,
		"dead-pid":      JobInterrupted,
		"failed-build":  JobFailed,
		"done-exit":     JobFinished,
		"done-subagent": JobFinished,
	}
	for name, want := range wantState {
		got, ok := byName[name]
		if !ok {
			t.Fatalf("missing job %q", name)
		}
		if got.State != want {
			t.Errorf("job %q: state = %q, want %q (%+v)", name, got.State, want, got)
		}
	}
	if byName["scan-systemd"].Unit != "agent-media-stack-scan-systemd.service" {
		t.Errorf("systemd unit = %q", byName["scan-systemd"].Unit)
	}
	if byName["scan-pid"].PID != 4242 {
		t.Errorf("pid = %d", byName["scan-pid"].PID)
	}
	if byName["failed-build"].ExitCode == nil || *byName["failed-build"].ExitCode != 17 {
		t.Errorf("failed exit code = %v", byName["failed-build"].ExitCode)
	}
	if !byName["done-subagent"].HasResult || !byName["done-subagent"].HasNotes || !byName["done-subagent"].HasBrief {
		t.Errorf("file flags missing: %+v", byName["done-subagent"])
	}
	// Running jobs must come before interrupted, failed, and finished.
	for i := 1; i < len(jobs); i++ {
		if jobStateRank(jobs[i-1].State) > jobStateRank(jobs[i].State) {
			t.Fatalf("jobs not ordered by state priority: %+v", jobs)
		}
	}

	// Non-project folder uses its own basename.
	plain := filepath.Join(home, "Downloads", "one-off")
	if err := os.MkdirAll(plain, 0o700); err != nil {
		t.Fatal(err)
	}
	plainDir, plainJobs := ListDetachedJobs(context.Background(), home, plain)
	wantPlain := filepath.Join(home, ".local", "state", "agent-jobs", "one-off")
	if plainDir != wantPlain || len(plainJobs) != 0 {
		t.Fatalf("non-project dir=%q jobs=%+v", plainDir, plainJobs)
	}
}

func TestHandoffPromptFormatAndTruncation(t *testing.T) {
	m, _ := newTestManager(t)
	home := m.home()
	proj := filepath.Join(home, "sample-proj")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	jobsDir := filepath.Join(home, ".local", "state", "agent-jobs", "sample-proj")
	for _, j := range []struct {
		name  string
		files map[string]string
	}{
		{"live-scan", map[string]string{"brief.md": "running"}},
		{"broken-step", map[string]string{"exit": "1"}},
		{"partial-notes", map[string]string{"notes.md": "wip"}},
		{"already-done", map[string]string{"exit": "0", "result.md": "ok"}},
	} {
		d := filepath.Join(jobsDir, j.name)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		for k, v := range j.files {
			if err := os.WriteFile(filepath.Join(d, k), []byte(v), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	stubDetachedProbes(t, map[string]bool{"agent-sample-proj-live-scan.service": true}, nil)

	prev := Info{
		ID:           "3ba7fb01a2c82d46",
		Provider:     "claude",
		ProviderName: "Claude Code",
		Account:      "borrower-e7fc6eca026f191f",
		Cwd:          proj,
	}
	got := m.handoffPrompt("continue", "Covey handoff", prev,
		"the previous agent, "+prev.ProviderName+handoffAccount(prev.Account)+", was stopped because the owner switched it to Codex")

	for _, want := range []string{
		"Covey handoff:",
		"Claude Code (account borrower-e7fc6eca026f191f)",
		"Previous chat ID: 3ba7fb01a2c82d46 (use chat_summary with this ID).",
		"Detached jobs folder: " + jobsDir,
		"running: live-scan",
		"broken-step [failed]",
		"partial-notes [interrupted]",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("handoff prompt missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "already-done") {
		t.Errorf("finished job should not be listed in handoff prompt:\n%s", got)
	}

	// Verify > maxHandoffJobNames truncates cleanly.
	many := make([]string, 13)
	for i := range many {
		many[i] = fmt.Sprintf("job-%02d", i)
	}
	if s := formatJobNameList(many); !strings.HasSuffix(s, "(+3 more)") {
		t.Fatalf("unexpected truncation: %q", s)
	}
}

func TestAllFourHandoffPathsIncludeChatIDAndJobs(t *testing.T) {
	setupProj := func(t *testing.T, m *Manager, slug string) (proj, jobsDir string) {
		t.Helper()
		home := m.home()
		proj = filepath.Join(home, slug)
		if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		jobsDir = filepath.Join(home, ".local", "state", "agent-jobs", slug)
		for _, j := range []string{"active-job", "interrupted-job"} {
			if err := os.MkdirAll(filepath.Join(jobsDir, j), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		_ = os.WriteFile(filepath.Join(jobsDir, "interrupted-job", "notes.md"), []byte("wip"), 0o600)
		stubDetachedProbes(t, map[string]bool{"agent-" + slug + "-active-job.service": true}, nil)
		return proj, jobsDir
	}

	checkHandoffText := func(t *testing.T, label string, items []Item, prevID, jobsDir string) {
		t.Helper()
		var userText string
		for _, it := range items {
			if it.Kind == KindUser {
				userText = it.Text
				break
			}
		}
		for _, want := range []string{
			"Previous chat ID: " + prevID + " (use chat_summary with this ID).",
			"Detached jobs folder: " + jobsDir,
			"running: active-job",
			"interrupted-job [interrupted]",
		} {
			if !strings.Contains(userText, want) {
				t.Fatalf("%s: prompt missing %q:\n%s", label, want, userText)
			}
		}
	}

	t.Run("manual switch", func(t *testing.T) {
		m, _ := newTestManager(t)
		proj, jobsDir := setupProj(t, m, "proj-switch")
		info, err := m.Create(CreateRequest{Provider: "claude", Cwd: proj, Prompt: "hello"})
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, m, info.ID, "first turn", func(i Info, _ []Item) bool { return i.Status == StatusWaiting })
		next, err := m.Configure(info.ID, ConfigRequest{Switch: &Target{Provider: "codex"}})
		if err != nil {
			t.Fatal(err)
		}
		_, items := waitFor(t, m, next.ID, "switched", func(i Info, items []Item) bool {
			return findText(items, KindUser, "Covey handoff")
		})
		checkHandoffText(t, "manual switch", items, info.ID, jobsDir)
		_ = m.Stop(next.ID)
	})

	t.Run("usage-limit failover", func(t *testing.T) {
		m, _ := newTestManager(t)
		proj, jobsDir := setupProj(t, m, "proj-failover")
		if err := m.SaveSettings(Settings{Failover: []Target{{Provider: "fake-acp"}, {Provider: "codex"}}}); err != nil {
			t.Fatal(err)
		}
		info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: proj, Prompt: "hit the limit", Loop: true, Failover: true})
		if err != nil {
			t.Fatal(err)
		}
		old, _ := waitFor(t, m, info.ID, "failover", func(i Info, _ []Item) bool { return i.Next != "" })
		_, items := waitFor(t, m, old.Next, "next chat", func(i Info, items []Item) bool {
			return findText(items, KindUser, "Covey failover")
		})
		checkHandoffText(t, "usage-limit failover", items, old.ID, jobsDir)
		stop := false
		_, _ = m.Configure(old.Next, ConfigRequest{Loop: &stop})
		_ = m.Stop(old.Next)
	})

	t.Run("quota return", func(t *testing.T) {
		m, _ := newTestManager(t)
		proj, jobsDir := setupProj(t, m, "proj-quota")
		now := time.Now().Unix()
		m.quotaMu.Lock()
		m.quotas[accountKey("fake-acp", "")] = Quota{Provider: "fake-acp", Updated: now, Limits: []Limit{{Window: "5h", UsedPercent: 100}}}
		m.quotas[accountKey("codex", "")] = Quota{Provider: "codex", Updated: now, Limits: []Limit{{Window: "5h", UsedPercent: 100}}}
		m.quotaMu.Unlock()
		plan := &Plan{Targets: []Target{{Provider: "fake-acp"}, {Provider: "codex"}}}
		info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: proj, Prompt: "hit the limit", Loop: true, Plan: plan})
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, m, info.ID, "waiting", func(i Info, _ []Item) bool { return i.QuotaWait > 0 })
		m.quotaMu.Lock()
		m.quotas[accountKey("codex", "")] = Quota{Provider: "codex", Updated: time.Now().Unix(), Limits: []Limit{{Window: "5h", UsedPercent: 5}}}
		m.quotaMu.Unlock()
		m.quotaTick()
		old, _ := waitFor(t, m, info.ID, "quota move", func(i Info, _ []Item) bool { return i.Next != "" })
		_, items := waitFor(t, m, old.Next, "quota next", func(i Info, items []Item) bool {
			return findText(items, KindUser, "has quota again")
		})
		checkHandoffText(t, "quota return", items, old.ID, jobsDir)
		stop := false
		_, _ = m.Configure(old.Next, ConfigRequest{Loop: &stop})
		_ = m.Stop(old.Next)
	})

	t.Run("fallback return", func(t *testing.T) {
		m, _ := newTestManager(t)
		proj, jobsDir := setupProj(t, m, "proj-fallback")
		m.quotaMu.Lock()
		m.quotas[accountKey("codex", "")] = Quota{Provider: "codex", Updated: time.Now().Unix(), Limits: []Limit{{Window: "week", UsedPercent: 100, ResetsAt: time.Now().Add(time.Hour).Unix()}}}
		m.quotaMu.Unlock()
		plan := &Plan{Targets: []Target{{Provider: "codex"}}, Fallback: &Target{Provider: "claude"}}
		info, err := m.Create(CreateRequest{Cwd: proj, Prompt: "hello", Plan: plan, Interaction: ModeUnattended, Mode: CoveyYOLO})
		if err != nil {
			t.Fatal(err)
		}
		fb, _ := waitFor(t, m, info.ID, "fallback idle", func(i Info, items []Item) bool {
			return i.Status == StatusIdle && findText(items, KindText, "Done with Bash")
		})
		m.quotaMu.Lock()
		m.quotas[accountKey("codex", "")] = Quota{Provider: "codex", Updated: time.Now().Unix(), Limits: []Limit{{Window: "week", UsedPercent: 10}}}
		m.quotaMu.Unlock()
		if err := m.Prompt(fb.ID, "next step"); err != nil {
			t.Fatal(err)
		}
		back, _ := waitFor(t, m, fb.ID, "return", func(i Info, _ []Item) bool { return i.Next != "" })
		_, items := waitFor(t, m, back.Next, "codex chat", func(i Info, items []Item) bool {
			return findText(items, KindUser, "Covey plan:")
		})
		checkHandoffText(t, "fallback return", items, fb.ID, jobsDir)
		_ = m.Stop(back.Next)
	})
}

func TestHandoffPreservesOperatingDevice(t *testing.T) {
	m, _ := newTestManager(t)
	m.OperatorNotes = func() bool { return true }
	m.PeerName = func(peer string) string {
		if peer == "peer-poco" {
			return "POCO X6 Pro"
		}
		return peer
	}
	m.PeerOS = func(peer string) string {
		if peer == "peer-poco" {
			return "android"
		}
		return ""
	}
	proj := t.TempDir()
	info, err := m.Create(CreateRequest{Provider: "claude", Cwd: proj, Prompt: "hello", origin: "peer-poco"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "first turn", func(i Info, _ []Item) bool { return i.Status == StatusIdle && i.NativeID != "" })

	next, err := m.Configure(info.ID, ConfigRequest{Switch: &Target{Provider: "codex"}})
	if err != nil {
		t.Fatal(err)
	}
	if next.Operator != "peer-poco" || next.OperatorAt == 0 {
		t.Fatalf("handoff dropped operator: %#v", next)
	}
	waitFor(t, m, next.ID, "operator told", func(i Info, _ []Item) bool { return i.OperatorTold == "peer-poco" })
	op, err := m.Operator(next.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !op.Known || op.Here || op.Device != "peer-poco" || op.Name != "POCO X6 Pro" || op.OS != "android" {
		t.Fatalf("operator after handoff: %+v", op)
	}
	_ = m.Stop(next.ID)
}

func TestManualCompactResetsRequestsTold(t *testing.T) {
	m, _ := newTestManager(t)
	m.OperatorNotes = func() bool { return true }
	proj := t.TempDir()
	info, err := m.Create(CreateRequest{Provider: "claude", Cwd: proj, Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "first turn", func(i Info, _ []Item) bool { return i.Status == StatusIdle && i.NativeID != "" })
	s, err := m.Get(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.requestsTold = true
	s.mu.Unlock()

	if err := m.Prompt(info.ID, "/compact"); err != nil {
		t.Fatal(err)
	}
	// deliver() clears requestsTold when /compact runs so the next message lists open requests again.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		told := s.requestsTold
		s.mu.Unlock()
		if !told {
			_ = m.Stop(info.ID)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = m.Stop(info.ID)
	t.Fatal("manual /compact did not reset requestsTold")
}
