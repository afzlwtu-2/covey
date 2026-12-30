// Sends a preset and its packages to a computer that was just set up over SSH and has the new Covey apply it there.
package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
)

func applyPreset(ctx context.Context, cl *ssh.Client, req Request, target, remoteState, cli string, wrap func(string) string,
	runUser func(string, string) (string, string, error), res *Result) error {
	dir, err := os.MkdirTemp("", "covey-preset-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	preset, files, notes, err := req.PreparePreset(ctx, target, dir)
	for _, n := range notes {
		res.Steps = append(res.Steps, "Add-ons: "+n)
	}
	if err != nil || len(preset) == 0 {
		return err
	}
	remote := remoteState + "/preset-packages"
	if _, details, err := runUser("rm -rf -- "+shellQuote(remote)+" && mkdir -p -m 700 -- "+shellQuote(remote), ""); err != nil {
		return fmt.Errorf("prepare for the add-ons: %w (%s)", err, details)
	}
	defer runUser("rm -rf -- "+shellQuote(remote), "")
	for _, f := range files {
		if err := streamUploadSSH(cl, f, remote+"/"+filepath.Base(f), wrap); err != nil {
			return err
		}
	}
	// The preset may hold secrets: on standard input nobody else on the computer sees them.
	out, details, err := runUser(cli+"preset apply --packages "+shellQuote(remote)+" -", string(preset))
	if err != nil {
		return fmt.Errorf("set up the add-ons: %s", strings.TrimSpace(firstNonEmpty(details, err.Error())))
	}
	var said struct {
		Addons     []string `json:"addons"`
		Plugins    []string `json:"plugins"`
		Configured []string `json:"configured"`
		Errors     []string `json:"errors"`
	}
	if err = json.Unmarshal([]byte(out), &said); err != nil {
		return fmt.Errorf("the new Covey gave no valid answer about its add-ons")
	}
	res.Preset = json.RawMessage(out)
	res.Steps = append(res.Steps, fmt.Sprintf("Turned on %d add-ons and %d plugins, %d with their settings", len(said.Addons), len(said.Plugins), len(said.Configured)))
	if len(said.Errors) > 0 {
		return fmt.Errorf("%s", strings.Join(said.Errors, "; "))
	}
	return nil
}
