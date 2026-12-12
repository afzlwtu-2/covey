package storage

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

const (
	aclPolicyKey    = "acl-policy-v1"
	peerTagsPrefix  = "peer-tags-v1:"
	maxACLRules     = 256
	maxTagsPerPeer  = 32
	ACLResourceAll  = "*"
	ACLActionAccept = "accept"
	ACLActionDeny   = "deny"
)

var (
	aclNameRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	aclRuleIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
)

// AllACLResources lists canonical ACL destination resource scopes.
var AllACLResources = []string{
	"files:browse",
	"files:read",
	"ssh",
	"share:text",
	"share:file",
	"sync",
	"termux",
	"actions",
	"link",
	"desktop:view",
	"desktop:control",
	"introduce",
	"hub:names",
	"hub:read",
	"hub:manage",
}

// retiredScopes belonged to removed features (the Agents tab and its alerts). Saved grants,
// groups and ACL rules may still name them; they load without error and the names are dropped.
var retiredScopes = []string{"agents", "notify"}

type ACLRule struct {
	ID          string   `json:"id"`
	Action      string   `json:"action"` // accept | deny
	Src         []string `json:"src"`
	Dst         []string `json:"dst"`
	Description string   `json:"description,omitempty"`
}

type ACLPolicy struct {
	Version int  `json:"version"`
	Enabled bool `json:"enabled"`
	// Groups is read only to fold old device groups into tags; it is never written.
	Groups          map[string][]string `json:"groups,omitempty"`
	Rules           []ACLRule           `json:"rules"`
	TailnetPairTags []string            `json:"tailnet_pair_tags"`
}

type ACLDecision struct {
	Resource    string `json:"resource"`
	Allowed     bool   `json:"allowed"`
	MatchedRule string `json:"matched_rule,omitempty"`
	Reason      string `json:"reason"`
}

type PeerACLEvaluation struct {
	PeerID    string        `json:"peer_id"`
	Name      string        `json:"name"`
	Status    string        `json:"status"`
	Tags      []string      `json:"tags"`
	Explicit  bool          `json:"explicit"` // the owner set this device's access by hand
	Enabled   bool          `json:"enabled"`
	Decisions []ACLDecision `json:"decisions"`
}

func defaultACLPolicy() ACLPolicy {
	return ACLPolicy{
		Version:         1,
		Enabled:         false,
		Rules:           []ACLRule{},
		TailnetPairTags: []string{trustedTailnetTag},
	}
}

// PresetTrustedACLPolicy returns a Tailscale-style starter policy where tag:trusted
// devices have full access and tag:guest devices only get text sharing + file browse.
func PresetTrustedACLPolicy() ACLPolicy {
	return ACLPolicy{
		Version: 1,
		Enabled: true,
		Rules: []ACLRule{
			{
				ID:          "trusted-all",
				Action:      ACLActionAccept,
				Src:         []string{"tag:trusted"},
				Dst:         []string{"*"},
				Description: "Trusted devices can access all services on this device",
			},
			{
				ID:          "guest-limited",
				Action:      ACLActionAccept,
				Src:         []string{"tag:guest"},
				Dst:         []string{"share:text", "files:browse"},
				Description: "Guest devices can send text and browse shared folders only",
			},
		},
	}
}

func normalizePeerID(raw string) (string, bool) {
	id := strings.ToLower(strings.TrimSpace(raw))
	if len(id) != 64 {
		return "", false
	}
	if _, err := hex.DecodeString(id); err != nil {
		return "", false
	}
	return id, true
}

func NormalizeACLTag(raw string) (string, error) {
	tag := strings.ToLower(strings.TrimSpace(raw))
	tag = strings.TrimPrefix(tag, "tag:")
	if !aclNameRe.MatchString(tag) {
		return "", errors.New("invalid tag name: use lowercase letters, digits, '-' or '_'")
	}
	return "tag:" + tag, nil
}

// legacyGroupTag is the tag an old device group becomes.
func legacyGroupTag(raw string) (string, error) {
	return NormalizeACLTag(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "group:"))
}

func normalizeACLSource(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case s == "*":
		return "*", nil
	case strings.HasPrefix(s, "tag:"):
		return NormalizeACLTag(s)
	case strings.HasPrefix(s, "group:"):
		return "", errors.New("device groups were replaced by tags: use tag:" + strings.TrimPrefix(s, "group:"))
	case strings.HasPrefix(s, "peer:"):
		id, ok := normalizePeerID(strings.TrimPrefix(s, "peer:"))
		if !ok {
			return "", errors.New("invalid peer selector")
		}
		return "peer:" + id, nil
	default:
		if id, ok := normalizePeerID(s); ok {
			return "peer:" + id, nil
		}
		return "", errors.New("invalid ACL source selector")
	}
}

