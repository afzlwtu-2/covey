// Tests the update-check stamps that keep CLIs (Antigravity) from updating themselves.
package toolupdate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHoldStampsRenewOnlyKnownToolFolders(t *testing.T) {
	home := t.TempDir()
	stamp := filepath.Join(home, ".gemini/antigravity-cli/last_check.timestamp")
	// No agy folder: nothing is created.
	if got := holdStamps(home, ""); len(got) != 0 {
		t.Fatalf("stamped without the tool's folder: %+v", got)
	}
	if err := os.MkdirAll(filepath.Dir(stamp), 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.WriteFile(stamp, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(stamp, old, old); err != nil {
		t.Fatal(err)
	}
	// Another program's start leaves agy's stamp alone.
	holdStamps(home, "claude")
	if st, _ := os.Stat(stamp); st.ModTime().After(old.Add(time.Second)) {
		t.Fatal("claude's start renewed agy's stamp")
	}
	got := holdStamps(home, "agy")
	if len(got) != 1 || !got[0].Done {
		t.Fatalf("holds %+v", got)
	}
	st, _ := os.Stat(stamp)
	// Dated now, never in the future (agy treats a future stamp as invalid and checks).
	if age := time.Since(st.ModTime()); age < 0 || age > time.Minute {
		t.Fatalf("stamp age %v", age)
	}
	// A future stamp is pulled back to now.
	future := time.Now().Add(24 * time.Hour)
	_ = os.Chtimes(stamp, future, future)
	holdStamps(home, "")
	if st, _ := os.Stat(stamp); st.ModTime().After(time.Now()) {
		t.Fatal("a future stamp was kept")
	}
}

func TestHoldStampsBeforeRespectsTheHoldSwitch(t *testing.T) {
	state, home := t.TempDir(), t.TempDir()
	stamp := filepath.Join(home, ".gemini/antigravity-cli/last_check.timestamp")
	_ = os.MkdirAll(filepath.Dir(stamp), 0o755)
	m := &Manager{State: state}
	off := false
	set := m.Settings()
	set.Hold = &off
	if err := m.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	HoldStampsBefore(state, home, "/usr/bin/agy")
	if _, err := os.Stat(stamp); err == nil {
		t.Fatal("stamped although the owner lets the CLIs update themselves")
	}
	on := true
	set.Hold = &on
	_ = m.SaveSettings(set)
	HoldStampsBefore(state, home, "/usr/bin/agy")
	if _, err := os.Stat(stamp); err != nil {
		t.Fatal("not stamped before agy started")
	}
}

func TestSelfUpdateIsNoticedAndAlertsOnMeteredData(t *testing.T) {
	reg := fakeRegistry(map[string]string{"agy": "2.0.0"})
	defer reg.Close()
	d := newDevice(t, reg, false)
	agy := filepath.Join(d.home, ".local/bin/agy")
	script(t, agy, "1.5.0")
	ctx := context.Background()
	d.m.Check(ctx)
	d.m.watchSelfUpdates(ctx) // baseline: nothing to report
	if st := d.m.Status(); len(st.Events) != 0 {
		t.Fatalf("events without a change: %+v", st.Events)
	}
	// agy replaces itself (as 1.5 did during a limits reading).
	time.Sleep(10 * time.Millisecond)
	script(t, agy, "2.0.0")
	d.m.watchSelfUpdates(ctx)
	st := d.m.Status()
	if len(st.Events) != 1 {
		t.Fatalf("events: %+v", st.Events)
	}
	e := st.Events[0]
	if e.Kind != "self_updated" || !e.Alert || !e.Metered || !strings.Contains(e.Text, "1.5.0 → 2.0.0") {
		t.Fatalf("event: %+v", e)
	}
	if tool(st, "agy").Installed != "2.0.0" {
		t.Fatal("the new version was not read")
	}
	// Seen: the alert stays in the list, older than SeenAt.
	d.m.SeeEvents()
	if st := d.m.Status(); st.SeenAt < e.At {
		t.Fatalf("seen at %d, event at %d", st.SeenAt, e.At)
	}
	// Covey's own update is not a self-update.
	d.m.Network = func() Network { return Network{Online: true} }
	if err := d.m.Update(ctx, "agy"); err != nil {
		t.Logf("update: %v", err)
	}
	d.m.watchSelfUpdates(ctx)
	for _, e := range d.m.Status().Events[1:] {
		if e.Kind == "self_updated" {
			t.Fatalf("Covey's own update reported as a self-update: %+v", e)
		}
	}
}
