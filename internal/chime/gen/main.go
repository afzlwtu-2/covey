// Command gen writes Covey's alert chime into the Android app's raw resources (run from the repository root).
package main

import (
	"os"

	"covey/internal/chime"
)

func main() {
	if err := os.WriteFile("app/android/app/src/main/res/raw/covey_chime.wav", chime.WAV(), 0o644); err != nil {
		panic(err)
	}
}
