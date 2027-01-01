//go:build !linux

// Devices other than Linux and Android have no CPU share to set.

package cpushare

import "errors"

func supported() bool { return false }

func apply(string, []int, bool) error { return errors.New("not available on this device") }
