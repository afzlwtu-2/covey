// Linux Intel GPU access: installs covey-gpu-pmu in state/bin and grants it CAP_PERFMON so the agent can read i915 busy time.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"covey/internal/addonpack"
	"covey/internal/selfexe"
	"covey/internal/storage"
	"covey/internal/sysstats"
)

// gpuAccess is what `gpu-access status` reports.
type gpuAccess struct {
	Supported bool   `json:"supported"`
	GPU       bool   `json:"intel_gpu"`         // the i915 PMU exists
	Mode      string `json:"mode,omitempty"`    // "direct", "helper" or ""
	Percent   *int   `json:"percent,omitempty"` // one reading, when there is one
	Helper    string `json:"helper,omitempty"`  // the installed helper's path
	Source    string `json:"source,omitempty"`  // where an install copies it from
	NeedsRoot bool   `json:"needs_root,omitempty"`
	Command   string `json:"command,omitempty"` // what to run by hand
	Error     string `json:"error,omitempty"`
}

// gpuAccessCommand: gpu-access status | on | off [--prompt].
//
//	status  whether the agent can read the Intel GPU, and how
//	on      copy covey-gpu-pmu into state/bin and grant it cap_perfmon (root, sudo -n, or with
//	        --prompt the desktop's password dialog)
//	off     delete that helper, which drops the capability with it
func gpuAccessCommand(state string, args []string) error {
	fs := flag.NewFlagSet("gpu-access", flag.ContinueOnError)
	prompt := fs.Bool("prompt", false, "ask for the administrator password with pkexec when needed")
	action := "status"
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		action, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	switch action {
	case "status":
		return output(gpuAccessStatus(ctx, state))
	case "on":
		return output(gpuAccessOn(ctx, state, *prompt))
	case "off":
		helper := gpuHelperPath(state)
		if err := os.Remove(helper); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return output(gpuAccessStatus(ctx, state))
	}
	return errors.New("gpu-access status|on|off [--prompt]")
}

func gpuHelperPath(state string) string { return filepath.Join(state, "bin", sysstats.I915Helper) }

