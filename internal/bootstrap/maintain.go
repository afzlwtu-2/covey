// Maintain upgrades a paired Linux device's agent, installs its desktop app or switches it to ghost mode (agent only) over the Covey Agent SSH stream, with no saved SSH login.
package bootstrap

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/cespare/xxhash/v2"
	"golang.org/x/crypto/ssh"
)

// MaintainRequest says what to change on a paired Linux device. The stream it runs over is
// Covey's Agent SSH (direct or relay), so it needs the device's "Terminal and commands" grant,
// which already allows the same commands; nothing here gives the caller more than that.
type MaintainRequest struct {
	// Core replaces covey-core with this device's bundled build and restarts the agent.
	Core bool `json:"core,omitempty"`
	// App installs or updates the desktop app; Tray also starts its panel icon at login.
	App  bool `json:"app,omitempty"`
	Tray bool `json:"tray,omitempty"`
	// Ghost leaves only the agent: the desktop app, its launcher, the covey command wrapper and
	// the panel autostart are removed. The agent service and its state stay.
	Ghost bool `json:"ghost,omitempty"`
	// Access replaces what this device may use on the target (see storage.AccessResources).
	Access         []string `json:"access,omitempty"`
	LocalArtifacts string   `json:"local_artifacts,omitempty"`
	// AppBundleDir is this computer's installed Linux app, packed for App when no release
	// tarball is among LocalArtifacts.
	AppBundleDir string `json:"app_bundle_dir,omitempty"`
	// Packages maps "PLATFORM/BINARY" to a build on this device, like Request.Packages.
	Packages map[string]string `json:"-"`
	// Me is this device's ID, for Access.
	Me string `json:"-"`
}

// MaintainResult reports what changed.
type MaintainResult struct {
	Hostname     string   `json:"hostname,omitempty"`
	Platform     string   `json:"platform,omitempty"`
	CoreXXH64    string   `json:"core_xxh64,omitempty"`
	Restarting   bool     `json:"restarting,omitempty"`
	AppInstalled bool     `json:"app_installed,omitempty"`
	TrayEnabled  bool     `json:"tray_enabled,omitempty"`
	AppError     string   `json:"app_error,omitempty"`
	Ghost        bool     `json:"ghost,omitempty"`
	AccessSet    bool     `json:"access_set,omitempty"`
	Steps        []string `json:"steps"`
}

// maintainProbe reads the managed installation. The agent's exec runs the user's login shell
// (perhaps fish), so every script goes to bash on stdin.
const maintainProbe = `set -e
state="$HOME/.local/share/covey"
echo "HOME=$HOME"
echo "HOST=$(hostname 2>/dev/null || cat /etc/hostname 2>/dev/null || true)"
echo "PLATFORM=$(uname -s 2>/dev/null)/$(uname -m 2>/dev/null)"
[ ! -x "$state/bin/covey-core" ] || echo "CLI=1"
unit="$HOME/.config/systemd/user/covey-agent.service"
if [ -f "$unit" ] && grep -q "^ExecStart=$state/bin/covey-core agent " "$unit"; then echo "MANAGED=1"; fi
[ ! -x "$state/app/covey" ] || echo "APP=1"
`

// restartAgentLater restarts the agent outside its own cgroup: the session running this
// command belongs to the agent, so restarting it in place would end the session first.
const restartAgentLater = `set -e
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
if command -v systemd-run >/dev/null 2>&1 &&
   systemd-run --user --quiet --collect --on-active=2 systemctl --user restart covey-agent.service; then
  echo scheduled
else
  setsid sh -c 'sleep 2; systemctl --user restart covey-agent.service' </dev/null >/dev/null 2>&1 &
  echo detached
fi
`

// ghostScript removes what only the desktop app needs.
const ghostScript = `set -e
state="$HOME/.local/share/covey"
cli="$state/bin/covey-core"
"$cli" --state "$state" tray autostart off >/dev/null 2>&1 || true
"$cli" --state "$state" tray quit >/dev/null 2>&1 || true
data="${XDG_DATA_HOME:-$HOME/.local/share}"
rm -f -- "$data/applications/covey.desktop" "$data/icons/hicolor/192x192/apps/covey.png"
command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database "$data/applications" >/dev/null 2>&1 || true
wrapper="$HOME/.local/bin/covey"
if [ -f "$wrapper" ] && grep -q '# covey-cli-wrapper (managed by Covey)' "$wrapper"; then rm -f -- "$wrapper"; fi
[ ! -d "$state/app" ] || rm -rf --one-file-system -- "$state/app"
echo ghost
`

