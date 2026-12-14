// Tests Covey MCP project_lock (status, claim, takeover, release, legacy migration) and project_recent_chats.
package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestMCPProjectLockLifecycleAndLegacyMigration(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	project := filepath.Join(t.TempDir(), "myproj")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	// Write a legacy .agent-session-lock to verify seamless detection + migration.
	legacy := filepath.Join(project, ".agent-session-lock")
	if err := os.WriteFile(legacy, []byte("agent_name: codex\nchat_session_id: old-1\nchat_path: /tmp/old.jsonl\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := &mcpEnv{state: state}
	ctx := context.Background()

	st, err := toolProjectLock(ctx, env, map[string]any{"action": "status", "folder": project, "agent_name": "agy", "chat_session_id": "new-2"})
	if err != nil {
		t.Fatal(err)
	}
	m := st.(map[string]any)
	if m["locked"] != true || m["owned_by_me"] != false {
		t.Fatalf("unexpected status: %+v", m)
	}

	// Claim should refuse while held by another session.
	cl, err := toolProjectLock(ctx, env, map[string]any{"action": "claim", "folder": project, "agent_name": "agy", "chat_session_id": "new-2"})
	if err != nil {
		t.Fatal(err)
	}
	if cl.(map[string]any)["claimed"] != false {
		t.Fatalf("expected claim to be refused while locked: %+v", cl)
	}

	// Takeover from inactive legacy owner succeeds, preserves resumed_from, and removes legacy file.
	tk, err := toolProjectLock(ctx, env, map[string]any{"action": "takeover", "folder": project, "agent_name": "agy", "chat_session_id": "new-2", "task": "finish work"})
	if err != nil {
		t.Fatal(err)
	}
	claim := tk.(map[string]any)["lock"].(projectLockClaim)
	if claim.AgentName != "agy" || claim.ResumedFrom == nil || claim.ResumedFrom.ChatSessionID != "old-1" {
		t.Fatalf("unexpected takeover claim: %+v", claim)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("expected legacy lock file to be migrated and removed")
	}

	// Different session cannot release our lock.
	if _, err := toolProjectLock(ctx, env, map[string]any{"action": "release", "folder": project, "agent_name": "claude", "chat_session_id": "other-3"}); err == nil {
		t.Fatal("expected release by non-owner to fail")
	}

	// Owner releases cleanly.
	rel, err := toolProjectLock(ctx, env, map[string]any{"action": "release", "folder": project, "agent_name": "agy", "chat_session_id": "new-2"})
	if err != nil || rel.(map[string]any)["released"] != true {
		t.Fatalf("release failed: %v %+v", err, rel)
	}
}
