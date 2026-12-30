// Tests for questions an agent asks the owner through Covey (ask_user in `covey mcp`) and for hub edits.
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAskUnattendedAnswersWithRecommended(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Interaction: ModeUnattended})
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.AskOwner(context.Background(), info.ID, AskRequest{Question: "Which colour?", Options: []QOption{{Label: "Blue"}, {Label: "Green (Recommended)"}}, Wait: 5})
	if err != nil {
		t.Fatal(err)
	}
	if res.State != "answered" || res.By != "covey" || !strings.HasPrefix(res.Answer, "Green") || res.Mode != ModeUnattended {
		t.Fatalf("result: %+v", res)
	}
}

func TestAskAttendedWaitsForOwner(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Interaction: ModeAttended})
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.AskOwner(context.Background(), info.ID, AskRequest{Question: "Ship it?", Options: []QOption{{Label: "Yes"}, {Label: "No"}}, Wait: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.State != "pending" || !strings.HasPrefix(res.Request, askPrefix) {
		t.Fatalf("want pending: %+v", res)
	}
	if err := m.Answer(info.ID, Answer{Request: res.Request, Answers: map[string][]string{"q1": {"No"}}}); err != nil {
		t.Fatal(err)
	}
	got, err := m.AskResult(context.Background(), info.ID, res.Request, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != "answered" || got.By != "owner" || !strings.Contains(got.Answer, "No") {
		t.Fatalf("answer: %+v", got)
	}
	if _, err := m.AskResult(context.Background(), info.ID, "perm-1", 1); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("a non-ask request must be refused: %v", err)
	}
	if _, err := m.AskOwner(context.Background(), info.ID, AskRequest{Question: " "}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("empty question: %v", err)
	}
}

// Dismiss closes a question without an answer. The agent must not read that as consent, and the
// tracked request keeps waiting for the owner.
func TestDismissedQuestionIsNotAnAnswer(t *testing.T) {
	m, s, _, in := queueTestChat(t)
	m.State = t.TempDir()
	s.update(func(i *Info) { i.Quick, i.Interaction = true, ModeAttended })
	code, _, body := requestsCall(t, m, "POST", "/sessions/q/requests",
		`{"agent":true,"items":[{"title":"Key","status":"blocked","note":"May I use the key?"}]}`, "")
	if code != http.StatusOK {
		t.Fatalf("save blocked: %d %s", code, body)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ask, err := m.AskOwner(ctx, "q", AskRequest{Question: "May I use the key?", Options: []QOption{{Label: "Yes"}, {Label: "No"}}, TrackedRequestID: 1})
	if err != nil || ask.State != "pending" {
		t.Fatalf("ask: %+v %v", ask, err)
	}
	s.upsert(Item{ID: "u-side", Kind: KindUser, Text: "can you launch an agent?"})
	if err := m.Answer("q", Answer{Request: ask.Request}); err != nil {
		t.Fatal(err)
	}
	got, err := m.AskResult(context.Background(), "q", ask.Request, 1)
	if err != nil || got.State != "dismissed" || got.Answer != "" || got.Message != "can you launch an agent?" || !strings.Contains(got.Hint, "not consent") {
		t.Fatalf("dismissed question: %+v %v", got, err)
	}
	if list := m.TrackedRequests(requestScope(s.Info())); list.Items[0].Status != TrackBlocked {
		t.Fatalf("the tracked request changed: %+v", list.Items[0])
	}
	if strings.Contains(in.String(), "Answer") {
		t.Fatalf("a dismissal was sent as an answer: %q", in.String())
	}
}

func TestChatAnswerUpdatesLinkedQuickChatRequest(t *testing.T) {
	for _, test := range []struct {
		name, question, beforeAnswer, answer string
		trackedID                            int
		blockedOnFirst                       bool
		saveAfterAsk                         bool
		wantPending                          bool
		automatic                            bool
	}{
		{name: "same wording", question: "Which  colour?", answer: "Blue", wantPending: true},
		{name: "punctuation drift", question: "Which colour", answer: "Blue", wantPending: true},
		{name: "handoff blocker from first chat", question: "Which colour?", blockedOnFirst: true, answer: "Blue", wantPending: true},
		{name: "parallel save after ask", question: "Which colour?", saveAfterAsk: true, answer: "Blue", wantPending: true},
		{name: "explicit link", question: "What colour should I use?", trackedID: 1, answer: "Blue", wantPending: true},
		{name: "same blocker saved again", question: "Which colour?", beforeAnswer: "Which colour?", answer: "Blue", wantPending: true},
		{name: "unrelated question", question: "Which size?", answer: "Small"},
		{name: "new blocker", question: "Which colour?", beforeAnswer: "Which shade?", answer: "Blue"},
		{name: "automatic answer", question: "Which colour?", answer: "Blue (chosen by Covey after 2m0s without an answer; record this decision)", automatic: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			m, _ := newTestManager(t)
			first := newSession(m, Info{ID: "first", Quick: true, Status: StatusSleeping, Interaction: ModeAttended})
			next := newSession(m, Info{
				ID: "next", Quick: true, From: "first", RequestScope: requestScope(first.Info()),
				Status: StatusWorking, Interaction: ModeAttended,
			})
			m.registerChat(first)
			m.registerChat(next)
			blockerChat := "next"
			if test.blockedOnFirst {
				blockerChat = "first"
			}
			saveBlocked := func() {
				t.Helper()
				code, initial, body := requestsCall(t, m, "POST", "/sessions/"+blockerChat+"/requests",
					`{"agent":true,"items":[{"title":"Choose a colour","status":"blocked","note":"Which colour?"},{"title":"Choose a date","status":"blocked","note":"Which date?"}]}`, "")
				if code != http.StatusOK || len(initial.Items) != 2 {
					t.Fatalf("save blocked requests: %d %s", code, body)
				}
			}
			if !test.saveAfterAsk {
				saveBlocked()
			}

			ctx, cancel := context.WithCancel(context.Background())
			cancel() // Open the question but leave the answer to the next API call.
			ask, err := m.AskOwner(ctx, "next", AskRequest{
				Question: test.question, TrackedRequestID: test.trackedID,
			})
			if err != nil || ask.State != "pending" {
				t.Fatalf("open chat question: %+v, %v", ask, err)
			}
			if test.saveAfterAsk {
				saveBlocked()
			}
			if test.beforeAnswer != "" {
				note, err := json.Marshal(test.beforeAnswer)
				if err != nil {
					t.Fatal(err)
				}
				code, _, body := requestsCall(t, m, "POST", "/sessions/next/requests",
					`{"agent":true,"items":[{"id":1,"note":`+string(note)+`}]}`, "")
				if code != http.StatusOK {
					t.Fatalf("change blocker: %d %s", code, body)
				}
			}
			if err := m.Answer("next", Answer{Request: ask.Request, Text: test.answer, automatic: test.automatic}); err != nil {
				t.Fatal(err)
			}
			result, err := m.AskResult(ctx, "next", ask.Request, 1)
			if err != nil || result.State != "answered" || result.Answer != test.answer {
				t.Fatalf("chat answer: %+v, %v", result, err)
			}

			wantStatus, wantBlocked := TrackBlocked, 2
			if test.wantPending {
				wantStatus, wantBlocked = TrackPending, 1
			}
			for _, s := range []*Session{first, next} {
				code, list, body := requestsCall(t, m, "GET", "/sessions/"+s.Info().ID+"/requests", "", "")
				if code != http.StatusOK || len(list.Items) != 2 || list.Items[0].Status != wantStatus || list.Items[1].Status != TrackBlocked {
					t.Fatalf("shared requests after reply: %d %s", code, body)
				}
				if test.wantPending && !strings.HasPrefix(list.Items[0].Note, "Answer: Blue\n") {
					t.Fatalf("tracked reply lost: %+v", list.Items[0])
				}
				if counts := s.Info().Requests; counts == nil || counts.Blocked != wantBlocked || counts.Rev != list.Rev {
					t.Fatalf("panel revision or counts did not update: %+v", counts)
				}
			}
		})
	}
}

func TestNativeAgentQuestionClearsLinkedBlockedRequest(t *testing.T) {
	m, s, d, in := queueTestChat(t)
	m.State = t.TempDir()
	s.update(func(i *Info) {
		i.Quick = true
		i.Interaction = ModeAttended
	})
	code, _, body := requestsCall(t, m, "POST", "/sessions/"+s.Info().ID+"/requests",
		`{"agent":true,"items":[{"title":"Pick theme","status":"blocked","note":"Light or dark?"}]}`, "")
	if code != http.StatusOK {
		t.Fatalf("save blocked: %d %s", code, body)
	}
	feedClaude(t, d, `{"type":"control_request","request_id":"q-native-1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","tool_use_id":"tu1","input":{"questions":[{"question":"Light or dark?","header":"Theme","multiSelect":false,"options":[{"label":"Dark"},{"label":"Light"}]}]}}}`)
	var reqID string
	s.mu.Lock()
	for _, it := range s.items {
		if it.Kind == KindRequest && it.Request != nil && it.Request.State == "open" {
			reqID = it.ID
		}
	}
	s.mu.Unlock()
	if reqID == "" {
		t.Fatal("native AskUserQuestion did not open a chat request")
	}
	if err := m.Answer(s.Info().ID, Answer{Request: reqID, Answers: map[string][]string{"0": {"Dark"}}}); err != nil {
		t.Fatalf("Answer native question: %v", err)
	}
	if !strings.Contains(in.String(), `"Light or dark?":"Dark"`) {
		t.Fatalf("driver did not receive native answer: %q", in.String())
	}
	code, list, body := requestsCall(t, m, "GET", "/sessions/"+s.Info().ID+"/requests", "", "")
	if code != http.StatusOK || len(list.Items) != 1 || list.Items[0].Status != TrackPending || !strings.HasPrefix(list.Items[0].Note, "Answer: Dark\n") {
		t.Fatalf("native answer did not clear blocker: %d %s", code, body)
	}
	if counts := s.Info().Requests; counts == nil || counts.Blocked != 0 || counts.Rev != list.Rev {
		t.Fatalf("counts did not refresh: %+v", counts)
	}
}

func TestMainChatPromptClearsSingleIdleBlockedRequest(t *testing.T) {
	for _, tc := range []struct {
		name        string
		itemsJSON   string
		status      string
		text        string
		ownerPrompt bool
		wantCleared bool
	}{
		{
			name:        "idle Quick Chat single blocker cleared by owner reply",
			itemsJSON:   `[{"title":"Deploy","status":"blocked","note":"Deploy now?"}]`,
			status:      StatusIdle,
			text:        "Yes, go ahead",
			ownerPrompt: true,
			wantCleared: true,
		},
		{
			name:        "multiple blockers stay blocked on plain reply",
			itemsJSON:   `[{"title":"Deploy","status":"blocked","note":"Deploy now?"},{"title":"Branch","status":"blocked","note":"Which branch?"}]`,
			status:      StatusIdle,
			text:        "Yes",
			ownerPrompt: true,
			wantCleared: false,
		},
		{
			name:        "busy chat steering leaves blocker alone",
			itemsJSON:   `[{"title":"Deploy","status":"blocked","note":"Deploy now?"}]`,
			status:      StatusWorking,
			text:        "Also check logs",
			ownerPrompt: true,
			wantCleared: false,
		},
		{
			name:        "slash command leaves blocker alone",
			itemsJSON:   `[{"title":"Deploy","status":"blocked","note":"Deploy now?"}]`,
			status:      StatusIdle,
			text:        "/compact",
			ownerPrompt: true,
			wantCleared: false,
		},
		{
			name:        "automated prompt leaves blocker alone",
			itemsJSON:   `[{"title":"Deploy","status":"blocked","note":"Deploy now?"}]`,
			status:      StatusIdle,
			text:        "continue",
			ownerPrompt: false,
			wantCleared: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := newTestManager(t)
			first := newSession(m, Info{ID: "first", Quick: true, Status: StatusSleeping, Interaction: ModeAttended})
			next := newSession(m, Info{
				ID: "next", Quick: true, From: "first", RequestScope: requestScope(first.Info()),
				Status: tc.status, Interaction: ModeAttended,
			})
			m.registerChat(first)
			m.registerChat(next)
			code, _, body := requestsCall(t, m, "POST", "/sessions/first/requests",
				`{"agent":true,"items":`+tc.itemsJSON+`}`, "")
			if code != http.StatusOK {
				t.Fatalf("save blocked: %d %s", code, body)
			}
			var err error
			if tc.ownerPrompt {
				err = m.PromptFiles("next", tc.text, nil, false)
			} else {
				err = m.Prompt("next", tc.text)
			}
			if err != nil {
				t.Fatalf("prompt: %v", err)
			}
			code, list, body := requestsCall(t, m, "GET", "/sessions/next/requests", "", "")
			if code != http.StatusOK || len(list.Items) == 0 {
				t.Fatalf("get requests: %d %s", code, body)
			}
			gotCleared := list.Items[0].Status == TrackPending
			if gotCleared != tc.wantCleared {
				t.Fatalf("cleared = %t, want %t: %s", gotCleared, tc.wantCleared, body)
			}
			if tc.wantCleared {
				if !strings.HasPrefix(list.Items[0].Note, "Answer: "+tc.text+"\n") {
					t.Fatalf("reply note missing: %+v", list.Items[0])
				}
				if counts := next.Info().Requests; counts == nil || counts.Blocked != 0 || counts.Rev != list.Rev {
					t.Fatalf("panel counts did not refresh: %+v", counts)
				}
			}
		})
	}
}

