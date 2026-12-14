// Applies explicit Android destination denies to Covey's app UID using owned iptables chains.
package process

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// ApplyAndroidRoot accepts only the Android application UID and validated address prefixes.
// Two chains per IP family allow updating or rolling back without disabling an old rule set.
func ApplyAndroidRoot(ctx context.Context, state string, uid int, enable bool) error {
	if runtime.GOOS != "android" || os.Geteuid() != 0 || uid < 10000 || uid%100000 < 10000 {
		return errors.New("the Android firewall needs live Root and Covey's application UID")
	}
	info, err := os.Stat(state)
	if err != nil {
		return err
	}
	if identity, ok := info.Sys().(*syscall.Stat_t); !ok || identity.Uid != uint32(uid) {
		return errors.New("the process firewall UID must own the Covey state directory")
	}
	var policy ProcessPolicy
	if enable {
		var err error
		policy, err = LoadProcessPolicy(state)
		if err != nil {
			return err
		}
	}
	families := []struct {
		exe string
		v6  bool
	}{{"/system/bin/iptables", false}, {"/system/bin/ip6tables", true}}
	base := "CVY_" + strconv.Itoa(uid)
	jump := []string{"OUTPUT", "-m", "owner", "--uid-owner", strconv.Itoa(uid), "-j"}
	run := func(exe string, args ...string) error {
		cmd := exec.CommandContext(ctx, exe, append([]string{"-w", "2", "-t", "filter"}, args...)...)
		if raw, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%w (%s)", err, strings.TrimSpace(string(raw)))
		}
		return nil
	}
	remove := func(exe, name string) error {
		if run(exe, "-S", name) != nil {
			return nil
		}
		for run(exe, append([]string{"-C"}, append(jump, name)...)...) == nil {
			if err := run(exe, append([]string{"-D"}, append(jump, name)...)...); err != nil {
				return err
			}
		}
		if err := run(exe, "-F", name); err != nil {
			return err
		}
		return run(exe, "-X", name)
	}

	// Validate both families before starting. The IPv6 gate is mandatory even on a v4 uplink.
	for _, family := range families {
		if err := run(family.exe, "-S", "OUTPUT"); err != nil {
			return err
		}
	}
	if !enable || len(policy.Deny) == 0 {
		var errs []error
		for _, family := range families {
			errs = append(errs, remove(family.exe, base+"A"), remove(family.exe, base+"B"))
		}
		return errors.Join(errs...)
	}
	var installed []struct{ exe, now, old string }
	for _, family := range families {
		now, old := base+"A", base+"B"
		if run(family.exe, append([]string{"-C"}, append(jump, now)...)...) == nil {
			now, old = old, now
		}
		if err := installRootChain(family.exe, family.v6, now, policy.Deny, jump, run, remove); err != nil {
			_ = remove(family.exe, now)
			for _, entry := range installed {
				_ = remove(entry.exe, entry.now)
			}
			return err
		}
		installed = append(installed, struct{ exe, now, old string }{family.exe, now, old})
	}
	var errs []error
	for _, entry := range installed {
		errs = append(errs, remove(entry.exe, entry.old))
	}
	return errors.Join(errs...)
}

func installRootChain(exe string, v6 bool, name string, prefixes, jump []string, run func(string, ...string) error, remove func(string, string) error) error {
	if err := remove(exe, name); err != nil {
		return err
	}
	if err := run(exe, "-N", name); err != nil {
		return err
	}
	for _, prefix := range prefixes {
		if strings.Contains(prefix, ":") == v6 {
			if err := run(exe, "-A", name, "-d", prefix, "-j", "REJECT"); err != nil {
				return err
			}
		}
	}
	return run(exe, append([]string{"-I"}, append(jump, name)...)...)
}
