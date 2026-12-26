package agentchat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"covey/internal/hubstore"
)

func newServerSyncTestManager(t *testing.T, id, name string, isServer bool) (*Manager, string) {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	state := filepath.Join(root, "state")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	l := &Launcher{Env: func() []string { return []string{"HOME=" + home} }}
	m := NewManager(state, l)
	m.NoKeeper = true
	m.DeviceID = func() string { return id }
	m.DeviceName = func() string { return name }
	m.Secrets().ScryptN = 1 << 12
	if isServer {
		s := m.Settings()
		s.Role = RoleServer
		s.Hub = id
		if err := m.SaveSettings(s); err != nil {
			t.Fatal(err)
		}
	}
	return m, home
}

func wireSyncMesh(t *testing.T, peers map[string]*Manager) {
	t.Helper()
	handlers := map[string]http.Handler{}
	for id, m := range peers {
		handlers[id] = m.Handler()
	}
	for selfID, self := range peers {
		selfID, self := selfID, self
		self.PeerIDs = func() []string {
			var out []string
			for id := range peers {
				if id != selfID {
					out = append(out, id)
				}
			}
			return out
		}
		self.PeerName = func(id string) string {
			if p, ok := peers[id]; ok {
				return p.DeviceName()
			}
			return id
		}
		self.PeerKind = func(id string) string {
			if p, ok := peers[id]; ok && p.Settings().ServerAgent() {
				return "server"
			}
			return "device"
		}
		self.PeerJSON = func(ctx context.Context, peer, method, path string, in, out any) error {
			h, ok := handlers[peer]
			if !ok {
				return fmt.Errorf("peer %s offline", peer)
			}
			var body *bytes.Reader
			if in != nil {
				b, err := json.Marshal(in)
				if err != nil {
					return err
				}
				body = bytes.NewReader(b)
			} else {
				body = bytes.NewReader(nil)
			}
			req := httptest.NewRequest(method, "http://peer"+path, body).WithContext(ctx)
			req.Header.Set(PeerHeader, selfID)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code >= 400 {
				return fmt.Errorf("HTTP %d: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
			}
			if out != nil && rec.Body.Len() > 0 {
				return json.Unmarshal(rec.Body.Bytes(), out)
			}
			return nil
		}
	}
}

func TestServerSyncAgentHubMCPAndZeroKnowledgeSecrets(t *testing.T) {
	dubai, _ := newServerSyncTestManager(t, "dubai-id", "dubai", true)
	laptop, laptopHome := newServerSyncTestManager(t, "laptop-id", "probook", false)
	phone, phoneHome := newServerSyncTestManager(t, "phone-id", "poco", false)

	for _, dev := range []*Manager{laptop, phone} {
		s := dev.Settings()
		s.Hub = "dubai-id"
		if err := dev.SaveSettings(s); err != nil {
			t.Fatal(err)
		}
	}

	// Seed Agent Hub docs, MCP servers, and encrypted credential store on laptop.
	hubDir := filepath.Join(laptopHome, ".afzl-covey")
	for rel, body := range map[string]string{
		"AGENTS.md":            "# Shared Rules\nAlways verify.\n",
		"memories/MEMORIES.md": "# Memories\n- Timezone Asia/Karachi\n",
		"guides/deploy.md":     "# Deploy\nRun deploy script.\n",
		"mcp/servers.json":     `{"version":1,"servers":{"covey":{"command":"covey","args":["mcp"]}}}`,
	} {
		full := filepath.Join(hubDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	recKey, err := laptop.Secrets().Setup("1234")
	if err != nil {
		t.Fatalf("laptop secrets setup: %v", err)
	}
	if _, err := laptop.Secrets().Put(hubstore.Entry{Name: "covey/firebase-key", Kind: hubstore.KindToken}, []byte("super-secret-token-1")); err != nil {
		t.Fatalf("laptop put secret: %v", err)
	}

	// Laptop syncs to Dubai while phone is offline.
	wireSyncMesh(t, map[string]*Manager{"dubai-id": dubai, "laptop-id": laptop})
	if err := laptop.SyncWithServer(context.Background(), true); err != nil {
		t.Fatalf("laptop sync to dubai: %v", err)
	}

	// Verify Dubai never stores plaintext secret values anywhere under its state dir.
	err = filepath.Walk(dubai.State, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		if bytes.Contains(b, []byte("super-secret-token-1")) {
			t.Fatalf("plaintext secret leaked onto Dubai server in %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Now laptop goes OFFLINE! Phone comes online and syncs ONLY with Dubai.
	wireSyncMesh(t, map[string]*Manager{"dubai-id": dubai, "phone-id": phone})
	if err := phone.SyncWithServer(context.Background(), true); err != nil {
		t.Fatalf("phone sync from dubai: %v", err)
	}

	// Verify phone received Hub docs and MCP registry.
	for rel, want := range map[string]string{
		"AGENTS.md":            "# Shared Rules\nAlways verify.\n",
		"memories/MEMORIES.md": "# Memories\n- Timezone Asia/Karachi\n",
		"guides/deploy.md":     "# Deploy\nRun deploy script.\n",
		"mcp/servers.json":     `{"version":1,"servers":{"covey":{"command":"covey","args":["mcp"]}}}`,
	} {
		got, err := os.ReadFile(filepath.Join(phoneHome, ".afzl-covey", filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("phone missing %s: %v", rel, err)
		}
		if string(got) != want {
			t.Fatalf("phone %s = %q, want %q", rel, got, want)
		}
	}

	// Verify phone received encrypted secrets: needs one-time recovery key (zero-knowledge),
	// then decrypts laptop's secret even though laptop is completely offline!
	st := phone.Secrets().Status()
	if !st.Exists || !st.NeedsRecovery {
		t.Fatalf("expected phone store NeedsRecovery=true before recovery, got %+v", st)
	}
	if err := phone.Secrets().Recover(recKey, "5678", "", time.Time{}); err != nil {
		t.Fatalf("phone recover: %v", err)
	}
	_, val, err := phone.Secrets().Value("covey/firebase-key")
	if err != nil || string(val) != "super-secret-token-1" {
		t.Fatalf("phone decrypt secret while laptop offline: %q err=%v", val, err)
	}

	// Laptop comes back online, adds a second secret, syncs to Dubai, then goes offline again.
	// Phone syncs and unlocks with its OWN PIN ("5678") without needing recovery key again!
	wireSyncMesh(t, map[string]*Manager{"dubai-id": dubai, "laptop-id": laptop})
	if _, err := laptop.Secrets().Put(hubstore.Entry{Name: "gymfi/db-pass", Kind: hubstore.KindPassword}, []byte("p@ssw0rd-2")); err != nil {
		t.Fatalf("laptop put secret 2: %v", err)
	}
	if err := laptop.SyncWithServer(context.Background(), true); err != nil {
		t.Fatalf("laptop sync 2: %v", err)
	}
	wireSyncMesh(t, map[string]*Manager{"dubai-id": dubai, "phone-id": phone})
	if err := phone.SyncWithServer(context.Background(), true); err != nil {
		t.Fatalf("phone sync 2: %v", err)
	}
	phone.Secrets().Lock()
	if err := phone.Secrets().Unlock("5678", "", time.Time{}); err != nil {
		t.Fatalf("phone unlock with own PIN after update: %v", err)
	}
	_, val2, err := phone.Secrets().Value("gymfi/db-pass")
	if err != nil || string(val2) != "p@ssw0rd-2" {
		t.Fatalf("phone decrypt secret 2: %q err=%v", val2, err)
	}
}

func TestServerSyncCategoryTogglesRespected(t *testing.T) {
	dubai, _ := newServerSyncTestManager(t, "dubai-id", "dubai", true)
	laptop, laptopHome := newServerSyncTestManager(t, "laptop-id", "probook", false)
	s := laptop.Settings()
	s.Hub = "dubai-id"
	off := false
	s.ServerSync.Secrets = &off
	s.ServerSync.MCP = &off
	if err := laptop.SaveSettings(s); err != nil {
		t.Fatal(err)
	}

	hubDir := filepath.Join(laptopHome, ".afzl-covey")
	_ = os.MkdirAll(filepath.Join(hubDir, "mcp"), 0o700)
	_ = os.WriteFile(filepath.Join(hubDir, "AGENTS.md"), []byte("# Rules\n"), 0o600)
	_ = os.WriteFile(filepath.Join(hubDir, "mcp", "servers.json"), []byte(`{"version":1}`), 0o600)
	if _, err := laptop.Secrets().Setup("1234"); err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.Secrets().Put(hubstore.Entry{Name: "test/key"}, []byte("val")); err != nil {
		t.Fatal(err)
	}

	wireSyncMesh(t, map[string]*Manager{"dubai-id": dubai, "laptop-id": laptop})
	if err := laptop.SyncWithServer(context.Background(), true); err != nil {
		t.Fatal(err)
	}

	mf := dubai.serverSyncGetManifest()
	if _, ok := mf.Files["AGENTS.md"]; !ok {
		t.Fatalf("expected AGENTS.md synced when AgentHub=true")
	}
	if _, ok := mf.Files["mcp/servers.json"]; ok {
		t.Fatalf("expected mcp/servers.json NOT synced when MCP=false")
	}
	if mf.Secrets != nil {
		t.Fatalf("expected secrets NOT synced when Secrets=false")
	}
}

func TestServerSyncHandlesOlderServer404Gracefully(t *testing.T) {
	laptop, _ := newServerSyncTestManager(t, "laptop-id", "probook", false)
	s := laptop.Settings()
	s.Hub = "dubai-id"
	if err := laptop.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	laptop.PeerName = func(id string) string { return "dubai" }
	laptop.PeerJSON = func(ctx context.Context, peer, method, path string, in, out any) error {
		return fmt.Errorf("HTTP 404: page not found")
	}
	err := laptop.SyncWithServer(context.Background(), true)
	if err == nil {
		t.Fatalf("expected 404 error")
	}
	st := laptop.ServerSyncStatus()
	if !st.ServerNeedsUpdate || !strings.Contains(st.LastError, "Update Covey on dubai") {
		t.Fatalf("expected ServerNeedsUpdate status, got %+v", st)
	}
}
