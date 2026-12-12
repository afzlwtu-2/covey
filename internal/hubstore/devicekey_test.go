// Tests for the device key the Android app hands over from the Keystore.
package hubstore

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHeldKeyOpensStoreMadeWithKeyFile(t *testing.T) {
	s, root := newStore(t)
	if _, err := s.Setup("246810"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(Entry{Name: "a/token", Kind: KindToken}, []byte("v")); err != nil {
		t.Fatal(err)
	}
	file, _ := os.ReadFile(filepath.Join(root, "state", "hub-device.key"))

	// Same store, key now held by the app (the file went into the Keystore).
	asked := 0
	h := NewHeldKey(func() { asked++ })
	h.Wait = 50 * time.Millisecond
	s2 := Open(s.Dir(), filepath.Join(root, "state", "gone.key"))
	s2.ScryptN = s.ScryptN
	s2.KeySource = h.Source
	if st := s2.Status(); !st.KeyPending || st.NeedsRecovery || asked != 1 {
		t.Fatalf("before the key: %+v asked %d", st, asked)
	}
	if err := s2.Unlock("246810", "", time.Time{}); !errors.Is(err, ErrKeyPending) {
		t.Fatalf("unlock before the key: %v", err)
	}
	// The app answers while a read waits.
	h.Wait = 2 * time.Second
	go func() { time.Sleep(30 * time.Millisecond); _ = h.Set(file) }()
	if err := s2.Unlock("246810", "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	_, v, err := s2.Value("a/token")
	if err != nil || !bytes.Equal(v, []byte("v")) {
		t.Fatalf("value %q %v", v, err)
	}
	if st := s2.Status(); st.KeyPending || st.Count != 1 {
		t.Fatalf("after: %+v", st)
	}
	// A key the Keystore could not open reads as a lost device key.
	h2 := NewHeldKey(nil)
	h2.Fail("KeyPermanentlyInvalidatedException")
	s3 := Open(s.Dir(), "")
	s3.KeySource = h2.Source
	if st := s3.Status(); !st.NeedsRecovery {
		t.Fatalf("failed key: %+v", st)
	}
	if h2.Set(make([]byte, 5)) == nil {
		t.Fatal("short key accepted")
	}
}
