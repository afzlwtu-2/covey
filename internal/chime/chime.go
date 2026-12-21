// Package chime synthesizes Covey's alert chime (two soft bell notes, under a second) as a 16-bit mono WAV, played on Linux desktops when an agent needs the owner and shipped as the Android alert channel's sound (app/android/app/src/main/res/raw/covey_chime.wav).
package chime

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
)

const rate = 32000

// Keep the shared notification sound about 12 dB below its original level.
// Android and Linux apply the owner's volume and mute settings at playback.
const notificationGain = 0.225

// notes are the chime's two bell strikes: start (seconds), pitch (Hz) and loudness.
var notes = []struct{ at, hz, gain float64 }{
	{0, 1318.51, 0.55},   // E6
	{0.14, 1760.0, 0.45}, // A6
}

// WAV returns the chime. It is deterministic, so the Android copy can be checked against it.
func WAV() []byte {
	const length = 0.9
	n := int(length * rate)
	samples := make([]float64, n)
	for _, nt := range notes {
		start := int(nt.at * rate)
		for i := start; i < n; i++ {
			t := float64(i-start) / rate
			// A soft attack, a bell's decay and two quiet overtones.
			env := (1 - math.Exp(-t*400)) * math.Exp(-t*5.5)
			v := math.Sin(2*math.Pi*nt.hz*t) + 0.28*math.Sin(2*math.Pi*nt.hz*2.01*t)*math.Exp(-t*4) + 0.12*math.Sin(2*math.Pi*nt.hz*3.02*t)*math.Exp(-t*9)
			samples[i] += nt.gain * env * v
		}
	}
	var b bytes.Buffer
	data := n * 2
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+data))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate * 2), uint16(2), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(data))
	for i, s := range samples {
		// Fade the last 30 ms so the end does not click.
		if left := n - i; left < rate*3/100 {
			s *= float64(left) / (rate * 3 / 100)
		}
		v := int16(math.Max(-1, math.Min(1, s*notificationGain)) * 32767)
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	return b.Bytes()
}

// File writes the chime to dir/covey-chime.wav once and returns its path.
func File(dir string) (string, error) {
	path := filepath.Join(dir, "covey-chime.wav")
	want := WAV()
	if got, err := os.ReadFile(path); err == nil && bytes.Equal(got, want) {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, want, 0o600); err != nil {
		return "", err
	}
	return path, os.Rename(tmp, path)
}
