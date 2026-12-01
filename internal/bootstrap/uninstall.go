package bootstrap

import (
	"context"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
)

//go:embed uninstall_linux.sh
var uninstallLinux string

type UninstallRequest struct {
	Host            string         `json:"host"`
	Port            int            `json:"port"`
	User            string         `json:"user"`
	Password        string         `json:"password,omitempty"`
	PrivateKeyPEM   string         `json:"private_key_pem,omitempty"`
	KeyPassphrase   string         `json:"key_passphrase,omitempty"`
	ExpectedHostKey string         `json:"expected_host_key"`
	ServiceUser     string         `json:"service_user,omitempty"`
	SudoPassword    string         `json:"sudo_password,omitempty"`
	Transport       string         `json:"transport,omitempty"`
	RemoteApproved  bool           `json:"remote_approved,omitempty"`
	Tailnet         TailnetOptions `json:"-"`
}

// Uninstall removes the standard Linux SSH bootstrap installation on an
// authenticated host after verifying its locally stored Covey identity.
func Uninstall(ctx context.Context, peerID string, req UninstallRequest) error {
	if _, err := hex.DecodeString(peerID); len(peerID) != 64 || err != nil {
		return errors.New("invalid paired device ID")
	}
	_, err := uninstallAgent(ctx, peerID, req)
	return err
}

// UninstallSSHHost authorizes removal through a saved, pinned SSH account.
// The caller can reconcile any local pairing using the observed remote ID.
func UninstallSSHHost(ctx context.Context, req UninstallRequest) (string, error) {
	return uninstallAgent(ctx, "", req)
}

func uninstallAgent(ctx context.Context, peerID string, req UninstallRequest) (string, error) {
	cl, _, _, _, err := dialSSHParams(ctx, req.Tailnet, req.Host, req.Port, req.User, req.Password, req.PrivateKeyPEM, req.KeyPassphrase, req.ExpectedHostKey)
	if err != nil {
		return "", err
	}
	defer cl.Close()
	stop := context.AfterFunc(ctx, func() { _ = cl.Close() })
	defer stop()

	const inspect = `set -eu
if [ "$(uname -s)" != Linux ] || [ "$(uname -o 2>/dev/null || true)" = Android ] ||
   [ -e /system/bin/getprop ]; then
    echo 'Agent uninstall is only supported on Linux laptops.' >&2
    exit 1
fi
cd -P -- "$HOME"
printf '%s\n' "$PWD" "$(id -un)"
state="$PWD/.local/share/devicebridge"
if [ ! -L "$state" ] && [ ! -e "$state" ]; then
    echo absent
    exit
fi
cli="$state/bin/covey-core"
[ -e "$cli" ] || cli="$state/bin/bridge-cli" # installed before the Covey rename
if [ ! -f "$state/state.db" ] || [ "$(realpath -e -- "$state")" != "$state" ] ||
   [ "$(realpath -e -- "$cli")" != "$cli" ]; then
    echo 'The Covey installation is outside its managed directory.' >&2
    exit 1
fi
"$cli" --state "$state" identity
`
	command := "bash -s"
	if req.User == "root" {
		if !validServiceAccount(req.ServiceUser) {
			return "", errors.New("an unprivileged service account is required for root SSH maintenance")
		}
		command = commandAsSSHAccount(req.ServiceUser, command)
	}
	raw, stderr, err := runSSH(cl, command, inspect)
	if err != nil {
		return "", fmt.Errorf("verify laptop installation: %w (%s)", err, stderr)
	}
	parts := strings.SplitN(raw, "\n", 3)
	if len(parts) != 3 || !path.IsAbs(parts[0]) || path.Clean(parts[0]) != parts[0] || parts[0] == "/" || parts[1] == "" {
		return "", errors.New("could not identify the laptop's installation directory")
	}
	present := parts[2] != "absent"
	var installedID string
	if present {
		var identity struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(parts[2]), &identity); err != nil {
			return "", errors.New("could not read the installed Covey identity")
		}
		if _, err := hex.DecodeString(identity.ID); err != nil || len(identity.ID) != 64 {
			return "", errors.New("invalid installed Covey identity")
		}
		if peerID != "" && identity.ID != peerID {
			return "", errors.New("the laptop's Covey identity does not match this pairing")
		}
		installedID = identity.ID
	}
	script := "set -- " + shellQuote(parts[0]) + " " + shellQuote(parts[1]) + " "
	if present {
		script += "present\n"
	} else {
		script += "absent\n"
	}
	script += uninstallLinux
	if _, stderr, err := runRemoteRoot(cl, req.User, req.SudoPassword, script); err != nil {
		return "", fmt.Errorf("uninstall Covey (root or sudo required): %w (%s)", err, stderr)
	}
	return installedID, nil
}
