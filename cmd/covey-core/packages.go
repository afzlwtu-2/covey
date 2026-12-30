// The `packages` commands: signed offline packages from a file or a paired device, their rollback and export, and the ones SSH setup uses.
package main

import (
	"context"
	"covey/internal/addonpack"
	"covey/internal/client"
	"covey/internal/selfexe"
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
	case len(a) >= 1 && a[0] == "source":
		// source [any-server on [ADDRESS]|off]: a developer option, see addonpack.Source.
		src := packs.Source()
		switch {
		case len(a) == 1:
		case len(a) >= 3 && len(a) <= 4 && a[1] == "any-server" && a[2] == "on":
			src, err = packs.SetSource(true, strings.Join(a[3:], ""))
		case len(a) == 3 && a[1] == "any-server" && a[2] == "off":
			src, err = packs.SetSource(false, "")
		default:
			err = errors.New("packages source [any-server on [ADDRESS]|off]")
		}
		if err != nil {
			return err
		}
		return output(src)
	case len(a) == 1 && a[0] == "available":
		catalog, err := packs.Offers(context.Background())
		if err != nil {
			return err
		}
		return output(catalog)
	case len(a) == 2 && a[0] == "ensure":
		// Installs a helper such as tailnet when it is missing and prints where it is.
		if _, _, ok := addonpack.Split(addonpack.Local(a[1])); !ok {
			return errors.New("unknown package")
		}
		id := addonpack.Local(a[1])
		if err = ensurePackages(context.Background(), state, []neededPackage{{id: id}}, stderrProgress(os.Stderr, false)); err != nil {
			return err
		}
		path, err := packs.Resolve(id)
		if err != nil {
			return err
		}
		return output(map[string]string{"path": path})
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
		return errors.New("packages list|install PATH|export ID ABSOLUTE_DIR|rollback ID|remove ID|available|ensure KIND|source [any-server on [ADDRESS]|off]")
	}
	if err != nil {
		return err
	}
	return output(packageReply(entries))
}

func packageReply(entries map[string]addonpack.Entry) map[string]any {
	return map[string]any{"packages": entries, "supported": addonpack.Publisher != "", "local_sync": addonpack.Local(addonpack.KindSyncthing)}
}

// setupTargets are the kinds of computers SSH setup can put Covey on.
var setupTargets = []string{"linux-x86_64", "linux-aarch64", "android-aarch64"}

// setupPackages lists the bare Covey for each kind of computer by "target/binary": this device's
// own program for its own kind, else an installed package. The computer downloads its add-ons'
// programs itself.
func setupPackages(state string) (map[string]string, error) {
	out := map[string]string{}
	packs := packageStore(state)
	installed, err := packs.List()
	if err != nil {
		return nil, err
	}
	for _, target := range setupTargets {
		id := target + "-" + addonpack.KindCore
		if id == addonpack.Local(addonpack.KindCore) {
			self, err := selfexe.Path()
			if err != nil {
				return nil, err
			}
			out[target+"/covey-core"] = self
			continue
		}
		if addonpack.Publisher == "" || addonpack.Older(installed[id].Version, protocol.AppVersion) {
			continue // would put an earlier Covey on the computer than this app
		}
		path, err := packs.Resolve(id)
		if err == nil {
			out[target+"/covey-core"] = path
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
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
