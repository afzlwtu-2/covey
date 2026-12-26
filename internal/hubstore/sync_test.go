package hubstore

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSyncRoundTripZeroKnowledgeAndCrossDevicePIN(t *testing.T) {
	dirA := t.TempDir()
	storeA := Open(filepath.Join(dirA, "secrets"), filepath.Join(dirA, "device.key"))
	storeA.ScryptN = 1 << 12

	rec, err := storeA.Setup("1234")
	if err != nil {
		t.Fatalf("Setup A: %v", err)
	}
	if _, err := storeA.Put(Entry{Name: "covey/api-key", Kind: KindToken}, []byte("secret-value-1")); err != nil {
		t.Fatalf("Put 1: %v", err)
	}

	// Snapshot A and apply to a fresh Device B (simulating Covey server mirror in between).
	snap1, ok, err := storeA.SyncSnapshot()
	if err != nil || !ok {
		t.Fatalf("SyncSnapshot 1: ok=%v err=%v", ok, err)
	}
	idx1, idxHash1, err := storeA.ReadSyncIndex()
	if err != nil {
		t.Fatalf("ReadSyncIndex 1: %v", err)
	}
	blobs1 := map[string][]byte{}
	keep1 := map[string]bool{}
	for id := range snap1.Blobs {
		b, _, err := storeA.ReadSyncBlob(id)
		if err != nil {
			t.Fatalf("ReadSyncBlob %s: %v", id, err)
		}
		blobs1[id] = b
		keep1[id] = true
	}

	dirB := t.TempDir()
	storeB := Open(filepath.Join(dirB, "secrets"), filepath.Join(dirB, "device.key"))
	storeB.ScryptN = 1 << 12

	if err := storeB.ApplySync(snap1.Meta, idx1, idxHash1, snap1.IndexUpdatedMS, blobs1, keep1); err != nil {
		t.Fatalf("ApplySync initial to B: %v", err)
	}
	// Fresh Device B reports NeedsRecovery (never received A's PINWrap or device key).
	if st := storeB.Status(); !st.Exists || !st.NeedsRecovery {
		t.Fatalf("expected NeedsRecovery on fresh B, got %+v", st)
	}
	// One-time recovery on Device B with B's own PIN ("5678").
	if err := storeB.Recover(rec, "5678", "", time.Time{}); err != nil {
		t.Fatalf("Recover B: %v", err)
	}
	_, val, err := storeB.Value("covey/api-key")
	if err != nil || string(val) != "secret-value-1" {
		t.Fatalf("Value on B after recover: %q err=%v", val, err)
	}

	// Device A adds a second secret and deletes nothing; sync to Device B.
	if _, err := storeA.Put(Entry{Name: "gymfi/env", Kind: KindEnv}, []byte("DB_PASS=xyz")); err != nil {
		t.Fatalf("Put 2: %v", err)
	}
	snap2, _, err := storeA.SyncSnapshot()
	if err != nil {
		t.Fatalf("SyncSnapshot 2: %v", err)
	}
	idx2, idxHash2, err := storeA.ReadSyncIndex()
	if err != nil {
		t.Fatalf("ReadSyncIndex 2: %v", err)
	}
	blobs2 := map[string][]byte{}
	keep2 := map[string]bool{}
	for id := range snap2.Blobs {
		keep2[id] = true
		if _, had := snap1.Blobs[id]; !had {
			b, _, err := storeA.ReadSyncBlob(id)
			if err != nil {
				t.Fatalf("ReadSyncBlob new %s: %v", id, err)
			}
			blobs2[id] = b
		}
	}
	if err := storeB.ApplySync(snap2.Meta, idx2, idxHash2, snap2.IndexUpdatedMS, blobs2, keep2); err != nil {
		t.Fatalf("ApplySync update to B: %v", err)
	}

	// Lock B and unlock with B's OWN PIN ("5678") — proves ApplySync preserved B's PINWrap & IndexDev!
	storeB.Lock()
	if st := storeB.Status(); st.NeedsRecovery || st.Count != 2 {
		t.Fatalf("expected Count=2 and !NeedsRecovery on B, got %+v", st)
	}
	if err := storeB.Unlock("5678", "", time.Time{}); err != nil {
		t.Fatalf("Unlock B with own PIN: %v", err)
	}
	_, val2, err := storeB.Value("gymfi/env")
	if err != nil || string(val2) != "DB_PASS=xyz" {
		t.Fatalf("Value 2 on B: %q err=%v", val2, err)
	}

	// Different non-empty store refuses overwrite with ErrSyncConflict.
	dirC := t.TempDir()
	storeC := Open(filepath.Join(dirC, "secrets"), filepath.Join(dirC, "device.key"))
	storeC.ScryptN = 1 << 12
	if _, err := storeC.Setup("9999"); err != nil {
		t.Fatalf("Setup C: %v", err)
	}
	if _, err := storeC.Put(Entry{Name: "other/key", Kind: KindToken}, []byte("keep-me")); err != nil {
		t.Fatalf("Put C: %v", err)
	}
	if err := storeC.ApplySync(snap2.Meta, idx2, idxHash2, snap2.IndexUpdatedMS, blobs2, keep2); err != ErrSyncConflict {
		t.Fatalf("expected ErrSyncConflict on different non-empty store, got %v", err)
	}
}