func normalizeACLDest(raw string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(raw))
	switch d {
	case "*", "files", "files:browse", "files:read", "ssh", "share", "share:text", "share:file", "sync", "termux", "actions", "link",
		"desktop", "desktop:view", "desktop:control":
		return d, nil
	default:
		return "", errors.New("invalid ACL resource scope: " + raw)
	}
}

func sanitizeACLPolicy(in ACLPolicy) (ACLPolicy, error) {
	out := defaultACLPolicy()
	if in.Version != 0 && in.Version != 1 {
		return out, errors.New("unsupported ACL policy version")
	}
	out.Enabled = in.Enabled
	if in.TailnetPairTags != nil {
		if len(in.TailnetPairTags) > maxTagsPerPeer {
			return out, errors.New("too many Tailscale pairing tags")
		}
		out.TailnetPairTags = []string{}
		for _, raw := range in.TailnetPairTags {
			tag, err := NormalizeACLTag(raw)
			if err != nil {
				return out, err
			}
			if !slices.Contains(out.TailnetPairTags, tag) {
				out.TailnetPairTags = append(out.TailnetPairTags, tag)
			}
		}
	}
	if len(in.Groups) > 0 {
		return out, errors.New("device groups were replaced by tags")
	}
	if len(in.Rules) > maxACLRules {
		return out, errors.New("too many ACL rules")
	}
	seenIDs := map[string]bool{}
	for idx, r := range in.Rules {
		act := strings.ToLower(strings.TrimSpace(r.Action))
		if act == "" {
			act = ACLActionAccept
		}
		if act != ACLActionAccept && act != ACLActionDeny {
			return out, errors.New("invalid ACL action")
		}
		id := strings.TrimSpace(r.ID)
		if id == "" {
			// Number unnamed rules by position, skipping IDs already used.
			id = fmt.Sprintf("rule-%d", idx+1)
			for n := idx + 2; seenIDs[id] || slices.ContainsFunc(in.Rules, func(o ACLRule) bool { return strings.TrimSpace(o.ID) == id }); n++ {
				id = fmt.Sprintf("rule-%d", n)
			}
		}
		if !aclRuleIDRe.MatchString(id) {
			return out, errors.New("invalid ACL rule id")
		}
		if seenIDs[id] {
			return out, errors.New("duplicate ACL rule id: " + id)
		}
		seenIDs[id] = true
		if len(r.Src) == 0 || len(r.Dst) == 0 {
			return out, errors.New("ACL rule requires at least one source and destination")
		}
		cleanSrc := make([]string, 0, len(r.Src))
		for _, s := range r.Src {
			ns, err := normalizeACLSource(s)
			if err != nil {
				return out, err
			}
			if !slices.Contains(cleanSrc, ns) {
				cleanSrc = append(cleanSrc, ns)
			}
		}
		cleanDst := make([]string, 0, len(r.Dst))
		for _, d := range r.Dst {
			if slices.Contains(retiredScopes, strings.ToLower(strings.TrimSpace(d))) {
				continue
			}
			nd, err := normalizeACLDest(d)
			if err != nil {
				return out, err
			}
			if !slices.Contains(cleanDst, nd) {
				cleanDst = append(cleanDst, nd)
			}
		}
		if len(cleanDst) == 0 && len(r.Dst) > 0 {
			continue // every destination was a retired scope
		}
		desc := strings.TrimSpace(r.Description)
		if len(desc) > 256 {
			desc = desc[:256]
		}
		out.Rules = append(out.Rules, ACLRule{
			ID:          id,
			Action:      act,
			Src:         cleanSrc,
			Dst:         cleanDst,
			Description: desc,
		})
	}
	return out, nil
}

func (s *Store) ACLPolicy(ctx context.Context) (ACLPolicy, error) {
	p, err := readACLPolicy(s.DB.QueryRowContext(ctx, "SELECT value FROM preferences WHERE key=?", aclPolicyKey))
	if err != nil {
		return p, err
	}
	if len(p.Groups) > 0 || slices.ContainsFunc(p.Rules, func(r ACLRule) bool {
		return slices.ContainsFunc(r.Src, func(src string) bool { return strings.HasPrefix(src, "group:") })
	}) {
		return s.foldGroupsIntoTags(ctx, p)
	}
	return p, nil
}

