// Tests fleet-wide unmetered Wi-Fi syncing between Seat Hub and linked Covey devices.
package agentchat

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

func TestHubFreeWiFiSync(t *testing.T) {
	ctx := context.Background()
	hub, _ := newTestManager(t)
	if err := hub.SaveSettings(Settings{Role: "cloud"}); err != nil {
		t.Fatal(err)
	}
	hubSrv := httptest.NewServer(hub.Handler())
	defer hubSrv.Close()

	newClient := func() *Manager {
		c, _ := newTestManager(t)
		if err := c.SaveSettings(Settings{Hub: "hub-1"}); err != nil {
			t.Fatal(err)
		}
		c.PeerJSON = func(ctx context.Context, peer, method, path string, in, out any) error {
			var body io.Reader
			if in != nil {
				b, err := json.Marshal(in)
				if err != nil {
					return err
				}
				body = bytes.NewReader(b)
			}
			req, err := http.NewRequestWithContext(ctx, method, hubSrv.URL+path, body)
			if err != nil {
				return err
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if out != nil {
				return json.NewDecoder(resp.Body).Decode(out)
			}
			return nil
		}
		return c
	}

	laptop := newClient()
	phone := newClient()

	var phoneWiFi []string
	var phoneUpdated int64
	phone.OnFreeWiFiSync = func(list []string, updated int64) {
		phoneWiFi = slices.Clone(list)
		phoneUpdated = updated
	}

	// Laptop pushes its unmetered Wi-Fi list to the Hub.
	laptopList := []string{"T3-Floor-2", "afzl.me"}
	laptop.pushHubProfile(ctx, HubProfileUpdate{FreeWiFi: &laptopList, FreeWiFiUpdated: 2000})

	// Phone syncs from the Hub and receives the exact list + timestamp.
	phone.syncHubProfileGroups(ctx)
	if !slices.Equal(phoneWiFi, laptopList) || phoneUpdated != 2000 {
		t.Fatalf("phone synced free_wifi = %v @ %d, want %v @ 2000", phoneWiFi, phoneUpdated, laptopList)
	}

	// Older update (timestamp 1500 < 2000) does not clobber newer Hub state.
	stale := []string{"old-only"}
	laptop.pushHubProfile(ctx, HubProfileUpdate{FreeWiFi: &stale, FreeWiFiUpdated: 1500})
	st := hub.loadHubProfiles()
	if !slices.Equal(st.FreeWiFi, laptopList) || st.FreeWiFiUpdated != 2000 {
		t.Fatalf("stale update overwrote Hub: %+v", st)
	}

	// Newer update (timestamp 3000) replaces the Hub list and propagates on next sync.
	newer := []string{"afzl.me"}
	laptop.pushHubProfile(ctx, HubProfileUpdate{FreeWiFi: &newer, FreeWiFiUpdated: 3000})
	phone.seatHub.pmu.Lock()
	phone.seatHub.profilesSynced = time.Now().Add(-10 * time.Minute)
	phone.seatHub.pmu.Unlock()
	phone.syncHubProfileGroups(ctx)
	if !slices.Equal(phoneWiFi, newer) || phoneUpdated != 3000 {
		t.Fatalf("phone synced newer free_wifi = %v @ %d, want %v @ 3000", phoneWiFi, phoneUpdated, newer)
	}
}
