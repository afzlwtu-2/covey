// Tests the Developer Mode switch and that requests stay local while it is off.
package devmode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSwitchAndHandle(t *testing.T) {
	state := t.TempDir()
	ctx := context.Background()
	if Enabled(state) {
		t.Fatal("on by default")
	}
	if _, err := Handle(ctx, state, Request{"op": "tree"}); !errors.Is(err, ErrOff) {
		t.Fatalf("off: %v", err)
	}
	raw, err := Handle(ctx, state, Request{"op": "status"})
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	_ = json.Unmarshal(raw, &st)
	if st["enabled"] != false {
		t.Fatal(st)
	}
	f, err := Set(state, true)
	if err != nil || !f.Enabled || f.Since == 0 {
		t.Fatal(f, err)
	}
	if info, _ := os.Stat(filepath.Join(state, FlagFile)); info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode())
	}
	again, _ := Set(state, true)
	if again.Since != f.Since {
		t.Fatal("turning it on again must keep the start time")
	}
	if _, err := Handle(ctx, state, Request{"op": "tree"}); !errors.Is(err, ErrAppNotRunning) {
		t.Fatalf("no app: %v", err)
	}
	if _, err := Handle(ctx, state, Request{}); err == nil {
		t.Fatal("empty op accepted")
	}
	if _, err := Set(state, false); err != nil || Enabled(state) {
		t.Fatal("not switched off")
	}
}
