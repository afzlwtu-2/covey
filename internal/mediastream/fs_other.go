//go:build !linux

// Portable fallbacks for hole punching and no-replace moves outside Linux and Android.
package mediastream

import (
	"errors"
	"os"
)

func punchHole(*os.File, int64, int64) {}

func moveNoReplace(src, dst string) error {
	if err := os.Link(src, dst); err != nil {
		if errors.Is(err, os.ErrExist) {
			return os.ErrExist
		}
		return errCrossDevice
	}
	return os.Remove(src)
}

func lockDir(string) (func(), error) { return func() {}, nil }

// removeIfUnlocked keeps other servers' directories when locks are unavailable.
func removeIfUnlocked(string) {}
