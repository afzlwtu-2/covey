// Live check (COVEY_LIVE_CLAUDE_LOGIN=<login>): a Claude chat and its limits through a detected or saved login such as `ch run --`.
package agentchat

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestClaudeLoginLive(t *testing.T) {
	login := os.Getenv("COVEY_LIVE_CLAUDE_LOGIN")
	if login == "" {
		t.Skip("set COVEY_LIVE_CLAUDE_LOGIN")
	}
	m := NewManager(t.TempDir(), &Launcher{})
	m.NoKeeper = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	if m.login("claude", login) == nil {
		t.Fatalf("no Claude login %q", login)
	}
	p, _ := m.provider("claude")
	qctx, qcancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer qcancel()
	q := m.readAccountQuota(qctx, p, login)
	t.Logf("limits: %d, plan %q, error %q", len(q.Limits), q.Plan, q.Error)
	provider := firstNonEmpty(os.Getenv("COVEY_LIVE_CLAUDE_PROVIDER"), "claude")
	info, err := m.Create(CreateRequest{Provider: provider, Account: login, Cwd: t.TempDir(), Model: "haiku",
		Prompt: "Reply with exactly: covey-login-ok"})
	if err != nil {
		t.Fatal(err)
	}
	info, items := waitForIn(t, m, info.ID, "a reply", 3*time.Minute, func(i Info, items []Item) bool {
		for _, it := range items {
			if it.Kind == KindText && strings.Contains(it.Text, "covey-login-ok") {
				return true
			}
		}
		return i.Status == StatusError
	})
	t.Logf("status %s, terminal %v, %d items", info.Status, info.Terminal, len(items))
	_ = m.Delete(info.ID)
}
