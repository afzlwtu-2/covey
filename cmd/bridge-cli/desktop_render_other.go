//go:build !linux || android

package main

import "errors"

func newFrameRenderer(string) (frameRenderer, error) {
	return nil, errors.New("in-process rendering is only available on Linux desktops")
}
