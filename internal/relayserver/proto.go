// Relay wire format, device identity, hello and join-pass checks and the signed fleet policy, matching the Rust covey-relay (docs/RELAY.md).
package relayserver

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	Path         = "/.covey-relay/v1/ws"
	clockSkewMS  = 120_000
	maxHello     = 8 << 10
	maxPolicy    = 256 << 10
	maxGrantMS   = 24 * 3600 * 1000
	maxOwners    = 16
	maxPolicyIDs = 4096
)

// spkiPrefix is the Ed25519 SubjectPublicKeyInfo prefix; Covey device IDs hash the whole SPKI.
var spkiPrefix = []byte{0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00}

// DeviceID is the Covey device ID of an Ed25519 public key.
func DeviceID(key []byte) string {
	h := sha256.New()
	h.Write(spkiPrefix)
	h.Write(key)
	return hex.EncodeToString(h.Sum(nil))
}

// IsDeviceID reports whether s is a 64-character lowercase hex device ID.
func IsDeviceID(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, b := range []byte(s) {
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f') {
			return false
		}
	}
	return true
}

func isStreamID(s string) bool {
	if len(s) != 32 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func hexN(s string, n int) ([]byte, bool) {
	if len(s) != 2*n {
		return nil, false
	}
	b, err := hex.DecodeString(s)
	return b, err == nil
}

type role int

const (
	roleControl role = iota
	roleQuery        // like control (list, policy) but not registered as listening
	rolePark
	roleDial
	roleAccept
)

// Hello is the first message of every connection.
type Hello struct {
	V        int    `json:"v"`
	Role     string `json:"role"`
	Relay    string `json:"relay"`
	Fleet    string `json:"fleet"`
	Key      string `json:"key"`
	TS       int64  `json:"ts"`
	Nonce    string `json:"nonce"`
	To       string `json:"to"`
	Stream   string `json:"stream"`
	Sig      string `json:"sig"`
	Grant    string `json:"grant"`
	GrantSig string `json:"grant_sig"`
}

func signedBytes(h *Hello) string {
	return fmt.Sprintf("covey-relay/1\n%s\n%s\n%s\n%d\n%s\n%s\n%s", h.Role, h.Relay, h.Fleet, h.TS, h.Nonce, h.To, h.Stream)
}

type verified struct {
	role role
	id   string
	key  ed25519.PublicKey
}

// verifyHello checks the hello's form, freshness and signature; replay and policy are the
// caller's. The error is the code sent back ("bad_request" or "auth").
func verifyHello(h *Hello, relay string, nowMS int64) (verified, string) {
	if h.V != 1 || h.Relay != relay || !IsDeviceID(h.Fleet) {
		return verified{}, "bad_request"
	}
	var r role
	switch {
	case h.Role == "control":
		r = roleControl
	case h.Role == "query":
		r = roleQuery
	case h.Role == "park":
		r = rolePark
	case h.Role == "dial" && IsDeviceID(h.To):
		r = roleDial
	case h.Role == "accept" && isStreamID(h.Stream):
		r = roleAccept
	default:
		return verified{}, "bad_request"
	}
	if d := h.TS - nowMS; d > clockSkewMS || d < -clockSkewMS {
		return verified{}, "auth"
	}
	if _, ok := hexN(h.Nonce, 16); !ok {
		return verified{}, "auth"
	}
	key, ok := hexN(h.Key, 32)
	if !ok {
		return verified{}, "auth"
	}
	sig, ok := hexN(h.Sig, 64)
	if !ok || !ed25519.Verify(key, []byte(signedBytes(h)), sig) {
		return verified{}, "auth"
	}
	return verified{role: r, id: DeviceID(key), key: key}, ""
}

// verifyGrant checks an owner-signed join pass: {"v":1,"kind":"join","fleet":F,"expires":UNIX_MS}.
func verifyGrant(docB64, sigHex string, ownerKey ed25519.PublicKey, fleet string, nowMS int64) bool {
	doc, err := base64.StdEncoding.DecodeString(docB64)
	if err != nil || len(doc) > 1024 {
		return false
	}
	sig, ok := hexN(sigHex, 64)
	if !ok || !ed25519.Verify(ownerKey, doc, sig) {
		return false
	}
	var g struct {
		V       int    `json:"v"`
		Kind    string `json:"kind"`
		Fleet   string `json:"fleet"`
		Expires int64  `json:"expires"`
	}
	if json.Unmarshal(doc, &g) != nil {
		return false
	}
	return g.V == 1 && g.Kind == "join" && g.Fleet == fleet && g.Expires > nowMS && g.Expires-nowMS <= maxGrantMS
}

// DevicePolicy is one device's rights.
type DevicePolicy struct {
	Listen bool     `json:"listen"`
	See    []string `json:"see"`
	Dial   []string `json:"dial"`
}

// Policy is the owner-signed fleet policy.
type Policy struct {
	V       int                     `json:"v"`
	Fleet   string                  `json:"fleet"`
	Epoch   uint64                  `json:"epoch"`
	Owners  []string                `json:"owners"`
	Devices map[string]DevicePolicy `json:"devices"`
}

// emptyPolicy is the policy before the owner pushes one: only the owner may connect.
func emptyPolicy(fleet string) *Policy {
	return &Policy{V: 1, Fleet: fleet, Devices: map[string]DevicePolicy{}}
}

// IsOwner: owners are the fleet's first owner until a policy names others.
func (p *Policy) IsOwner(id string) bool {
	if len(p.Owners) == 0 {
		return id == p.Fleet
	}
	for _, o := range p.Owners {
		if o == id {
			return true
		}
	}
	return false
}

func mayReplace(current *Policy, fleet, signer string) bool {
	if current == nil {
		return signer == fleet
	}
	return current.IsOwner(signer)
}

func (p *Policy) rights(id string) (DevicePolicy, bool) {
	if p.IsOwner(id) {
		return DevicePolicy{Listen: true, See: []string{"*"}, Dial: []string{"*"}}, true
	}
	d, ok := p.Devices[id]
	return d, ok
}

func (p *Policy) member(id string) bool {
	if p.IsOwner(id) {
		return true
	}
	_, ok := p.Devices[id]
	return ok
}

func matches(list []string, target string) bool {
	for _, e := range list {
		if e == "*" || e == target {
			return true
		}
	}
	return false
}

func (p *Policy) canSee(from, to string) bool {
	if from == to || !p.member(to) {
		return false
	}
	r, ok := p.rights(from)
	return ok && matches(r.See, to)
}

func (p *Policy) canDial(from, to string) bool {
	if from == to {
		return false
	}
	t, ok := p.rights(to)
	if !ok || !t.Listen {
		return false
	}
	r, ok := p.rights(from)
	return ok && matches(r.Dial, to)
}

// ownersOf returns the owners a policy names, or just the fleet's first owner for older policies.
func (p *Policy) ownersOf() []string {
	if len(p.Owners) == 0 {
		return []string{p.Fleet}
	}
	return p.Owners
}

var errPolicy = errors.New("policy")

// verifyPolicy checks a policy document's signature and shape; whether the signer may
// replace the current policy is the caller's decision (mayReplace).
func verifyPolicy(doc []byte, sigHex string, key ed25519.PublicKey, fleet string) (*Policy, error) {
	if len(doc) > maxPolicy || len(key) != ed25519.PublicKeySize {
		return nil, errPolicy
	}
	sig, ok := hexN(sigHex, 64)
	if !ok || !ed25519.Verify(key, doc, sig) {
		return nil, errPolicy
	}
	var p Policy
	if json.Unmarshal(doc, &p) != nil || p.V != 1 || p.Fleet != fleet || len(p.Devices) > maxPolicyIDs {
		return nil, errPolicy
	}
	if p.Devices == nil {
		p.Devices = map[string]DevicePolicy{}
	}
	if len(p.Owners) > maxOwners {
		return nil, errPolicy
	}
	seen := map[string]bool{}
	for _, o := range p.Owners {
		if !IsDeviceID(o) || seen[o] {
			return nil, errPolicy
		}
		seen[o] = true
	}
	// The signer must stay an owner, so a policy can never lock every owner out.
	if !p.IsOwner(DeviceID(key)) {
		return nil, errPolicy
	}
	okList := func(l []string) bool {
		if len(l) > maxPolicyIDs {
			return false
		}
		for _, e := range l {
			if e != "*" && !IsDeviceID(e) {
				return false
			}
		}
		return true
	}
	for id, d := range p.Devices {
		if !IsDeviceID(id) || !okList(d.See) || !okList(d.Dial) {
			return nil, errPolicy
		}
		if d.See == nil {
			d.See = []string{}
		}
		if d.Dial == nil {
			d.Dial = []string{}
		}
		p.Devices[id] = d
	}
	return &p, nil
}
