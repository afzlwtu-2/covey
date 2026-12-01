//go:build linux && !android

package main

import (
	"devicebridge/internal/remotedesk"
	"errors"
	"strings"
)

func newFrameRenderer(spec string) (frameRenderer, error) {
	path, ok := strings.CutPrefix(spec, "shm:")
	if !ok || path == "" {
		return nil, errors.New("--render must be shm:PATH")
	}
	return remotedesk.NewShmRenderer(path)
}
