// Tests the covey agents TUI new-chat setup (model, effort, folder, Quick chat, device, accounts & limits) and in-chat CLI notices, OSC-8 hyperlinks, links menu and slash commands.
package main

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"covey/internal/agentchat"
)

func TestNewChatDraftAndMenuFitsWidths(t *testing.T) {
	ov := aiOverview{
		Home: "/home/owner",
		Host: "probook",
		Providers: []agentchat.ProviderStatus{
			{Provider: agentchat.Provider{ID: "claude", Name: "Claude Code", Terminal: []string{"claude"}}, Available: true},
			{Provider: agentchat.Provider{ID: "codex", Name: "Codex", Terminal: []string{"codex"}}, Available: true},
		},
		Recent:        []string{"/home/owner/@Projects/mine/covey", "/home/owner/@Projects/mine/rok"},
		PinnedFolders: []string{"/home/owner/@Projects/mine/covey"},
		KnownModels: map[string]agentchat.KnownModels{
			"claude": {
				Model: "sonnet",
				Models: []agentchat.Option{
					{ID: "opus", Name: "Opus", Efforts: []string{"low", "medium", "high"}},
					{ID: "sonnet", Name: "Sonnet", Efforts: []string{"low", "high"}},
				},
			},
			"codex/work": {
				Model: "gpt-6",
				Models: []agentchat.Option{
					{ID: "gpt-6", Name: "GPT-6", Efforts: []string{"low", "medium", "high"}},
				},
			},
		},
		Modes: map[string][]agentchat.Option{
			"claude": {{ID: "default", Name: "Default"}, {ID: "bypassPermissions", Name: "YOLO"}},
			"codex":  {{ID: "ask", Name: "Ask"}, {ID: "yolo", Name: "YOLO"}},
		},
		Accounts: []struct {
			Provider     string `json:"provider"`
			Account      string `json:"account"`
			Name         string `json:"name"`
			Active       bool   `json:"active"`
			Group        string `json:"group"`
			BorrowedFrom string `json:"borrowed_from"`
			LentTo       string `json:"lent_to"`
			HoldState    string `json:"hold_state"`
		}{
			{Provider: "codex", Account: "work", Name: "Codex · work", Active: true},
		},
	}
	agents := terminalAgents(ov.Providers)
	d := initNewChatDraft(ov, agents, "", "", "/home/owner/@Projects/mine/covey", false)
	if d.provider != "claude" || d.model != "sonnet" || d.effort != "high" || d.mode != "bypassPermissions" {
		t.Fatalf("unexpected defaults: %+v", d)
	}
	d.setModel("opus")
	d.effort = "medium"
	d.setProvider("codex")
	if d.account != "work" || d.model != "gpt-6" || d.effort != "high" || d.mode != "yolo" {
		t.Fatalf("after switching provider: %+v", d)
	}
	d.quick = true
	d.interaction = agentchat.ModeUnattended
	d.loop = true
	req := d.toRequest()
	if !req.Quick || req.Cwd != "" || req.Model != "gpt-6" || req.Effort != "high" || req.Mode != "yolo" || !req.Loop || req.Interaction != agentchat.ModeUnattended {
		t.Fatalf("toRequest: %+v", req)
	}
	initInfo := d.toInitialInfo()
	if len(initInfo.Models) != 1 || len(initInfo.Modes) != 2 {
		t.Fatalf("toInitialInfo missing preloaded models/modes: %+v", initInfo)
	}
	ui := &aiUI{cwd: "/home/owner/@Projects/mine/covey", home: "/home/owner"}
	devs := []agentchat.HubDevice{{ID: "poco1", Name: "POCO"}}
	for _, w := range []int{40, 60, 100} {
		l := newAgentList(ui.cwd, ui.home, true)
		l.width, l.height = w, 24
		l.openMenu(ui.newChatMenu(l, devs, d))
		lines := l.render()
		checkFits(t, l, lines)
		out := screenText(lines)
		for _, want := range []string{"Start chat", "Location", "Agent", "Model", "Effort", "Permissions", "Device"} {
			if !strings.Contains(out, want) {
				t.Errorf("width %d missing %q:\n%s", w, want, out)
			}
		}
	}
}

