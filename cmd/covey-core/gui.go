// The desktop app: finding it (beside Covey, in the app folder, or installed with `covey install gui`) and opening it.
package main

import (
	"covey/internal/addonpack"
	"covey/internal/selfexe"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// guiPath finds the app's executable and says whether it is the installed package.
func guiPath(state string) (path string, packaged bool, err error) {
	var candidates []string
	if self, err := selfexe.Path(); err == nil {
		if real, err := filepath.EvalSymlinks(self); err == nil {
			self = real
		}
		candidates = append(candidates, filepath.Join(filepath.Dir(self), "covey"))
	}
	inState := filepath.Join(state, "app", "covey")
	candidates = append(candidates, inState)
	for _, p := range candidates {
		// The app's folder also has its data; ~/.local/bin/covey is Covey's own command.
		if st, err := os.Stat(p); err != nil || !st.Mode().IsRegular() || st.Mode()&0o111 == 0 {
			continue
		}
		if st, err := os.Stat(filepath.Join(filepath.Dir(p), "data")); err == nil && st.IsDir() || p == inState {
			return p, false, nil
		}
	}
	path, err = packageStore(state).Resolve(addonpack.Local(addonpack.KindGUI))
	if errors.Is(err, os.ErrNotExist) {
		err = errors.New("the Covey app is not installed: run covey install gui")
	}
	return path, true, err
}

// isPackagedGUI reports whether app belongs to the installed package, whose folder changes with
// each version: launchers start it through Covey.
func isPackagedGUI(state, app string) bool {
	return strings.HasPrefix(app, filepath.Join(state, "addons-v1")+string(filepath.Separator))
}

// guiCommand opens the app in place of this process: gui [ARGUMENTS…]
func guiCommand(state string, args []string) error {
	path, _, err := guiPath(state)
	if err != nil {
		return err
	}
	return syscall.Exec(path, append([]string{path}, args...), selfexe.Environ(os.Environ()))
}

// followGUI adds the app's launcher after its package was installed, or takes it away again.
func followGUI(state string, on bool) error {
	if on {
		path, _, err := guiPath(state)
		if err != nil {
			return err
		}
		return linuxIntegrateCommand(state, []string{"--app", path, "--quiet"})
	}
	return removeLauncher(state)
}
