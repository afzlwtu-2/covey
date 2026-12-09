//go:build !android

package platform

import "errors"

func BindNetwork() error          { return nil }
func BindSocket(fd uintptr) error { return nil }
func RebindNetwork(string) error  { return nil }

func BindSocketToNetwork(uintptr, string) error {
	return errors.New("Android network binding is unavailable")
}