// gpuHelperSource finds the helper this build ships: an installed package, beside the
// running covey-core, or in the installed Linux bundle (state/app). The installed copy itself is never its own source.
func gpuHelperSource(state string) string {
	target := gpuHelperPath(state)
	var dirs []string
	if exe, err := selfexe.Path(); err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		dirs = append(dirs, filepath.Dir(exe))
	}
	dirs = append(dirs, filepath.Join(state, "app"))
	if p, err := packageStore(state).Resolve(addonpack.Local(addonpack.KindGPU)); err == nil {
		return p
	}
	for _, d := range dirs {
		p := filepath.Join(d, sysstats.I915Helper)
		if p == target {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

func gpuAccessStatus(ctx context.Context, state string) gpuAccess {
	res := gpuAccess{Supported: runtime.GOOS == "linux", Source: gpuHelperSource(state)}
	if !res.Supported {
		return res
	}
	if _, err := os.Stat(sysstats.I915PMU); err != nil {
		return res
	}
	res.GPU = true
	pct, _, err := sysstats.I915Busy(ctx, sysstats.I915PMU, 100*time.Millisecond)
	if err == nil {
		res.Mode, res.Percent = "direct", &pct
		return res
	}
	if !errors.Is(err, sysstats.ErrPMUDenied) {
		res.Error = err.Error()
		return res
	}
	helper := gpuHelperPath(state)
	res.Command = "sudo setcap cap_perfmon=ep " + shellQuote(helper)
	if _, err := os.Stat(helper); err != nil {
		res.Command = "covey-core gpu-access on --prompt"
		res.NeedsRoot = true
		return res
	}
	res.Helper = helper
	if pct, _, err := sysstats.I915ViaHelper(ctx, helper); err == nil {
		res.Mode, res.Percent, res.Command = "helper", &pct, ""
		return res
	}
	res.NeedsRoot = true
	return res
}

// gpuAccessOn installs the shipped helper (only when it differs, so the capability survives
// an unchanged release) and grants it CAP_PERFMON. Escalation is root, then `sudo -n`, then
// pkexec only when prompt is true, like the firewall helper.
func gpuAccessOn(ctx context.Context, state string, prompt bool) gpuAccess {
	st := gpuAccessStatus(ctx, state)
	if !st.Supported || !st.GPU || st.Mode == "direct" {
		return st
	}
	helper := gpuHelperPath(state)
	if !prompt && os.Geteuid() != 0 && exec.CommandContext(ctx, "sudo", "-n", "true").Run() != nil {
		// Replacing a working helper would drop its capability with no way to grant it again.
		if st.Mode != "helper" {
			st.Error = "administrator access is needed"
		}
		return st
	}
	changed := false
	if st.Source != "" {
		var err error
		if changed, err = installIfDifferent(st.Source, helper); err != nil {
			st.Error = err.Error()
			return st
		}
	}
	if st.Mode == "helper" && !changed {
		return st
	}
	if _, err := os.Stat(helper); err != nil {
		st.Error = "this build has no " + sysstats.I915Helper + " to install"
		return st
	}
	if res := grantPerfmon(ctx, helper, prompt); res.Error != "" || res.NeedsRoot {
		st.Error, st.NeedsRoot = res.Error, res.NeedsRoot
		st.Command = "sudo setcap cap_perfmon=ep " + shellQuote(helper)
		return st
	}
	return gpuAccessStatus(ctx, state)
}

// installIfDifferent copies src over dst atomically when their bytes differ. Replacing the
// file drops its capability, so the caller grants it again when this reports a change.
func installIfDifferent(src, dst string) (bool, error) {
	want, err := os.ReadFile(src)
	if err != nil {
		return false, err
	}
	if have, err := os.ReadFile(dst); err == nil && bytes.Equal(have, want) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, bytes.NewReader(want)); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	return true, os.Rename(tmp.Name(), dst)
}

type grantResult struct {
	NeedsRoot bool
	Error     string
}

func grantPerfmon(ctx context.Context, helper string, prompt bool) grantResult {
	setcap := "setcap"
	for _, p := range []string{"setcap", "/usr/sbin/setcap", "/sbin/setcap"} {
		if found, err := exec.LookPath(p); err == nil {
			setcap = found
			break
		}
	}
	args := []string{setcap, "cap_perfmon=ep", helper}
	var cmd *exec.Cmd
	switch {
	case os.Geteuid() == 0:
		cmd = exec.CommandContext(ctx, args[0], args[1:]...)
	case exec.CommandContext(ctx, "sudo", "-n", "true").Run() == nil:
		cmd = exec.CommandContext(ctx, "sudo", append([]string{"-n"}, args...)...)
	case prompt:
		pk, err := exec.LookPath("pkexec")
		if err != nil {
			return grantResult{NeedsRoot: true, Error: "administrator access is needed and pkexec is not installed"}
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		cmd = exec.CommandContext(ctx, pk, args...)
	default:
		return grantResult{NeedsRoot: true, Error: "administrator access is needed"}
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		var ee *exec.ExitError
		return grantResult{NeedsRoot: errors.As(err, &ee) && (ee.ExitCode() == 126 || ee.ExitCode() == 127),
			Error: fmt.Sprintf("setcap failed: %s", msg)}
	}
	return grantResult{}
}

// followGPUAccess keeps the helper only while an add-on that shows GPU use is on (Monitoring or
// Agents): a bare Covey installs nothing with a capability. It refreshes the helper after an
// update and grants the capability when that needs no password; otherwise the GPU meter stays off
// until the owner runs `covey-core gpu-access on --prompt`.
func followGPUAccess(ctx context.Context, state string, s *storage.Store, install func(string)) {
	installed := false
	for ctx.Err() == nil {
		changed := s.ModulesChanged()
		if inv, err := s.Modules(); err == nil { // unreadable choices change nothing
			on := inv.Has("monitor") || inv.Has("agents")
			if on && !installed {
				install(state)
			} else if !on {
				if err := os.Remove(gpuHelperPath(state)); err != nil && !errors.Is(err, os.ErrNotExist) {
					fmt.Fprintf(os.Stderr, "{\"gpu_access_error\":%q}\n", err.Error())
				}
			}
			installed = on
		}
		select {
		case <-ctx.Done():
		case <-changed:
		}
	}
}

func installGPUAccess(state string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := gpuAccessOn(ctx, state, false)
	if st.Error != "" && !st.NeedsRoot {
		fmt.Fprintf(os.Stderr, "{\"gpu_access_error\":%q}\n", st.Error)
	}
}