// foldGroupsIntoTags turns every old device group into a tag on its members and rewrites the
// rules that named it, so tags are the one way to label devices. It runs once per policy.
func (s *Store) foldGroupsIntoTags(ctx context.Context, p ACLPolicy) (ACLPolicy, error) {
	for grp, members := range p.Groups {
		tag, err := legacyGroupTag(grp)
		if err != nil {
			continue
		}
		for _, m := range members {
			cur, err := s.PeerTags(ctx, m)
			if err != nil || slices.Contains(cur, tag) {
				continue
			}
			_, _ = s.SetPeerTags(ctx, m, append(cur, tag)) // a removed device just loses the label
		}
	}
	for i, r := range p.Rules {
		src := make([]string, 0, len(r.Src))
		for _, x := range r.Src {
			if strings.HasPrefix(x, "group:") {
				if tag, err := legacyGroupTag(x); err == nil {
					x = tag
				}
			}
			if !slices.Contains(src, x) {
				src = append(src, x)
			}
		}
		p.Rules[i].Src = src
	}
	p.Groups = nil
	return s.SaveACLPolicy(ctx, p)
}

func readACLPolicy(row *sql.Row) (ACLPolicy, error) {
	var raw string
	err := row.Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultACLPolicy(), nil
	}
	if err != nil {
		return defaultACLPolicy(), err
	}
	var p ACLPolicy
	if err = json.Unmarshal([]byte(raw), &p); err != nil {
		return defaultACLPolicy(), err
	}
	if p.Rules == nil {
		p.Rules = []ACLRule{}
	}
	if p.TailnetPairTags == nil {
		p.TailnetPairTags = []string{trustedTailnetTag}
	}
	if p.Version == 0 {
		p.Version = 1
	}
	return p, nil
}

func (s *Store) SaveACLPolicy(ctx context.Context, in ACLPolicy) (ACLPolicy, error) {
	clean, err := sanitizeACLPolicy(in)
	if err != nil {
		return clean, err
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return clean, err
	}
	_, err = s.DB.ExecContext(ctx, "INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", aclPolicyKey, string(b))
	return clean, err
}

