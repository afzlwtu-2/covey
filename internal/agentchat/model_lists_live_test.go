// Live check (COVEY_LIVE_MODELS=STATE_FOLDER): asks every profile of a device for its own models.
package agentchat

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestModelListsLive(t *testing.T) {
	state := os.Getenv("COVEY_LIVE_MODELS")
	if state == "" {
		t.Skip("set COVEY_LIVE_MODELS to a device's Covey state folder")
	}
	m := NewManager(state, &Launcher{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	for _, a := range m.accountList(ctx) {
		start := time.Now()
		k, err := m.ModelsOf(ctx, a.Provider, a.Account)
		ids := []string{}
		for _, o := range k.Models {
			ids = append(ids, o.ID)
		}
		t.Logf("%s signed out %v: %v %q %v (%.1f s)", a.Name, a.SignedOut, ids, k.Model, err, time.Since(start).Seconds())
	}
	m.stopKeyrings()
}
