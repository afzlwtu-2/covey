//go:build !slim || vaults

// Commands of the Vaults add-on.
package main

import (
	"covey/internal/auth"
	"covey/internal/storage"
)

func init() {
	builtIn["vaults"] = true
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return vaultCommand(*g.state, a)
	}, "vault")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return mediaServeCommand(*g.state)
	}, "media-serve")
}
