// The `packages` commands: signed offline packages from a file or a paired device, their rollback and export, and the ones SSH setup uses.
package main

import (
	"context"
	"covey/internal/addonpack"
	"covey/internal/client"
	"covey/protocol"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func packageStore(state string) addonpack.Store {
	return addonpack.Store{State: state, Publisher: addonpack.Publisher}
}

func packagesCommand(state string, a []string) error {
	packs := packageStore(state)
	var entries map[string]addonpack.Entry
	var err error
	switch {
	case len(a) == 1 && a[0] == "list":
		entries, err = packs.List()
	case len(a) == 3 && a[0] == "export" && filepath.IsAbs(a[2]):
		path, err := packs.Export(a[1], a[2])
		if err != nil {
			return err
		}
		return output(map[string]string{"path": path})
	case len(a) == 2 && a[0] != "list":
		entries, err = packs.Change(a[0], a[1])
	default:
		return errors.New("packages list|install PATH|export ID ABSOLUTE_DIR|rollback ID|remove ID")
	}
	if err != nil {
		return err
	}
	return output(packageReply(entries))
}

func packageReply(entries map[string]addonpack.Entry) map[string]any {
	return map[string]any{"packages": entries, "supported": addonpack.Publisher != "", "local_sync": addonpack.Local("sync")}
}

// setupPackages lists installed packages for SSH setup by "target/binary".
func setupPackages(state string) (map[string]string, error) {
	out := map[string]string{}
	if addonpack.Publisher == "" {
		return out, nil
	}
	packs := packageStore(state)
	installed, err := packs.List()
	if err != nil {
		return nil, err
	}
	for _, target := range []string{"linux-x86_64", "linux-aarch64"} {
		for _, kind := range []string{"core", "sync"} {
			id := target + "-" + kind
			if kind == "core" && addonpack.Older(installed[id].Version, protocol.AppVersion) {
				continue // would put an earlier Covey on the computer than this app
			}
			path, err := packs.Resolve(id)
			if err == nil {
				out[target+"/covey-"+kind] = path
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
	}
	return out, nil
}

// peerPackages lists a paired device's packages, or installs one of them here after checking
// its signature against this build's publisher, exactly like a file.
func peerPackages(ctx context.Context, cl *client.Client, state string, a []string) error {
	if a[0] == "packages-offered" {
		var offered protocol.AddonPackages
		if err := cl.JSON(ctx, protocol.AddonPackagesPath, nil, &offered); err != nil {
			return err
		}
		return output(offered)
	}
	if len(a) != 3 || a[2] == "" || strings.ContainsAny(a[2], "/\\?") {
		return errors.New("packages-pull PEER ID")
	}
	res, err := cl.OpenAddonPackage(ctx, a[2])
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.ContentLength <= 0 || res.ContentLength > addonpack.MaxPacked {
		return errors.New("the device sent no usable package")
	}
	out, err := os.CreateTemp(state, ".package-*"+addonpack.Extension)
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	n, err := io.Copy(out, io.LimitReader(res.Body, res.ContentLength+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n != res.ContentLength {
		return errors.New("the package download was incomplete")
	}
	entries, err := packageStore(state).Change("install", out.Name())
	if err != nil {
		return err
	}
	return output(packageReply(entries))
}