func (s *Store) PeerTags(ctx context.Context, peer string) ([]string, error) {
	id, ok := normalizePeerID(peer)
	if !ok {
		return nil, ErrDenied
	}
	var raw string
	err := s.DB.QueryRowContext(ctx, "SELECT value FROM preferences WHERE key=?", peerTagsPrefix+id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	var tags []string
	if err = json.Unmarshal([]byte(raw), &tags); err != nil {
		return nil, err
	}
	if tags == nil {
		tags = []string{}
	}
	return tags, nil
}

func (s *Store) SetPeerTags(ctx context.Context, peer string, tags []string) ([]string, error) {
	p, err := s.Peer(peer)
	if err != nil || p.Status == "revoked" {
		return nil, ErrDenied
	}
	if len(tags) > maxTagsPerPeer {
		return nil, errors.New("too many tags on one device")
	}
	seen := map[string]bool{}
	clean := make([]string, 0, len(tags))
	for _, t := range tags {
		nt, err := NormalizeACLTag(t)
		if err != nil {
			return nil, err
		}
		if !seen[nt] {
			seen[nt] = true
			clean = append(clean, nt)
		}
	}
	sort.Strings(clean)
	if len(clean) == 0 {
		_, err = s.DB.ExecContext(ctx, "DELETE FROM preferences WHERE key=?", peerTagsPrefix+p.ID)
		return []string{}, err
	}
	b, _ := json.Marshal(clean)
	_, err = s.DB.ExecContext(ctx, "INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", peerTagsPrefix+p.ID, string(b))
	return clean, err
}

func matchACLDest(ruleDst, resource string) bool {
	if ruleDst == ACLResourceAll || ruleDst == resource {
		return true
	}
	if ruleDst == "files" && (resource == "files:browse" || resource == "files:read") {
		return true
	}
	if ruleDst == "share" && (resource == "share:text" || resource == "share:file") {
		return true
	}
	return ruleDst == "desktop" && strings.HasPrefix(resource, "desktop:")
}

func matchACLSource(src, peerID string, peerTags []string) bool {
	if src == "*" {
		return true
	}
	if src == "peer:"+peerID {
		return true
	}
	if strings.HasPrefix(src, "tag:") {
		return slices.Contains(peerTags, src)
	}
	return false
}

func evaluateRuleSet(policy ACLPolicy, peerID string, peerTags []string, resource string) ACLDecision {
	if !policy.Enabled {
		return ACLDecision{Resource: resource, Allowed: true, Reason: "ACL enforcement disabled (per-peer grants apply)"}
	}
	// Explicit deny rules always take precedence over accept rules.
	var matchedAccept string
	for _, r := range policy.Rules {
		srcMatch := slices.ContainsFunc(r.Src, func(src string) bool {
			return matchACLSource(src, peerID, peerTags)
		})
		if !srcMatch {
			continue
		}
		dstMatch := slices.ContainsFunc(r.Dst, func(dst string) bool {
			// Allowing control includes seeing the screen; denying control
			// leaves viewing to the other rules.
			return matchACLDest(dst, resource) ||
				(r.Action == ACLActionAccept && dst == "desktop:control" && resource == "desktop:view")
		})
		if !dstMatch {
			continue
		}
		if r.Action == ACLActionDeny {
			return ACLDecision{Resource: resource, Allowed: false, MatchedRule: r.ID, Reason: "Denied by rule " + r.ID}
		}
		if matchedAccept == "" {
			matchedAccept = r.ID
		}
	}
	if matchedAccept != "" {
		return ACLDecision{Resource: resource, Allowed: true, MatchedRule: matchedAccept, Reason: "Allowed by rule " + matchedAccept}
	}
	return ACLDecision{Resource: resource, Allowed: false, Reason: "Denied by default-deny ACL"}
}

// CheckPeerACL checks whether ACL enforcement is active and whether the paired peer
// is permitted to access the given resource.
func (s *Store) CheckPeerACL(ctx context.Context, peer, resource string) (enabled bool, allowed bool, err error) {
	p, err := s.Peer(peer)
	if err != nil || p.Status != "paired" {
		return false, false, ErrDenied
	}
	if acc, ok, err := s.explicitAccess(ctx, p.ID); err != nil {
		return true, false, err
	} else if ok {
		return true, acc.allows(resource), nil
	}
	policy, err := s.ACLPolicy(ctx)
	if err != nil {
		return false, false, err
	}
	trusted, err := s.hasVerifiedTailnetTrust(ctx, p.ID, policy)
	if err != nil {
		return true, false, err
	}
	if !policy.Enabled && !trusted {
		return false, true, nil
	}
	tags, err := s.PeerTags(ctx, p.ID)
	if err != nil {
		return true, false, err
	}
	dec := evaluatePeerPolicy(policy, p.ID, tags, resource, trusted)
	return true, dec.Allowed, nil
}

func (s *Store) EvaluatePeerACL(ctx context.Context, peer string) (PeerACLEvaluation, error) {
	p, err := s.Peer(peer)
	if err != nil {
		return PeerACLEvaluation{}, err
	}
	policy, err := s.ACLPolicy(ctx)
	if err != nil {
		return PeerACLEvaluation{}, err
	}
	tags, err := s.PeerTags(ctx, p.ID)
	if err != nil {
		return PeerACLEvaluation{}, err
	}
	trusted, err := s.hasVerifiedTailnetTrust(ctx, p.ID, policy)
	if err != nil {
		return PeerACLEvaluation{}, err
	}
	acc, explicit, err := s.explicitAccess(ctx, p.ID)
	if err != nil {
		return PeerACLEvaluation{}, err
	}
	decisions := make([]ACLDecision, 0, len(AllACLResources))
	for _, res := range AllACLResources {
		switch {
		case p.Status != "paired":
			decisions = append(decisions, ACLDecision{Resource: res, Allowed: false, Reason: "Peer status is " + p.Status})
		case explicit:
			ok := acc.allows(res)
			why := "Not allowed for this device"
			if ok {
				why = "Allowed for this device"
			}
			decisions = append(decisions, ACLDecision{Resource: res, Allowed: ok, Reason: why})
		case strings.HasPrefix(res, "hub:"):
			// The Agent Hub is never implied by rules or tags: only an explicit grant opens it.
			decisions = append(decisions, ACLDecision{Resource: res, Allowed: false, Reason: "Only allowed when you grant it to this device"})
		case res == "introduce":
			// Introducing is never implied by rules or tags: only an explicit grant allows it.
			decisions = append(decisions, ACLDecision{Resource: res, Allowed: false, Reason: "Only allowed when you grant it to this device"})
		case !policy.Enabled && !trusted && res == "ssh":
			// With rules off the agent still wants this device approved for a terminal
			// (ssh_approval_required), so the list shows what the agent will enforce.
			ssh, serr := s.AgentSSHAccess(ctx, p.ID, "")
			if serr != nil {
				return PeerACLEvaluation{}, serr
			}
			why := "Terminal is off until you allow it for this device"
			if ssh.Allowed {
				why = "Allowed for this device"
			}
			decisions = append(decisions, ACLDecision{Resource: res, Allowed: ssh.Allowed, Reason: why})
		case !policy.Enabled && !trusted && (res == "desktop:view" || res == "desktop:control"):
			// With rules off, remote desktop is never open by default: only the owner's own level counts.
			level, derr := s.DesktopAccess(ctx, p.ID)
			if derr != nil {
				return PeerACLEvaluation{}, derr
			}
			ok := level == DesktopControl || (level == DesktopView && res == "desktop:view")
			why := "Remote desktop is off until you allow it for this device"
			if ok {
				why = "Allowed for this device"
			}
			decisions = append(decisions, ACLDecision{Resource: res, Allowed: ok, Reason: why})
		default:
			decisions = append(decisions, evaluatePeerPolicy(policy, p.ID, tags, res, trusted))
		}
	}
	return PeerACLEvaluation{
		PeerID:    p.ID,
		Name:      p.Name,
		Status:    p.Status,
		Tags:      tags,
		Explicit:  explicit,
		Enabled:   policy.Enabled || trusted || explicit,
		Decisions: decisions,
	}, nil
}

const desktopAccessPrefix = "desktop-access-v1:"

// Remote desktop access levels, from least to most.
const (
	DesktopNone    = "none"
	DesktopView    = "view"
	DesktopControl = "control"
)

// DesktopAccess returns how much of this device's screen a peer may use.
// With ACL enforcement (or verified Tailscale trust) the policy decides;
// otherwise remote desktop stays off unless the owner granted the peer a
// level, because screen access must never follow from ACLs being disabled.
func (s *Store) DesktopAccess(ctx context.Context, peer string) (string, error) {
	p, err := s.Peer(peer)
	if err != nil || p.Status != "paired" {
		return DesktopNone, ErrDenied
	}
	enabled, view, err := s.CheckPeerACL(ctx, p.ID, "desktop:view")
	if err != nil {
		return DesktopNone, err
	}
	if enabled {
		_, control, err := s.CheckPeerACL(ctx, p.ID, "desktop:control")
		switch {
		case err != nil:
			return DesktopNone, err
		case control:
			return DesktopControl, nil
		case view:
			return DesktopView, nil
		}
		return DesktopNone, nil
	}
	var level string
	err = s.DB.QueryRowContext(ctx, "SELECT value FROM preferences WHERE key=?", desktopAccessPrefix+p.ID).Scan(&level)
	if errors.Is(err, sql.ErrNoRows) {
		return DesktopNone, nil
	}
	if err != nil {
		return DesktopNone, err
	}
	if level != DesktopView && level != DesktopControl {
		return DesktopNone, nil
	}
	return level, nil
}

// SetDesktopAccess stores the owner's per-device remote desktop grant, used
// when ACL enforcement is off.
func (s *Store) SetDesktopAccess(ctx context.Context, peer, level string) error {
	p, err := s.Peer(peer)
	if err != nil || p.Status != "paired" {
		return ErrDenied
	}
	if level != DesktopNone && level != DesktopView && level != DesktopControl {
		return errors.New("desktop access must be none, view or control")
	}
	if acc, ok, aerr := s.explicitAccess(ctx, p.ID); aerr != nil {
		return aerr
	} else if ok {
		res := slices.DeleteFunc(slices.Clone(acc.Resources), func(r string) bool { return r == "desktop:view" || r == "desktop:control" })
		switch level {
		case DesktopView:
			res = append(res, "desktop:view")
		case DesktopControl:
			res = append(res, "desktop:view", "desktop:control")
		}
		_, err = s.SetPeerAccess(ctx, p.ID, res)
		return err
	}
	switch level {
	case DesktopNone:
		_, err = s.DB.ExecContext(ctx, "DELETE FROM preferences WHERE key=?", desktopAccessPrefix+p.ID)
	case DesktopView, DesktopControl:
		_, err = s.DB.ExecContext(ctx, "INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", desktopAccessPrefix+p.ID, level)
	default:
		err = errors.New("desktop access must be none, view or control")
	}
	return err
}
