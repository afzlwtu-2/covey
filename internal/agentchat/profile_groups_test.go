// Tests for profile workspaces (Paid Profiles, Free Profiles, Borrowed Profiles, custom groups) and their HTTP endpoints.
package agentchat

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestInferProfileGroup(t *testing.T) {
	groups := DefaultProfileGroups
	cases := []struct {
		name     string
		provider string
		plan     string
		borrowed string
		hold     string
		want     string
	}{
		{"borrowed_from", "codex", "plus", "POCO", "", "Paid Profiles"},
		{"hold_borrowed", "claude", "pro", "", "borrowed", "Paid Profiles"},
		{"hold_pending", "agy", "", "", "pending", "Free Profiles"},
		{"codex_free", "codex", "free", "", "", "Free Profiles"},
		{"codex_plus", "codex", "plus", "", "", "Paid Profiles"},
		{"claude_pro", "claude", "pro", "", "", "Paid Profiles"},
		{"claude_empty_plan", "claude", "", "", "", "Paid Profiles"},
		{"qwen_empty_plan", "qwen", "", "", "", "Free Profiles"},
		{"agy_empty_plan", "agy", "", "", "", "Free Profiles"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := InferProfileGroup(tc.provider, tc.plan, tc.borrowed, tc.hold, groups)
			if got != tc.want {
				t.Fatalf("InferProfileGroup(%q,%q,%q,%q) = %q, want %q",
					tc.provider, tc.plan, tc.borrowed, tc.hold, got, tc.want)
			}
		})
	}
}

func TestProfileGroupsAndAccountGroupAPI(t *testing.T) {
	m := NewManager(t.TempDir(), nil)
	h := m.Handler()

	// Defaults when nothing is saved (no Borrowed Profiles).
	got := m.ProfileGroups()
	if len(got) != 2 || got[0] != "Paid Profiles" || got[1] != "Free Profiles" {
		t.Fatalf("default ProfileGroups = %v", got)
	}

	// PUT /v1/chat/profile-groups saves custom groups, strips legacy "Borrowed Profiles",
	// and deduplicates case-insensitively.
	body, _ := json.Marshal(map[string]any{
		"groups": []string{"Paid Profiles", "Free Profiles", "Borrowed Profiles", "Team Backup", "paid profiles"},
	})
	req := httptest.NewRequest(http.MethodPut, Prefix+"/profile-groups", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT profile-groups status = %d: %s", rec.Code, rec.Body.String())
	}
	var putResp struct {
		ProfileGroups []string `json:"profile_groups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &putResp); err != nil {
		t.Fatal(err)
	}
	if len(putResp.ProfileGroups) != 3 || putResp.ProfileGroups[2] != "Team Backup" {
		t.Fatalf("PUT profile_groups = %v", putResp.ProfileGroups)
	}

	// POST /v1/chat/accounts/group moves a profile and auto-adds a new group.
	body, _ = json.Marshal(map[string]any{
		"provider": "agy",
		"account":  "gemsharing",
		"group":    "Shared Pool",
	})
	req = httptest.NewRequest(http.MethodPost, Prefix+"/accounts/group", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST accounts/group status = %d: %s", rec.Code, rec.Body.String())
	}
	var postResp struct {
		Group         string   `json:"group"`
		ProfileGroups []string `json:"profile_groups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &postResp); err != nil {
		t.Fatal(err)
	}
	if postResp.Group != "Shared Pool" {
		t.Fatalf("group = %q, want Shared Pool", postResp.Group)
	}
	if len(postResp.ProfileGroups) != 4 || postResp.ProfileGroups[3] != "Shared Pool" {
		t.Fatalf("profile_groups after move = %v", postResp.ProfileGroups)
	}
	if pref := m.Settings().Accounts["agy/gemsharing"]; pref.Group != "Shared Pool" {
		t.Fatalf("persisted AccountPrefs.Group = %q, want Shared Pool", pref.Group)
	}

	// Seed an in-memory cached quota readout and verify GET /v1/chat returns it immediately.
	m.quotaMu.Lock()
	m.quotas[accountKey("claude", "")] = Quota{
		Provider: "claude",
		Name:     "Claude Code",
		Plan:     "pro",
		Limits:   []Limit{{Window: "5h", UsedPercent: 25}},
		Updated:  1_700_000_000,
	}
	m.quotaMu.Unlock()
	cached := m.CachedAccountQuotas([]Account{{Provider: "claude", Account: "", Name: "Claude Code"}})
	if len(cached) != 1 || cached[0].Plan != "pro" || len(cached[0].Limits) != 1 || cached[0].Group != "Paid Profiles" {
		t.Fatalf("CachedAccountQuotas = %+v", cached)
	}

	// GET /v1/chat overview exposes profile_groups.
	req = httptest.NewRequest(http.MethodGet, Prefix, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET overview status = %d", rec.Code)
	}
	var ov struct {
		ProfileGroups []string `json:"profile_groups"`
		Quotas        []Quota  `json:"quotas"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	if len(ov.ProfileGroups) != 4 || ov.ProfileGroups[3] != "Shared Pool" {
		t.Fatalf("overview profile_groups = %v", ov.ProfileGroups)
	}
}
