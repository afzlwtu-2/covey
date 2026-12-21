package chime

import (
	"bytes"
	"encoding/binary"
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

// Check the actual PCM samples silently, including the overlap between bell strikes.
func TestNotificationPeak(t *testing.T) {
	pcm := WAV()[44:]
	peak := 0
	for len(pcm) >= 2 {
		s := int(int16(binary.LittleEndian.Uint16(pcm)))
		peak = max(peak, s, -s)
		pcm = pcm[2:]
	}
	if peak == 0 || peak > 32767/5 {
		t.Fatalf("notification peak %d, want audible samples below 20%% of full scale", peak)
	}
}