func TestLateAskUserAnswerResumesIdleChat(t *testing.T) {
	m, s, _, in := queueTestChat(t)
	m.State = t.TempDir()
	m.OperatorNotes = func() bool { return false }
	var alerts []Attention
	m.OnAttention = func(a Attention) { alerts = append(alerts, a) }
	s.update(func(i *Info) {
		i.Status = StatusWorking
		i.Interaction = ModeAttended
	})

	// Agent asks a question and its wait times out (returns pending).
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ask, err := m.AskOwner(ctx, s.Info().ID, AskRequest{
		Question: "Build the dev APK anyway?",
		Options:  []QOption{{Label: "Yes"}, {Label: "No"}},
	})
	if err != nil || ask.State != "pending" {
		t.Fatalf("open ask: %+v, %v", ask, err)
	}
	if !strings.Contains(ask.Hint, "late answer") {
		t.Fatalf("pending hint missing late-answer guidance: %q", ask.Hint)
	}
	alertsBeforeEnd := len(alerts)

	// Agent ends its turn cleanly while the ask_user question is still pending.
	m.turnEnded(s, "", false)
	if len(alerts) != alertsBeforeEnd {
		t.Fatalf("clean turnEnded fired generic Finished alert over open ask_user: %+v", alerts[alertsBeforeEnd:])
	}
	if s.Info().Status != StatusIdle {
		t.Fatalf("status after turnEnded = %q, want idle", s.Info().Status)
	}
	if !s.hasOpenAsk() {
		t.Fatal("open ask_user question was cancelled on clean turn end")
	}
	var listed Info
	for _, c := range m.List() {
		if c.ID == s.Info().ID {
			listed = c
		}
	}
	if !listed.NeedsAttention {
		t.Fatal("idle chat with open ask_user lost NeedsAttention")
	}

	// Owner answers later: answer is recorded AND delivered to resume the idle chat.
	if err := m.Answer(s.Info().ID, Answer{Request: ask.Request, Answers: map[string][]string{"q1": {"Yes"}}}); err != nil {
		t.Fatalf("late Answer: %v", err)
	}
	got, err := m.AskResult(context.Background(), s.Info().ID, ask.Request, 1)
	if err != nil || got.State != "answered" || got.Answer != "Yes" {
		t.Fatalf("AskResult after late answer: %+v, %v", got, err)
	}
	waitUntil(t, func() bool {
		return strings.Contains(in.String(), "Build the dev APK anyway?") && strings.Contains(in.String(), ": Yes")
	})

	// If delivery fails (for example, Covey is restarting), the answer is still saved and
	// the chat gets a notice telling the owner to send a message to continue.
	ask2, err := m.AskOwner(ctx, s.Info().ID, AskRequest{Question: "Push now?"})
	if err != nil || ask2.State != "pending" {
		t.Fatalf("second ask: %+v, %v", ask2, err)
	}
	m.turnEnded(s, "", false)
	m.stopping.Store(true)
	defer m.stopping.Store(false)
	if err := m.Answer(s.Info().ID, Answer{Request: ask2.Request, Text: "Yes"}); err != nil {
		t.Fatalf("late Answer while stopping: %v", err)
	}
	var foundNotice bool
	s.mu.Lock()
	for _, it := range s.items {
		if it.Kind == KindNotice && strings.Contains(it.Text, "could not resume automatically") {
			foundNotice = true
		}
	}
	s.mu.Unlock()
	if !foundNotice {
		t.Fatal("expected fallback notice when late answer could not auto-resume")
	}
}