// Maintain runs req over an authenticated Agent SSH stream to a paired device.
func Maintain(ctx context.Context, conn net.Conn, req MaintainRequest) (MaintainResult, error) {
	res := MaintainResult{Steps: []string{}}
	if !req.Core && !req.App && !req.Ghost && len(req.Access) == 0 {
		return res, errors.New("nothing to do: choose core, app, ghost or access")
	}
	if req.App && req.Ghost {
		return res, errors.New("ghost mode removes the desktop app; choose one")
	}
	if len(req.Access) > 0 && req.Me == "" {
		return res, errors.New("this device's identity is required to set access")
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	// The stream is mutual TLS pinned to the paired device, so its SSH host key adds nothing.
	sc, chans, reqs, err := ssh.NewClientConn(conn, "covey-agent", &ssh.ClientConfig{
		User:            "covey",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         20 * time.Second,
	})
	if err != nil {
		return res, fmt.Errorf("Agent SSH handshake: %w", err)
	}
	cl := ssh.NewClient(sc, chans, reqs)
	defer cl.Close()
	run := func(script string) (string, string, error) { return runSSH(cl, "bash -s", script) }

	out, details, err := run(maintainProbe)
	if err != nil {
		return res, fmt.Errorf("read the device: %w (%s)", err, details)
	}
	var home string
	var hasCLI, managed bool
	for _, line := range strings.Split(out, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "HOME":
			home = value
		case "HOST":
			res.Hostname = value
		case "PLATFORM":
			res.Platform = value
		case "CLI":
			hasCLI = true
		case "MANAGED":
			managed = true
		}
	}
	platKey := maintainPlatformKey(res.Platform)
	if home == "" || !strings.HasPrefix(platKey, "linux-") {
		return res, fmt.Errorf("only Linux devices can be maintained over Covey (this one reports %q)", res.Platform)
	}
	state := home + "/.local/share/covey"
	cli := state + "/bin/covey-core"
	if !hasCLI {
		return res, errors.New("this device has no Covey agent in ~/.local/share/covey; install it over SSH first")
	}
	artifact := func(name string) string {
		if path := req.Packages[platKey+"/"+name]; path != "" {
			return path
		}
		return localArtifact(req.LocalArtifacts, platKey, name)
	}

	if len(req.Access) > 0 {
		script := fmt.Sprintf("%s --state %s access %s set %s\n", shellQuote(cli), shellQuote(state), shellQuote(req.Me), shellQuote(strings.Join(req.Access, ",")))
		if _, details, err := run(script); err != nil {
			return res, fmt.Errorf("set access: %w (%s)", err, details)
		}
		res.AccessSet = true
		res.Steps = append(res.Steps, "Gave this device full access")
	}
	if req.Ghost {
		if _, details, err := run(ghostScript); err != nil {
			return res, fmt.Errorf("switch to ghost mode: %w (%s)", err, details)
		}
		res.Ghost = true
		res.Steps = append(res.Steps, "Removed the desktop app, launcher and panel icon; the agent keeps running")
	}
	if req.App {
		wrap := func(command string) string { return "bash -c " + shellQuote(command) }
		runUser := func(command, input string) (string, string, error) {
			return runSSH(cl, "bash -c "+shellQuote(command), input)
		}
		find := artifact
		if artifact("covey-linux-x64.tar.gz") == "" && req.AppBundleDir != "" && platKey == "linux-x86_64" {
			tarball, cleanup, err := appBundleTarball(req.AppBundleDir)
			if err != nil {
				return res, err
			}
			defer cleanup()
			find = func(name string) string {
				if name == "covey-linux-x64.tar.gz" {
					return tarball
				}
				return artifact(name)
			}
		}
		appRes := Result{}
		installApp(cl, Request{InstallTray: req.Tray}, platKey, state, cli, find, wrap, runUser, &appRes)
		res.AppInstalled, res.TrayEnabled, res.AppError = appRes.AppInstalled, appRes.TrayEnabled, appRes.AppError
		res.Steps = append(res.Steps, appRes.Steps...)
	}
	if req.Core {
		if !managed {
			return res, errors.New("the agent does not run as Covey's systemd user service (covey-agent.service) from ~/.local/share/covey; reinstall it over SSH once")
		}
		local := artifact("covey-core")
		if local == "" {
			return res, fmt.Errorf("this device has no covey-core build for %s", platKey)
		}
		want, err := fileXXH64(local)
		if err != nil {
			return res, err
		}
		stage := state + "/bin/.covey-upgrade"
		if err := streamUploadSSH(cl, local, stage, func(c string) string { return "bash -c " + shellQuote(c) }); err != nil {
			return res, err
		}
		cleanup := func() { _, _, _ = run("rm -f -- " + shellQuote(stage) + "\n") }
		// Verify on the target with the agent that is installed there, then publish atomically.
		got, details, err := run(fmt.Sprintf("%s --state %s checksum %s\n", shellQuote(cli), shellQuote(state), shellQuote(stage)))
		if err != nil {
			cleanup()
			return res, fmt.Errorf("verify the upload: %w (%s)", err, details)
		}
		var sum struct {
			XXH64 string `json:"xxh64"`
		}
		if json.Unmarshal([]byte(got), &sum) != nil || sum.XXH64 != want {
			cleanup()
			return res, fmt.Errorf("upload corrupted: XXH64 %s on the device, %s here", sum.XXH64, want)
		}
		res.CoreXXH64 = want
		if _, details, err := run(fmt.Sprintf("%s version >/dev/null\nmv -fT -- %s %s\n", shellQuote(stage), shellQuote(stage), shellQuote(cli))); err != nil {
			cleanup()
			return res, fmt.Errorf("publish covey-core: %w (%s)", err, details)
		}
		res.Steps = append(res.Steps, "Installed covey-core (XXH64 "+want+", verified on the device)")
		if _, details, err := run(restartAgentLater); err != nil {
			return res, fmt.Errorf("restart the agent: %w (%s)", err, details)
		}
		res.Restarting = true
		res.Steps = append(res.Steps, "The agent restarts in 2 s")
	}
	return res, nil
}

