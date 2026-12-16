// Ports of the Rust covey-relay protocol tests: device IDs, hello signatures, join passes, policy rules, owners and wake limits.
package relayserver

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func key(seed byte) ed25519.PrivateKey {
	s := make([]byte, ed25519.SeedSize)
	for i := range s {
		s[i] = seed
	}
	return ed25519.NewKeyFromSeed(s)
}

func pub(k ed25519.PrivateKey) ed25519.PublicKey { return k.Public().(ed25519.PublicKey) }
func idOf(k ed25519.PrivateKey) string           { return DeviceID(pub(k)) }

func TestDeviceIDMatchesGoFingerprint(t *testing.T) {
	spki, err := x509.MarshalPKIXPublicKey(pub(key(1)))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(spki)
	if got := DeviceID(pub(key(1))); got != hex.EncodeToString(sum[:]) || !IsDeviceID(got) {
		t.Fatalf("device ID %s", got)
	}
}

func hello(k ed25519.PrivateKey, role, to string, ts int64) *Hello {
	h := &Hello{V: 1, Role: role, Relay: "dxb", Fleet: idOf(key(9)), Key: hex.EncodeToString(pub(k)), TS: ts,
		Nonce: "00112233445566778899aabbccddeeff", To: to}
	h.Sig = hex.EncodeToString(ed25519.Sign(k, []byte(signedBytes(h))))
	return h
}

func TestHelloSignatureBindsRelayAndTime(t *testing.T) {
	k := key(2)
	h := hello(k, "control", "", 1_000_000)
	if _, code := verifyHello(h, "dxb", 1_000_000); code != "" {
		t.Fatal(code)
	}
	if _, code := verifyHello(h, "sin", 1_000_000); code != "bad_request" {
		t.Fatalf("other relay: %q", code)
	}
	if _, code := verifyHello(h, "dxb", 1_000_000+clockSkewMS+1); code != "auth" {
		t.Fatalf("old hello: %q", code)
	}
	forged := hello(k, "control", "", 1_000_000)
	forged.Role = "park"
	if _, code := verifyHello(forged, "dxb", 1_000_000); code != "auth" {
		t.Fatalf("forged role: %q", code)
	}
	if _, code := verifyHello(hello(k, "dial", "nothex", 1_000_000), "dxb", 1_000_000); code != "bad_request" {
		t.Fatalf("bad dial target: %q", code)
	}
}

func TestPolicyVisibilityAndDialRules(t *testing.T) {
	owner, trusted, limited, stranger := idOf(key(9)), idOf(key(3)), idOf(key(4)), idOf(key(5))
	all := []string{"*"}
	p := emptyPolicy(owner)
	p.Devices[owner] = DevicePolicy{Listen: true, See: all, Dial: all}
	p.Devices[trusted] = DevicePolicy{Listen: true, See: all, Dial: all}
	p.Devices[limited] = DevicePolicy{Listen: true, See: []string{owner}, Dial: []string{owner}}
	if !p.canSee(trusted, limited) || p.canSee(limited, trusted) {
		t.Fatal("visibility")
	}
	if !p.canDial(limited, owner) || p.canDial(limited, trusted) || !p.canDial(owner, limited) {
		t.Fatal("dial rules")
	}
	if p.member(stranger) || p.canDial(stranger, owner) || p.canSee(owner, stranger) {
		t.Fatal("stranger")
	}
}

func grant(k ed25519.PrivateKey, fleet string, expires int64) (string, string) {
	doc := fmt.Sprintf(`{"v":1,"kind":"join","fleet":"%s","expires":%d}`, fleet, expires)
	return base64.StdEncoding.EncodeToString([]byte(doc)), hex.EncodeToString(ed25519.Sign(k, []byte(doc)))
}

func TestJoinGrantIsOwnerSignedScopedAndShortLived(t *testing.T) {
	owner := key(9)
	fleet := idOf(owner)
	d, s := grant(owner, fleet, 2_000)
	if !verifyGrant(d, s, pub(owner), fleet, 1_000) {
		t.Fatal("valid pass refused")
	}
	if verifyGrant(d, s, pub(owner), fleet, 2_000) {
		t.Fatal("expired pass accepted")
	}
	if d, s := grant(key(8), fleet, 2_000); verifyGrant(d, s, pub(owner), fleet, 1_000) {
		t.Fatal("pass from another key accepted")
	}
	zero := "0000000000000000000000000000000000000000000000000000000000000000"
	if d, s := grant(owner, zero, 2_000); verifyGrant(d, s, pub(owner), fleet, 1_000) {
		t.Fatal("pass for another fleet accepted")
	}
	if d, s := grant(owner, fleet, 1_000+maxGrantMS+1); verifyGrant(d, s, pub(owner), fleet, 1_000) {
		t.Fatal("too long a pass accepted")
	}
}

func signed(k ed25519.PrivateKey, doc string) ([]byte, string) {
	return []byte(doc), hex.EncodeToString(ed25519.Sign(k, []byte(doc)))
}

