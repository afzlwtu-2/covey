package chime

import (
	"bytes"
	"os"
	"testing"
)

// The Android alert channel plays the same chime as Linux desktops.
func TestAndroidCopyMatches(t *testing.T) {
	got, err := os.ReadFile("../../app/android/app/src/main/res/raw/covey_chime.wav")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, WAV()) {
		t.Fatal("res/raw/covey_chime.wav is stale: regenerate it with `go run ./internal/chime/gen`")
	}
}

func TestWAVHeader(t *testing.T) {
	w := WAV()
	if string(w[:4]) != "RIFF" || string(w[8:12]) != "WAVE" || len(w) < 40000 || len(w) > 80000 {
		t.Fatalf("wav: %d bytes, %q", len(w), w[:12])
	}
}
