// Tests for `covey-core app-cache`: put merges and removes keys, and the file stays private.
package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestAppCachePutMergesAndRemoves(t *testing.T) {
	state := t.TempDir()
	if err := appCacheCommand(state, []string{"put", "-"}, strings.NewReader(`{"peers":[1],"identity":{"name":"x"}}`)); err != nil {
		t.Fatal(err)
	}
	if err := appCacheCommand(state, []string{"put", "-"}, strings.NewReader(`{"peers":null,"status":{"ok":true}}`)); err != nil {
		t.Fatal(err)
	}
	all := readAppCache(state)
	if _, ok := all["peers"]; ok || len(all) != 2 || string(all["identity"].Value) != `{"name":"x"}` || all["status"].At == 0 {
		b, _ := json.Marshal(all)
		t.Fatalf("cache = %s", b)
	}
	if fi, err := os.Stat(appCachePath(state)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v", fi.Mode(), err)
	}
	if err := appCacheCommand(state, []string{"put", "-"}, strings.NewReader(`[1]`)); err == nil {
		t.Fatal("a non-object must be refused")
	}
}