func TestHubWriteStaysInsideAndKeepsBackup(t *testing.T) {
	m, _ := newTestManager(t)
	home := m.hubPlaces().home
	hub := filepath.Join(home, ".afzl-covey")
	for _, d := range []string{"memories", "guides", "sessions"} {
		if err := os.MkdirAll(filepath.Join(hub, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	mem := filepath.Join(hub, "memories", "MEMORIES.md")
	if err := os.WriteFile(mem, []byte("# Memories\n- old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hub, "AGENTS.md"), []byte("# rules\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.HubWrite(HubWriteRequest{Path: mem, Content: "- new", Append: true}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(mem); string(b) != "# Memories\n- old\n- new\n" {
		t.Fatalf("appended: %q", b)
	}
	backups, _ := filepath.Glob(filepath.Join(hub, ".rollback", "hub-edit-*", "*", "**"))
	found := false
	_ = filepath.Walk(filepath.Join(hub, ".rollback"), func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() && filepath.Base(p) == "MEMORIES.md" {
			b, _ := os.ReadFile(p)
			found = string(b) == "# Memories\n- old"
		}
		return nil
	})
	if !found {
		t.Fatalf("no backup of the old text (%v)", backups)
	}
	outside := filepath.Join(home, "notes.md")
	_ = os.WriteFile(outside, []byte("x"), 0o600)
	for _, bad := range []HubWriteRequest{
		{Path: outside, Content: "y"},
		{Path: filepath.Join(hub, "memories", "x.sh"), Content: "y", Create: true},
		{Path: filepath.Join(hub, "memories", "..", "..", "notes.md"), Content: "y"},
		{Path: "memories/MEMORIES.md", Content: "y"},
		{Path: filepath.Join(hub, "memories", "new.md"), Content: "y"}, // create not asked
	} {
		if _, err := m.HubWrite(bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if b, _ := os.ReadFile(outside); string(b) != "x" {
		t.Fatal("a file outside the hub changed")
	}
	link := filepath.Join(hub, "memories", "link.md")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := m.HubWrite(HubWriteRequest{Path: link, Content: "y"}); err == nil {
		t.Fatal("a symlink out of the hub was followed")
	}
	if _, err := m.HubWrite(HubWriteRequest{Path: filepath.Join(hub, "guides", "new.md"), Content: "# New", Create: true}); err != nil {
		t.Fatalf("create: %v", err)
	}
	// Shared AGENTS.md has a hard 8 KiB cap; guides can be larger.
	big := strings.Repeat("rule line\n", 900) // ~9000 bytes
	if _, err := m.HubWrite(HubWriteRequest{Path: filepath.Join(hub, "AGENTS.md"), Content: big}); err == nil {
		t.Fatal("oversized shared AGENTS.md should be rejected")
	}
	if _, err := m.HubWrite(HubWriteRequest{Path: filepath.Join(hub, "guides", "big.md"), Content: big, Create: true}); err != nil {
		t.Fatalf("large guide should be allowed: %v", err)
	}
}

func TestLookPathIn(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "covey")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "plain"), []byte("x"), 0o644)
	if got := lookPathIn("/nonexistent:"+dir, "covey"); got != exe {
		t.Fatalf("found %q", got)
	}
	if got := lookPathIn(dir, "plain"); got != "" {
		t.Fatalf("a non-executable file was taken: %q", got)
	}
}
