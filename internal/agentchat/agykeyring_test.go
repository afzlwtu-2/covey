// Tests that agyKeyring isolates Antigravity sign-in items per account while forwarding non-Antigravity keyring lookups, writes and deletes (such as `gh`) to the desktop Secret Service.
package agentchat

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestAgyKeyringForwardsNonAgySecretsToDesktopBus(t *testing.T) {
	for _, tool := range []string{"dbus-daemon", "secret-tool"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	ctx := context.Background()

	// Start a mock "desktop" Secret Service bus holding both a gh token and a default agy sign-in.
	desktopState := t.TempDir()
	desktopMgr := NewManager(desktopState, &Launcher{Env: func() []string {
		return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	}})
	defer desktopMgr.stopKeyrings()
	desktopSeed := ssFile{Items: []ssStored{
		{
			Label:       "gh:github.com",
			Attributes:  map[string]string{"service": "gh:github.com", "username": "afzlwtu-2"},
			Value:       []byte("gho_desktop_token_123"),
			ContentType: "text/plain",
		},
		{
			Label:       "Password for 'antigravity' on 'gemini'",
			Attributes:  map[string]string{"service": "gemini", "username": "antigravity"},
			Value:       []byte(`{"id_token_email":"desktop-default@example.com"}`),
			ContentType: "text/plain",
		},
	}}
	b, _ := json.Marshal(desktopSeed)
	if err := os.MkdirAll(desktopState+"/agentchat/agy-keyrings", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(desktopMgr.agyKeyringFile("desktop"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	desktopEnv, desktopHold, err := desktopMgr.agyAccountEnv(ctx, "desktop")
	if err != nil {
		t.Fatal(err)
	}
	defer desktopHold()
	desktopBus := desktopEnv["DBUS_SESSION_BUS_ADDRESS"]

	// Start Covey's private agy keyring for account "work", with the mock desktop bus in its env.
	workState := t.TempDir()
	workMgr := NewManager(workState, &Launcher{Env: func() []string {
		return []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + t.TempDir(),
			"DBUS_SESSION_BUS_ADDRESS=" + desktopBus,
		}
	}})
	defer workMgr.stopKeyrings()
	workSeed := ssFile{Items: []ssStored{
		{
			Label:       "Password for 'antigravity' on 'gemini'",
			Attributes:  map[string]string{"service": "gemini", "username": "antigravity"},
			Value:       []byte(`{"id_token_email":"work-account@example.com"}`),
			ContentType: "text/plain",
		},
	}}
	wb, _ := json.Marshal(workSeed)
	if err := os.MkdirAll(workState+"/agentchat/agy-keyrings", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(workMgr.agyKeyringFile("work"), wb, 0o600); err != nil {
		t.Fatal(err)
	}
	workEnv, workHold, err := workMgr.agyAccountEnv(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	defer workHold()
	workBus := workEnv["DBUS_SESSION_BUS_ADDRESS"]
	if workBus == desktopBus {
		t.Fatal("private agy bus must differ from desktop bus")
	}

	lookup := func(bus string, args ...string) (string, error) {
		cmd := exec.Command("secret-tool", append([]string{"lookup"}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "DBUS_SESSION_BUS_ADDRESS=" + bus}
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}

	// 1. Antigravity lookup stays isolated to the private "work" account (never sees desktop-default).
	gotAgy, err := lookup(workBus, "service", "gemini", "username", "antigravity")
	if err != nil || !strings.Contains(gotAgy, "work-account@example.com") {
		t.Fatalf("agy lookup on private bus = %q, %v", gotAgy, err)
	}

	// 2. Non-Antigravity lookup (gh:github.com) forwards transparently to the desktop keyring.
	gotGH, err := lookup(workBus, "service", "gh:github.com", "username", "afzlwtu-2")
	if err != nil || gotGH != "gho_desktop_token_123" {
		t.Fatalf("gh lookup via private bus = %q, %v", gotGH, err)
	}

	// 2b. Verify go-keyring's exact D-Bus sequence (used by `gh`):
	// OpenSession("plain") → ReadAlias("default") → Collection.SearchItems → Item.GetSecret → Close.
	c, err := dbus.Connect(workBus)
	if err != nil {
		t.Fatalf("connect private bus: %v", err)
	}
	defer c.Close()
	var ignored dbus.Variant
	var sess dbus.ObjectPath
	if err := c.Object(ssName, ssPath).Call(ssService+".OpenSession", 0, "plain", dbus.MakeVariant("")).Store(&ignored, &sess); err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer func() { _ = c.Object(ssName, sess).Call(ssSession+".Close", 0).Err }()
	var coll dbus.ObjectPath
	if err := c.Object(ssName, ssPath).Call(ssService+".ReadAlias", 0, "default").Store(&coll); err != nil {
		t.Fatalf("ReadAlias: %v", err)
	}
	var items []dbus.ObjectPath
	if err := c.Object(ssName, coll).Call(ssCollection+".SearchItems", 0, map[string]string{
		"service": "gh:github.com", "username": "afzlwtu-2",
	}).Store(&items); err != nil || len(items) != 1 {
		t.Fatalf("Collection.SearchItems: %v, %v", items, err)
	}
	var sec ssSecret
	if err := c.Object(ssName, items[0]).Call(ssItem+".GetSecret", 0, sess).Store(&sec); err != nil || string(sec.Value) != "gho_desktop_token_123" {
		t.Fatalf("Item.GetSecret: %q, %v", string(sec.Value), err)
	}

	// 3. Storing a non-Antigravity secret via the private bus writes to the desktop keyring,
	//    never polluting the private agy-keyrings/work.json file.
	store := exec.Command("secret-tool", "store", "--label=gh:other", "service", "gh:github.com", "username", "other")
	store.Env = []string{"PATH=" + os.Getenv("PATH"), "DBUS_SESSION_BUS_ADDRESS=" + workBus}
	store.Stdin = strings.NewReader("gho_new_token_456")
	if out, err := store.CombinedOutput(); err != nil {
		t.Fatalf("store via private bus: %v (%s)", err, out)
	}
	gotOtherDesktop, err := lookup(desktopBus, "service", "gh:github.com", "username", "other")
	if err != nil || gotOtherDesktop != "gho_new_token_456" {
		t.Fatalf("stored secret missing on desktop bus: %q, %v", gotOtherDesktop, err)
	}
	rawWork, err := os.ReadFile(workMgr.agyKeyringFile("work"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawWork), "gho_new_token_456") || strings.Contains(string(rawWork), "gh:github.com") {
		t.Fatalf("private agy keyring file was polluted with desktop secret: %s", rawWork)
	}

	// 4. Clearing a proxied secret deletes it from the desktop keyring.
	clear := exec.Command("secret-tool", "clear", "service", "gh:github.com", "username", "other")
	clear.Env = []string{"PATH=" + os.Getenv("PATH"), "DBUS_SESSION_BUS_ADDRESS=" + workBus}
	if out, err := clear.CombinedOutput(); err != nil {
		t.Fatalf("clear via private bus: %v (%s)", err, out)
	}
	if got, err := lookup(desktopBus, "service", "gh:github.com", "username", "other"); err == nil && got != "" {
		t.Fatalf("cleared secret still present on desktop bus: %q", got)
	}

	// 5. Empty Antigravity keyring still refuses to fall back to the desktop's Antigravity sign-in.
	emptyEnv, emptyHold, err := workMgr.agyEnv(ctx, "fresh-empty", true)
	if err != nil {
		t.Fatal(err)
	}
	defer emptyHold()
	if got, err := lookup(emptyEnv["DBUS_SESSION_BUS_ADDRESS"], "service", "gemini", "username", "antigravity"); err == nil && got != "" {
		t.Fatalf("empty agy keyring leaked desktop agy sign-in: %q", got)
	}
}
