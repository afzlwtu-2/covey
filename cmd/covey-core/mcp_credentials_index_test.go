// Tests reading guides/credentials.md's index for credential_names: Hub names and prefixes, drift in both directions, and the table outside the index being ignored.
package main

import (
	"testing"

	"covey/internal/hubstore"
)

func TestCredentialIndexAndDrift(t *testing.T) {
	text := "# Credentials\n\n## Credential index\n\n| Path | What it grants | Used by |\n|---|---|---|\n" +
		"| `cloudflare/dns-api-token` | DNS edit | `cf-dns` |\n" +
		"| `gymfi/` → `~/.config/gymfi-secrets/` | GymFi keys | GymFi scripts |\n" +
		"| `dark-gem/livekit.json`, `dark-gem/livekit.yaml` | LiveKit | Dark Gem |\n" +
		"| `rok/owner` (copied from `ubuntu@dubai:/srv/x`) | Panel | panel.sh |\n" +
		"| `old/token` | Gone | nobody |\n" +
		"\n## CLI logins\n\n| Tool | Account | Notes |\n|---|---|---|\n| `gh` | afzl | |\n"
	rows := credentialIndex(text)
	keys := map[string]bool{}
	for _, r := range rows {
		keys[r.Key] = true
	}
	for _, want := range []string{"cloudflare/dns-api-token", "gymfi/", "dark-gem/livekit.json", "dark-gem/livekit.yaml", "rok/owner", "old/token"} {
		if !keys[want] {
			t.Errorf("missing key %s in %v", want, keys)
		}
	}
	for _, bad := range []string{"gh", "~/.config/gymfi-secrets/", "ubuntu@dubai:/srv/x"} {
		if keys[bad] {
			t.Errorf("%s is not a Hub name", bad)
		}
	}
	if r := rowFor(rows, "gymfi/apple/key.p8"); r == nil || r.Key != "gymfi/" || r.Grants != "GymFi keys" {
		t.Fatalf("prefix row: %+v", r)
	}
	entries := []hubstore.Entry{{Name: "cloudflare/dns-api-token"}, {Name: "gymfi/a"}, {Name: "dark-gem/livekit.json"},
		{Name: "dark-gem/livekit.yaml"}, {Name: "rok/owner"}, {Name: "new/thing"}, {Name: "legacy-backups/x"}}
	unindexed, stale := credentialDrift(rows, entries)
	if len(unindexed) != 1 || unindexed[0] != "new/thing" || len(stale) != 1 || stale[0] != "old/token" {
		t.Fatalf("drift: %v %v", unindexed, stale)
	}
}