func TestPolicyMustBeSignedByFleetOwner(t *testing.T) {
	owner := key(9)
	fleet := idOf(owner)
	doc, sig := signed(owner, fmt.Sprintf(`{"v":1,"fleet":"%s","epoch":7,"devices":{}}`, fleet))
	p, err := verifyPolicy(doc, sig, pub(owner), fleet)
	if err != nil || p.Epoch != 7 {
		t.Fatalf("%v %v", p, err)
	}
	_, bad := signed(key(8), string(doc))
	if _, err := verifyPolicy(doc, bad, pub(key(8)), fleet); err == nil {
		t.Fatal("stranger's policy accepted")
	}
	if _, err := verifyPolicy(doc, bad, pub(owner), fleet); err == nil {
		t.Fatal("wrong signature accepted")
	}
}

func TestSeveralOwnersReplaceEachOthersPolicy(t *testing.T) {
	a, b, c := key(1), key(2), key(3)
	fleet := idOf(a)
	doc, sig := signed(a, fmt.Sprintf(`{"v":1,"fleet":"%s","epoch":1,"owners":["%s","%s"],"devices":{}}`, fleet, idOf(a), idOf(b)))
	p1, err := verifyPolicy(doc, sig, pub(a), fleet)
	if err != nil || !p1.IsOwner(idOf(a)) || !p1.IsOwner(idOf(b)) || p1.IsOwner(idOf(c)) {
		t.Fatalf("%v", err)
	}
	if !p1.canDial(idOf(a), idOf(b)) || !p1.member(idOf(b)) {
		t.Fatal("owners see and dial everyone")
	}
	if !mayReplace(p1, fleet, idOf(b)) || mayReplace(p1, fleet, idOf(c)) {
		t.Fatal("who may replace")
	}
	doc, sig = signed(b, fmt.Sprintf(`{"v":1,"fleet":"%s","epoch":2,"owners":["%s"],"devices":{}}`, fleet, idOf(b)))
	p2, err := verifyPolicy(doc, sig, pub(b), fleet)
	if err != nil || p2.IsOwner(idOf(a)) || p2.member(idOf(a)) || mayReplace(p2, fleet, idOf(a)) {
		t.Fatalf("the first owner is a stranger now: %v", err)
	}
}

func TestPolicyCannotLockOutItsSignerOrRepeatOwners(t *testing.T) {
	a, b := key(1), key(2)
	fleet := idOf(a)
	doc, sig := signed(a, fmt.Sprintf(`{"v":1,"fleet":"%s","epoch":1,"owners":["%s"],"devices":{}}`, fleet, idOf(b)))
	if _, err := verifyPolicy(doc, sig, pub(a), fleet); err == nil {
		t.Fatal("signer locked out")
	}
	doc, sig = signed(a, fmt.Sprintf(`{"v":1,"fleet":"%s","epoch":1,"owners":["%s","%s"],"devices":{}}`, fleet, idOf(a), idOf(a)))
	if _, err := verifyPolicy(doc, sig, pub(a), fleet); err == nil {
		t.Fatal("repeated owner accepted")
	}
}

func TestWakeLimitsOnePerPairAndADailyCap(t *testing.T) {
	var l wakeLimits
	t0 := time.Now()
	if l.decide("f", "a", "p", t0) != decisionSend || l.decide("f", "a", "p", t0.Add(5*time.Second)) != decisionRecent {
		t.Fatal("one push per pair")
	}
	if l.decide("f", "b", "p", t0) != decisionSend || l.decide("f", "a", "p", t0.Add(pairGap)) != decisionSend {
		t.Fatal("other dialer or after the gap")
	}
	for i := 3; i < dailyLimit; i++ {
		l.decide("f", fmt.Sprint(i), "p", t0)
	}
	if l.decide("f", "z", "p", t0) != decisionLimited || l.decide("f", "z", "p", t0.Add(day)) != decisionSend {
		t.Fatal("daily cap")
	}
}

// A relay restarted from the Rust relay's state folder keeps its policy and push tokens.
func TestLoadsSavedPolicyAndTokens(t *testing.T) {
	owner, phone := key(9), key(3)
	fleet := idOf(owner)
	doc, sig := signed(owner, fmt.Sprintf(`{"v":1,"fleet":"%s","epoch":5,"devices":{"%s":{"listen":true,"see":["*"],"dial":["*"]}}}`, fleet, idOf(phone)))
	dir := t.TempDir()
	saved := fmt.Sprintf(`{"doc":"%s","sig":"%s","key":"%s"}`, base64.StdEncoding.EncodeToString(doc), sig, hex.EncodeToString(pub(owner)))
	token := "fcm-token-0123456789abcdef"
	_ = os.WriteFile(filepath.Join(dir, "policy-"+fleet+".json"), []byte(saved), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "push-"+fleet+".json"), []byte(fmt.Sprintf(`{"%s":"%s","%s":"%s"}`, idOf(phone), token, idOf(key(5)), token)), 0o600)
	s, err := New(Config{Name: "dxb", Fleets: []string{fleet}, StateDir: dir, Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	if s.policy(fleet).Epoch != 5 || s.tokenOf(fleet, idOf(phone)) != token || s.tokenOf(fleet, idOf(key(5))) != "" {
		t.Fatal("saved state not loaded, or a non-member's token kept")
	}
}
