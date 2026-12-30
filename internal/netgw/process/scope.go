// Starts managed Linux tools in dedicated systemd scopes and limits filtering to their sockets.
package process

import (
	"context"
	"covey/internal/selfexe"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const scopePrefix = "covey-net-"

// ProcessCommand wraps a fresh launch only. Existing tmux windows and outside tools retain
// their process tree and network configuration.
func ProcessCommand(state, path string, args []string) (string, []string, error) {
	if state == "" {
		return path, args, nil
	}
	policy, err := LoadProcessPolicy(state)
	if err != nil {
		return "", nil, fmt.Errorf("read network process policy: %w", err)
	}
	if runtime.GOOS != "linux" || policy.Linux == "off" {
		return path, args, nil
	}
	systemd, err := exec.LookPath("systemd-run")
	if err != nil {
		return "", nil, errors.New("Linux process monitoring needs a running systemd user manager")
	}
	core, err := selfexe.Path()
	if err != nil {
		return "", nil, err
	}
	if filepath.Base(core) == "covey-tailnet" {
		core = filepath.Join(filepath.Dir(core), "covey-core")
		if _, err := os.Stat(core); err != nil {
			core = filepath.Join(state, "bin", "covey-core")
		}
	}
	var id [10]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", nil, err
	}
	unit := scopePrefix + hex.EncodeToString(id[:]) + ".scope"
	return systemd, append([]string{"--user", "--scope", "--quiet", "--unit=" + unit,
		"--property=IPAccounting=yes", "--", core, "--state", state, "network-process", "enter", unit, "--", path}, args...), nil
}

func scopePath(unit string, proc []byte) (string, error) {
	id := strings.TrimSuffix(strings.TrimPrefix(unit, scopePrefix), ".scope")
	if _, err := hex.DecodeString(id); err != nil || len(id) != 20 || unit != scopePrefix+id+".scope" {
		return "", errors.New("invalid Covey network scope")
	}
	for _, line := range strings.Split(string(proc), "\n") {
		path, ok := strings.CutPrefix(line, "0::/")
		if ok && filepath.Base(path) == unit && strings.Contains(path, "/user@"+strconv.Itoa(os.Getuid())+".service/") {
			// Never interpolate an arbitrary cgroup name into nftables source.
			for _, r := range path {
				if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-/@", r) {
					return "", errors.New("unsupported characters in the systemd scope path")
				}
			}
			return path, nil
		}
	}
	return "", errors.New("the command is outside its Covey systemd scope")
}

func nftScopeRules(table, path string, uid int, deny []string) string {
	var rules strings.Builder
	fmt.Fprintf(&rules, "add table inet %s\nadd chain inet %s output { type filter hook output priority filter; policy accept; }\n", table, table)
	level := strings.Count(path, "/") + 1
	for _, prefix := range deny {
		family := "ip"
		if strings.Contains(prefix, ":") {
			family = "ip6"
		}
		fmt.Fprintf(&rules, "add rule inet %s output meta skuid %d socket cgroupv2 level %d %q %s daddr %s counter reject\n",
			table, uid, level, path, family, prefix)
	}
	return rules.String()
}

func runNFT(ctx context.Context, rules string) error {
	nft := "/usr/bin/nft"
	if _, err := os.Stat(nft); errors.Is(err, os.ErrNotExist) {
		nft = "/usr/sbin/nft"
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/sudo", "-n", nft, "-f", "-")
	cmd.Stdin = strings.NewReader(rules)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("apply scoped network rules: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// EnterProcess is called inside the new scope. A filter failure leaves the command stopped.
func EnterProcess(state, unit string, argv []string) error {
	if runtime.GOOS != "linux" || len(argv) == 0 {
		return errors.New("a Linux managed command is required")
	}
	proc, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return err
	}
	path, err := scopePath(unit, proc)
	if err != nil {
		return err
	}
	policy, err := LoadProcessPolicy(state)
	if err != nil {
		return err
	}
	env := SetProcessProxyEnv(os.Environ(), ProcessProxyAddress(state))
	if policy.Linux != "filter" || len(policy.Deny) == 0 {
		return syscall.Exec(argv[0], argv, env)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	table := "covey_" + strings.TrimSuffix(strings.TrimPrefix(unit, scopePrefix), ".scope")
	if err := runNFT(ctx, nftScopeRules(table, path, os.Getuid(), policy.Deny)); err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if err := runNFT(cleanup, "delete table inet "+table+"\n"); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