func maintainPlatformKey(platform string) string {
	switch strings.ToLower(platform) {
	case "linux/x86_64", "linux/amd64":
		return "linux-x86_64"
	case "linux/aarch64", "linux/arm64":
		return "linux-aarch64"
	}
	return ""
}

// localArtifact finds a bundled build for the target platform, as Bootstrap does.
func localArtifact(dir, platKey, name string) string {
	if dir == "" {
		return ""
	}
	if platKey != "" {
		p := filepath.Join(dir, platKey, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" && platKey == "linux-x86_64" {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func fileXXH64(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := xxhash.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%016x", h.Sum64()), nil
}

// agentRestartedProbe reports whether covey-agent.service runs, and whether its process runs the
// installed covey-core (a process started before an upgrade runs a replaced, deleted file).
const agentRestartedProbe = `export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
pid="$(systemctl --user show -p MainPID --value covey-agent.service 2>/dev/null || echo 0)"
echo "ACTIVE=$(systemctl --user is-active covey-agent.service 2>/dev/null || true)"
[ "${pid:-0}" = 0 ] || echo "EXE=$(readlink "/proc/$pid/exe" 2>/dev/null || true)"
`

// AgentRestarted checks over a new Agent SSH stream that the agent came back on the new build.
func AgentRestarted(ctx context.Context, conn net.Conn) (bool, error) {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	sc, chans, reqs, err := ssh.NewClientConn(conn, "covey-agent", &ssh.ClientConfig{
		User: "covey", HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 20 * time.Second,
	})
	if err != nil {
		return false, err
	}
	cl := ssh.NewClient(sc, chans, reqs)
	defer cl.Close()
	out, details, err := runSSH(cl, "bash -s", agentRestartedProbe)
	if err != nil {
		return false, fmt.Errorf("%w (%s)", err, details)
	}
	active, exe := "", ""
	for _, line := range strings.Split(out, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "ACTIVE":
			active = value
		case "EXE":
			exe = value
		}
	}
	return active == "active" && exe != "" && !strings.HasSuffix(exe, " (deleted)"), nil
}

// appBundleTarball packs an installed Linux app bundle (the directory holding the covey
// executable) as covey-linux-x64.tar.gz with one top-level folder, the layout installApp
// unpacks. The caller removes the file with cleanup.
func appBundleTarball(dir string) (string, func(), error) {
	if st, err := os.Stat(filepath.Join(dir, "covey")); err != nil || st.Mode()&0o111 == 0 {
		return "", func() {}, fmt.Errorf("no Covey app in %s", dir)
	}
	tmpDir, err := os.MkdirTemp("", "covey-app-")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(tmpDir) }
	out := filepath.Join(tmpDir, "covey-linux-x64.tar.gz")
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	walkErr := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		link := ""
		if info.Mode()&os.ModeSymlink != 0 {
			if link, err = os.Readlink(p); err != nil {
				return err
			}
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(filepath.Join("covey", rel))
		hdr.Uid, hdr.Gid, hdr.Uname, hdr.Gname = 0, 0, "", ""
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		src, err := os.Open(p)
		if err != nil {
			return err
		}
		defer src.Close()
		_, err = io.Copy(tw, src)
		return err
	})
	for _, closeErr := range []error{tw.Close(), gz.Close(), f.Close()} {
		if walkErr == nil {
			walkErr = closeErr
		}
	}
	if walkErr != nil {
		cleanup()
		return "", func() {}, walkErr
	}
	return out, cleanup, nil
}
