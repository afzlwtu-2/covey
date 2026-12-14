// Defines the shared destination rules for terminal and agent processes.
package process

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ProcessPolicy is deliberately separate from identity-based Covey service rules: an
// arbitrary IP connection has an address but no authenticated Covey device or feature.
var ErrBlocked = errors.New("destination blocked by this process network policy")

type ProcessPolicy struct {
	Version int      `json:"version"`
	Linux   string   `json:"linux"`   // off, observe, filter
	Android string   `json:"android"` // off, vpn, root
	Proxy   bool     `json:"proxy"`   // opt-in proxy environment for managed commands
	Deny    []string `json:"deny"`    // IPv4 and IPv6 CIDRs
}

func (p *ProcessPolicy) Validate() error {
	switch {
	case p.Version != 1:
		return errors.New("unsupported process network policy")
	case !slices.Contains([]string{"off", "observe", "filter"}, p.Linux):
		return errors.New("choose off, observe, or filter for Linux")
	case !slices.Contains([]string{"off", "vpn", "root"}, p.Android):
		return errors.New("choose off, vpn, or root for Android")
	case len(p.Deny) > 128:
		return errors.New("use no more than 128 blocked networks")
	}
	for i, addr := range p.Deny {
		prefix, err := netip.ParsePrefix(addr)
		if err != nil || prefix.Addr().Is4In6() {
			return fmt.Errorf("invalid blocked network %q", addr)
		}
		p.Deny[i] = prefix.Masked().String()
	}
	slices.Sort(p.Deny)
	p.Deny = slices.Compact(p.Deny)
	return nil
}

func (p ProcessPolicy) Blocks(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, s := range p.Deny {
		if prefix, err := netip.ParsePrefix(s); err == nil && prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func ProcessPolicyPath(state string) string { return filepath.Join(state, "network-process-v1.json") }

func LoadProcessPolicy(state string) (ProcessPolicy, error) {
	policy := ProcessPolicy{Version: 1, Linux: "off", Android: "off"}
	raw, err := os.ReadFile(ProcessPolicyPath(state))
	if errors.Is(err, os.ErrNotExist) {
		return policy, nil
	}
	if err != nil {
		return policy, err
	}
	if err := json.Unmarshal(raw, &policy); err != nil {
		return policy, err
	}
	return policy, policy.Validate()
}

func SaveProcessPolicy(state string, policy ProcessPolicy) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	file, err := os.CreateTemp(state, ".network-process-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(policy)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), ProcessPolicyPath(state))
}

// SetProcessProxyEnv applies the live local proxy endpoint to clients that support it.
func SetProcessProxyEnv(env []string, addr string) []string {
	if addr == "" {
		return env
	}
	var filtered []string
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(key, "all_proxy") && !strings.EqualFold(key, "https_proxy") && !strings.EqualFold(key, "http_proxy") {
			filtered = append(filtered, entry)
		}
	}
	return append(filtered, "ALL_PROXY="+addr, "all_proxy="+addr,
		"HTTP_PROXY="+addr, "http_proxy="+addr, "HTTPS_PROXY="+addr, "https_proxy="+addr)
}