func TestChatViewNoticesLinksAndSlashCommands(t *testing.T) {
	v := newChatView(true, chatTestHome, "")
	v.width, v.height = 40, 24
	v.apply(agentchat.Events{
		Seq:   1,
		Reset: true,
		Info: &agentchat.Info{
			ID: "c1", Provider: "codex", Title: "Notice check", Cwd: chatTestHome + "/covey", Status: agentchat.StatusIdle,
			Model:  "gpt-6",
			Effort: "high",
			Models: []agentchat.Option{{ID: "gpt-6", Name: "GPT-6", Efforts: []string{"low", "high"}}},
			Modes:  []agentchat.Option{{ID: "ask", Name: "Ask"}, {ID: "yolo", Name: "YOLO"}},
		},
		Items: []agentchat.Item{
			{ID: "n1", Kind: agentchat.KindNotice, NoticeKind: "tip", Text: "Use /review before committing."},
			{ID: "n2", Kind: agentchat.KindNotice, NoticeKind: "offer", Text: "Extra usage is available.\n\nhttps://example.com/plans"},
			{ID: "n3", Kind: agentchat.KindNotice, NoticeKind: "warning", Text: "See [status page](https://status.example.com) and https://example.com/docs."},
			{ID: "n4", Kind: agentchat.KindNotice, NoticeKind: "alert", Text: "Unsafe file:///etc/passwd ignored."},
		},
	})
	for _, w := range []int{40, 80} {
		v.width = w
		lines, _ := v.render()
		checkChatFits(t, v, lines)
		for _, raw := range lines {
			if strings.Contains(raw, "\n") {
				t.Fatalf("width %d: raw newline leaked into rendered line: %q", w, raw)
			}
		}
		out := screenText(lines)
		for _, want := range []string{"TIP", "OFFER", "WARNING", "ALERT", "status page", "https://example.com/plans"} {
			if !strings.Contains(out, want) {
				t.Errorf("width %d missing %q in:\n%s", w, want, out)
			}
		}
		joined := strings.Join(lines, "\n")
		if !strings.Contains(joined, "\x1b]8;;https://example.com/plans\x1b\\") || !strings.Contains(joined, "\x1b]8;;https://status.example.com\x1b\\") {
			t.Errorf("width %d missing OSC-8 hyperlink", w)
		}
		if strings.Contains(joined, "\x1b]8;;file://") {
			t.Errorf("width %d emitted unsafe file:// OSC-8 hyperlink", w)
		}
	}
	links := extractChatLinks(v.items)
	if len(links) != 3 {
		t.Fatalf("expected 3 safe links, got %+v", links)
	}
	v.info.CPU = "default"
	// Slash commands open local menus or emit fetch commands.
	for _, tc := range []struct {
		cmd      string
		wantMenu string
		wantOp   string
	}{
		{"/model", "Model", ""},
		{"/effort", "Effort", ""},
		{"/questions", "Questions", ""},
		{"/cpu", "CPU", ""},
		{"/links", "Links", ""},
		{"/mcp", "", "fetch-mcp"},
		{"/instructions", "", "fetch-instructions"},
		{"/processes", "", "fetch-processes"},
		{"/limits", "", "fetch-limits"},
	} {
		v.menu = nil
		v.comp.set(tc.cmd)
		got := v.key(tkey{name: "enter"})
		if tc.wantMenu != "" {
			if v.menu == nil || v.menu.title != tc.wantMenu {
				t.Fatalf("%s: got menu %v, want %q", tc.cmd, v.menu, tc.wantMenu)
			}
		} else if got.op != tc.wantOp {
			t.Fatalf("%s: got op %q, want %q", tc.cmd, got.op, tc.wantOp)
		}
	}
	// The CPU choice is sent to the chat; the one it has changes nothing.
	v.menu = nil
	v.comp.set("/cpu")
	v.key(tkey{name: "enter"})
	if got := v.key(tkey{name: "enter"}); got.op != "" || v.menu != nil {
		t.Fatalf("/cpu with the current choice: %+v", got)
	}
	v.comp.set("/cpu")
	v.key(tkey{name: "enter"})
	v.key(tkey{name: "down"})
	if got := v.key(tkey{name: "enter"}); got.op != "config" || got.config.CPU == nil || *got.config.CPU != "least" {
		t.Fatalf("/cpu least: %+v", got)
	}
	// Choosing a link in /links emits open-url.
	v.menu = nil
	v.comp.set("/links")
	v.key(tkey{name: "enter"})
	cmd := v.key(tkey{name: "enter"})
	if cmd.op != "open-url" || !strings.HasPrefix(cmd.text, "https://") {
		t.Fatalf("links enter: %+v", cmd)
	}
}

