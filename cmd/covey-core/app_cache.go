// `covey-core app-cache`: what the app last showed (identity, devices and their routes, status), kept by the agent in STATE/cache/app-cache.json so a freshly started app shows it at once and refreshes it behind.
package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"covey/internal/alerts"
)

const appCacheUsage = "app-cache [put -]   read what the app last showed; put merges a JSON object of keys from stdin (null removes one)"

// appCacheMax bounds the whole cache; a put that would pass it is refused.
const appCacheMax = 4 << 20

var appCacheMu sync.Mutex

func appCachePath(state string) string { return filepath.Join(state, "cache", "app-cache.json") }

type appCacheEntry struct {
	At    int64           `json:"at"`
	Value json.RawMessage `json:"value"`
}

func readAppCache(state string) map[string]appCacheEntry {
	out := map[string]appCacheEntry{}
	if raw, err := os.ReadFile(appCachePath(state)); err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func appCacheCommand(state string, a []string, stdin io.Reader) error {
	switch {
	case len(a) == 0:
		appCacheMu.Lock()
		defer appCacheMu.Unlock()
		return output(readAppCache(state))
	case len(a) == 2 && a[0] == "put" && a[1] == "-":
		var update map[string]json.RawMessage
		if err := json.NewDecoder(io.LimitReader(stdin, appCacheMax)).Decode(&update); err != nil {
			return errors.New("app-cache put: a JSON object is required on stdin")
		}
		appCacheMu.Lock()
		defer appCacheMu.Unlock()
		all := readAppCache(state)
		now := time.Now().UnixMilli()
		for k, v := range update {
			if k == "" || len(k) > 64 {
				return errors.New("app-cache put: keys are 1 to 64 characters")
			}
			if string(v) == "null" {
				delete(all, k)
				continue
			}
			all[k] = appCacheEntry{At: now, Value: v}
		}
		b, err := json.Marshal(all)
		if err != nil {
			return err
		}
		if len(b) > appCacheMax {
			return errors.New("app-cache put: the cache would pass 4 MiB")
		}
		if err := os.MkdirAll(filepath.Dir(appCachePath(state)), 0o700); err != nil {
			return err
		}
		if err := alerts.WritePrivate(appCachePath(state), b); err != nil {
			return err
		}
		return output(map[string]any{"saved": len(update)})
	default:
		return errors.New(appCacheUsage)
	}
}
