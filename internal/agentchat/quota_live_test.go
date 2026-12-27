// Tests for reading limits without starting an agent: a running chat on the sign-in is asked, anything else falls back to the CLI, and `agy usage` runs from its own small home.
package agentchat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLimitsComeFromARunningChat(t *testing.T) {
	m, _ := newTestManager(t)
	for _, c := range []struct {
		provider, plan string
		used           float64
	}{{"claude", "max", 23}, {"codex", "plus", 40}} {
		p, err := m.provider(c.provider)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := m.liveQuota(context.Background(), p, ""); ok {
			t.Fatalf("%s: limits without a running chat", c.provider)
		}
		info, err := m.Create(CreateRequest{Provider: c.provider, Cwd: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, m, info.ID, "idle", func(i Info, _ []Item) bool { return i.Live && i.Status == StatusIdle })
		q, ok := m.liveQuota(context.Background(), p, "")
		if !ok || q.Plan != c.plan || len(q.Limits) != 2 || q.Limits[0].UsedPercent != c.used || q.Updated == 0 || q.Name != p.Name {
			t.Fatalf("%s: %v %+v", c.provider, ok, q)
		}
		if _, ok := m.liveQuota(context.Background(), p, "work"); ok {
			t.Fatalf("%s: another sign-in's chat was asked", c.provider)
		}
	}
}

type fakeLimitDriver struct {
	driver
	asked int
	err   error
	hang  bool
}

func (d *fakeLimitDriver) readLimits(ctx context.Context) ([]Limit, string, error) {
	d.asked++
	if d.hang {
		<-ctx.Done()
		return nil, "", ctx.Err()
	}
	return []Limit{{UsedPercent: 7}}, "pro", d.err
}

func TestRunningChatThatCannotAnswerFallsBack(t *testing.T) {
	defer func(d time.Duration) { liveQuotaWait = d }(liveQuotaWait)
	liveQuotaWait = 50 * time.Millisecond
	m := &Manager{sessions: map[string]*Session{}, Launcher: &Launcher{Env: os.Environ}, State: t.TempDir()}
	add := func(id, status string, live bool) *fakeLimitDriver {
		d := &fakeLimitDriver{}
		s := newSession(m, Info{ID: id, Provider: "codex", Account: "work", Status: status, Live: live})
		s.drv = d
		m.sessions[id] = s
		return d
	}
	p := Provider{ID: "codex", Name: "Codex"}
	busy, idle, dead := add("busy", StatusWorking, true), add("idle", StatusIdle, true), add("dead", StatusIdle, false)
	q, ok := m.liveQuota(context.Background(), p, "work")
	if !ok || idle.asked != 1 || busy.asked+dead.asked != 0 || q.Name != "Codex · work" || q.Account != "work" {
		t.Fatalf("%v %+v busy %d idle %d dead %d", ok, q, busy.asked, idle.asked, dead.asked)
	}
	idle.err = errors.New("signed out")
	if _, ok := m.liveQuota(context.Background(), p, "work"); ok {
		t.Fatal("an error counted as limits")
	}
	idle.err, idle.hang = nil, true
	if _, ok := m.liveQuota(context.Background(), p, "work"); ok {
		t.Fatal("a silent chat counted as limits")
	}
	// A login with its own usage command is read through that.
	set := m.Settings()
	set.Logins = []Login{{Provider: "codex", Name: "work", Command: []string{"wrap"}, Usage: []string{"wrap", "usage"}}}
	if err := m.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	n := idle.asked
	if _, ok := m.liveQuota(context.Background(), p, "work"); ok || idle.asked != n {
		t.Fatal("asked a chat behind a wrapper")
	}
}

// fakeAgy is an `agy` that logs the home it ran in and, with needsFull, only works in the owner's.
func fakeAgy(t *testing.T, needsFull bool) (m *Manager, home string, homes func() []string) {
	t.Helper()
	bin, home, log := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "log")
	fail := ""
	if needsFull {
		fail = `[ "$HOME" = "` + home + `" ] || { echo 'Error: no'; exit 1; }` + "\n"
	}
	script := "#!/bin/sh\necho \"$HOME\" >> '" + log + "'\n" + fail + `echo '{"five_hour":{"remaining_fraction":0.7}}'` + "\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	m = NewManager(t.TempDir(), &Launcher{Env: func() []string { return []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + home} }})
	return m, home, func() []string { b, _ := os.ReadFile(log); return strings.Fields(string(b)) }
}

func TestAgyUsageRunsFromItsOwnHome(t *testing.T) {
	p := Provider{ID: "agy", Name: "Antigravity", Protocol: ProtoACP, Command: []string{"agy", "acp"}}
	m, home, homes := fakeAgy(t, false)
	if l, _, err := m.agyUsage(context.Background(), p, true); err != nil || len(l) == 0 {
		t.Fatal(l, err)
	}
	if h := homes(); len(h) != 1 || h[0] == home || !strings.HasPrefix(h[0], m.State) || m.agyFullReads.Load() {
		t.Fatalf("homes %v", h)
	}
	if _, _, err := m.agyQuota(context.Background(), p, ""); err != nil || homes()[1] != home {
		t.Fatalf("the default account: %v %v", homes(), err)
	}
	m, home, homes = fakeAgy(t, true)
	if l, _, err := m.agyUsage(context.Background(), p, true); err != nil || len(l) == 0 {
		t.Fatal(l, err)
	}
	if h := homes(); len(h) != 2 || h[1] != home || !m.agyFullReads.Load() {
		t.Fatalf("no fallback to the owner's home: %v", h)
	}
}