func TestAgentsScreenNewChatLocationModelAndActions(t *testing.T) {
	state, err := os.MkdirTemp("/tmp", "covey-tui-new-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	t.Setenv("COVEY_CHAT_ID", "")
	t.Setenv("COVEY_SECRET_GRANT", "")

	var (
		mu       sync.Mutex
		created  *agentchat.CreateRequest
		usedSign string
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, agentchat.Prefix)
		switch {
		case path == "":
			_ = json.NewEncoder(w).Encode(aiOverview{
				Home: "/home/owner",
				Host: "probook",
				Providers: []agentchat.ProviderStatus{
					{Provider: agentchat.Provider{ID: "claude", Name: "Claude Code", Terminal: []string{"claude"}}, Available: true},
					{Provider: agentchat.Provider{ID: "codex", Name: "Codex", Terminal: []string{"codex"}}, Available: true},
				},
				Recent: []string{"/home/owner/@Projects/mine/covey", "/home/owner/@Projects/mine/rok"},
				KnownModels: map[string]agentchat.KnownModels{
					"claude": {Model: "sonnet", Models: []agentchat.Option{{ID: "sonnet", Name: "Sonnet"}, {ID: "opus", Name: "Opus", Efforts: []string{"low", "high"}}}},
				},
				Modes: map[string][]agentchat.Option{
					"claude": {{ID: "default", Name: "Ask"}, {ID: "bypassPermissions", Name: "YOLO"}},
				},
				Accounts: []struct {
					Provider     string `json:"provider"`
					Account      string `json:"account"`
					Name         string `json:"name"`
					Active       bool   `json:"active"`
					Group        string `json:"group"`
					BorrowedFrom string `json:"borrowed_from"`
					LentTo       string `json:"lent_to"`
					HoldState    string `json:"hold_state"`
				}{
					{Provider: "claude", Account: "max", Name: "Claude · max", Active: true},
				},
			})
		case path == "/mode":
			_ = json.NewEncoder(w).Encode(map[string]string{"mode": agentchat.ModeAttended})
		case path == "/history":
			_ = json.NewEncoder(w).Encode(agentchat.HistoryResult{})
		case path == "/hub/devices":
			_ = json.NewEncoder(w).Encode(map[string]any{"devices": []agentchat.HubDevice{{ID: "poco1", Name: "POCO"}}})
		case path == "/dirs/find":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"folders": []agentchat.FolderHit{{Path: "/home/owner/@Projects/mine/rok", Source: "zoxide", Git: true}},
			})
		case path == "/quota":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"quotas": []agentchat.Quota{{Provider: "claude", Account: "max", Name: "Claude · max", Active: true, Limits: []agentchat.Limit{{Window: "5h", UsedPercent: 20}}}},
			})
		case path == "/signins/use":
			var body struct{ Provider, Account string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			usedSign = body.Provider + "/" + body.Account
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		case path == "/sessions" && r.Method == http.MethodPost:
			var req agentchat.CreateRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			created = &req
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(agentchat.Info{ID: "new1", Provider: req.Provider, Cwd: req.Cwd, Model: req.Model, Effort: req.Effort, Mode: req.Mode, Status: agentchat.StatusIdle})
		case path == "/sessions/new1/events":
			_ = json.NewEncoder(w).Encode(agentchat.Events{Seq: 1, Reset: true, Info: &agentchat.Info{ID: "new1", Provider: "claude", Cwd: "/home/owner/@Projects/mine/rok", Model: "opus", Effort: "high", Mode: "bypassPermissions", Status: agentchat.StatusIdle}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	ln, err := net.Listen("unix", chatSocket(state))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Close() })

	pr, pw := io.Pipe()
	defer pw.Close()
	shown := &syncBuffer{}
	ui := &aiUI{c: newChatClient(state, 30), in: bufio.NewReader(pr), out: shown, width: 80, height: 24, home: "/home/owner", cwd: "/home/owner/@Projects/mine/covey", color: false}
	sio := screenIO{enter: func() error { return nil }, leave: func() {}, size: func() (int, int) { return 80, 24 }}
	var ov aiOverview
	if err := ui.c.call("", http.MethodGet, agentchat.Prefix, nil, &ov); err != nil {
		t.Fatal(err)
	}
	waitFor := func(want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(lastFrame(shown.String()), want) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("screen never showed %q:\n%s", want, lastFrame(shown.String()))
	}
	done := make(chan error, 1)
	go func() {
		done <- ui.agentsScreen(ov, terminalAgents(ov.Providers), sio)
	}()
	waitFor("+ New chat")
	// Open Tab menu -> Accounts & limits -> switch sign-in.
	_, _ = pw.Write([]byte("\t"))
	waitFor("Accounts & limits")
	_, _ = pw.Write([]byte("4")) // 1 New chat, 2 New quick chat, 3 Switch device, 4 Accounts & limits
	waitFor("Claude · max")
	_, _ = pw.Write([]byte("\r"))
	waitFor("Terminals now use")
	mu.Lock()
	gotSign := usedSign
	mu.Unlock()
	if gotSign != "claude/max" {
		t.Fatalf("signins/use got %q", gotSign)
	}

	// Open New chat -> pick Location -> Search -> rok, pick Model -> Opus, then Start chat.
	_, _ = pw.Write([]byte("\r"))
	waitFor("Start chat")
	_, _ = pw.Write([]byte("2")) // Location
	waitFor("Quick chat")
	_, _ = pw.Write([]byte("4")) // Search or enter path…
	waitFor("Find folder:")
	_, _ = pw.Write([]byte("rok"))
	waitFor("rok")
	_, _ = pw.Write([]byte("\r"))
	waitFor("Start chat")
	_, _ = pw.Write([]byte("5")) // Model (1 Start, 2 Location, 3 Agent, 4 Sign-in, 5 Model)
	waitFor("Opus")
	_, _ = pw.Write([]byte("2")) // Opus
	waitFor("Opus")
	_, _ = pw.Write([]byte("1")) // Start chat
	waitFor("No messages yet")

	// Back to list and quit.
	_, _ = pw.Write([]byte("\x1b"))
	waitFor("+ New chat")
	_, _ = pw.Write([]byte("\x1b"))
	select {
	case err := <-done:
		if err != nil && err != errQuit {
			t.Fatalf("agentsScreen: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Esc did not quit agentsScreen")
	}

	mu.Lock()
	defer mu.Unlock()
	if created == nil {
		t.Fatal("chat was not created")
	}
	if created.Provider != "claude" || created.Cwd != "/home/owner/@Projects/mine/rok" || created.Model != "opus" || created.Effort != "high" || created.Mode != "bypassPermissions" {
		t.Fatalf("unexpected create request: %+v", created)
	}
}
