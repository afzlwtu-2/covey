package agentchat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"covey/internal/hubstore"
)

func TestInspectProjectMatchesHubSecretsAndRevealsEnv(t *testing.T) {
	m, home := newServerSyncTestManager(t, "laptop-id", "probook", false)
	proj := filepath.Join(home, "@Projects", "mine", "dark-gem")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	envContent := "API_KEY=secret-123\nDB_URL=postgres://localhost/darkgem\n"
	if err := os.WriteFile(filepath.Join(proj, ".env"), []byte(envContent), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := m.Secrets().Setup("1234"); err != nil {
		t.Fatal(err)
	}
	for _, e := range []hubstore.Entry{
		{Name: "dark-gem/api-key", Kind: hubstore.KindToken},
		{Name: "shared/postgres", Kind: hubstore.KindPassword, Tags: []string{"dark-gem"}},
		{Name: "firebase/admin", Kind: hubstore.KindKey, Note: "Used by dark-gem backend"},
		{Name: "other-project/token", Kind: hubstore.KindToken},
	} {
		if _, err := m.Secrets().Put(e, []byte("val")); err != nil {
			t.Fatal(err)
		}
	}

	info, err := m.InspectProject(proj)
	if err != nil {
		t.Fatalf("InspectProject: %v", err)
	}
	if !info.StoreStatus.Exists || info.StoreStatus.Count != 4 {
		t.Fatalf("unexpected store status: %+v", info.StoreStatus)
	}
	if len(info.AllSecrets) != 4 {
		t.Fatalf("expected 4 AllSecrets, got %d", len(info.AllSecrets))
	}
	if len(info.ProjectSecrets) != 3 {
		t.Fatalf("expected 3 matched ProjectSecrets, got %d (%+v)", len(info.ProjectSecrets), info.ProjectSecrets)
	}
	for _, ps := range info.ProjectSecrets {
		if ps.Name == "other-project/token" {
			t.Fatalf("unrelated secret matched project: %+v", ps)
		}
	}

	// Default .env read is redacted; explicit reveal returns real values.
	redacted, err := m.ReadProjectFile(proj, ".env")
	if err != nil {
		t.Fatalf("ReadProjectFile: %v", err)
	}
	if !redacted.Redacted || strings.Contains(redacted.Content, "secret-123") {
		t.Fatalf("expected redacted .env preview, got %+v", redacted)
	}
	revealed, err := m.ReadProjectFileRevealed(proj, ".env", true)
	if err != nil {
		t.Fatalf("ReadProjectFileRevealed: %v", err)
	}
	if revealed.Redacted || !strings.Contains(revealed.Content, "secret-123") {
		t.Fatalf("expected revealed .env preview, got %+v", revealed)
	}
}
