// Package vault implements encrypted folders in the Cryptomator vault format 8
// (cipher combo SIV_GCM), so vaults can be synced through any cloud folder and
// opened with Cryptomator-compatible clients.
//
// Layout: vault.cryptomator (HS256 JWT config), masterkey.cryptomator
// (scrypt-wrapped keys) and d/XX/YYYY... content directories. Names use AES-SIV
// with the parent directory ID as associated data. Content uses a 68-byte
// AES-GCM header and 32 KiB AES-GCM chunks.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"strings"

	"golang.org/x/crypto/scrypt"
)

const (
	ConfigName          = "vault.cryptomator"
	MasterkeyName       = "masterkey.cryptomator"
	DataDir             = "d"
	vaultFormat         = 8
	masterkeyVersion    = 999
	cipherCombo         = "SIV_GCM"
	shorteningThreshold = 220
	scryptCost          = 1 << 15
	scryptBlockSize     = 8
	KeyLen              = 64
	minPassphrase       = 8
)

var (
	ErrWrongPassphrase = errors.New("wrong vault passphrase")
	ErrUnsupported     = errors.New("unsupported vault format; DeviceBridge opens Cryptomator vault format 8 (SIV_GCM)")
)

// Keys holds the 256-bit encryption and MAC master keys.
type Keys struct {
	Enc, Mac []byte
	siv      *sivKeys
	gcm      cipher.AEAD
}

func NewKeys(raw []byte) (*Keys, error) {
	if len(raw) != KeyLen {
		return nil, errors.New("vault key must be 64 bytes")
	}
	k := &Keys{Enc: append([]byte(nil), raw[:32]...), Mac: append([]byte(nil), raw[32:]...)}
	var err error
	if k.siv, err = newSIV(k.Enc, k.Mac); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k.Enc)
	if err != nil {
		return nil, err
	}
	if k.gcm, err = cipher.NewGCM(block); err != nil {
		return nil, err
	}
	return k, nil
}

func (k *Keys) Raw() []byte { return append(append([]byte(nil), k.Enc...), k.Mac...) }

// Wipe clears key material held by this value.
func (k *Keys) Wipe() {
	clear(k.Enc)
	clear(k.Mac)
}

type masterkeyFile struct {
	Version          int    `json:"version"`
	ScryptSalt       string `json:"scryptSalt"`
	ScryptCostParam  int    `json:"scryptCostParam"`
	ScryptBlockSize  int    `json:"scryptBlockSize"`
	PrimaryMasterKey string `json:"primaryMasterKey"`
	HmacMasterKey    string `json:"hmacMasterKey"`
	VersionMac       string `json:"versionMac"`
}

func versionMac(mac []byte, version int) []byte {
	h := hmac.New(sha256.New, mac)
	var v [4]byte
	binary.BigEndian.PutUint32(v[:], uint32(version))
	h.Write(v[:])
	return h.Sum(nil)
}

func kek(passphrase string, salt []byte, cost, blockSize int) ([]byte, error) {
	if cost < 1<<14 || cost > 1<<20 || cost&(cost-1) != 0 || blockSize < 1 || blockSize > 32 {
		return nil, ErrUnsupported
	}
	return scrypt.Key([]byte(passphrase), salt, cost, blockSize, 1, 32)
}

func sealMasterkey(keys *Keys, passphrase string, minimum int) ([]byte, error) {
	if len([]rune(passphrase)) < minimum {
		return nil, fmt.Errorf("use a passphrase of at least %d characters", minimum)
	}
	salt := make([]byte, 8)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	wrappingKey, err := kek(passphrase, salt, scryptCost, scryptBlockSize)
	if err != nil {
		return nil, err
	}
	defer clear(wrappingKey)
	enc, err := keyWrap(wrappingKey, keys.Enc)
	if err != nil {
		return nil, err
	}
	mac, err := keyWrap(wrappingKey, keys.Mac)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(masterkeyFile{
		Version: masterkeyVersion, ScryptSalt: base64.StdEncoding.EncodeToString(salt),
		ScryptCostParam: scryptCost, ScryptBlockSize: scryptBlockSize,
		PrimaryMasterKey: base64.StdEncoding.EncodeToString(enc),
		HmacMasterKey:    base64.StdEncoding.EncodeToString(mac),
		VersionMac:       base64.StdEncoding.EncodeToString(versionMac(keys.Mac, masterkeyVersion)),
	}, "", "  ")
}

func openMasterkey(raw []byte, passphrase string) (*Keys, error) {
	var f masterkeyFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("masterkey file is unreadable: %w", err)
	}
	if f.Version != masterkeyVersion {
		return nil, ErrUnsupported
	}
	salt, err1 := base64.StdEncoding.DecodeString(f.ScryptSalt)
	encWrapped, err2 := base64.StdEncoding.DecodeString(f.PrimaryMasterKey)
	macWrapped, err3 := base64.StdEncoding.DecodeString(f.HmacMasterKey)
	if err := errors.Join(err1, err2, err3); err != nil {
		return nil, fmt.Errorf("masterkey file is unreadable: %w", err)
	}
	wrappingKey, err := kek(passphrase, salt, f.ScryptCostParam, f.ScryptBlockSize)
	if err != nil {
		return nil, err
	}
	defer clear(wrappingKey)
	enc, err := keyUnwrap(wrappingKey, encWrapped)
	if err != nil {
		return nil, ErrWrongPassphrase
	}
	mac, err := keyUnwrap(wrappingKey, macWrapped)
	if err != nil || len(enc) != 32 || len(mac) != 32 {
		return nil, ErrWrongPassphrase
	}
	if f.VersionMac != "" {
		want, err := base64.StdEncoding.DecodeString(f.VersionMac)
		if err != nil || !hmac.Equal(want, versionMac(mac, f.Version)) {
			return nil, errors.New("masterkey file version check failed")
		}
	}
	return NewKeys(append(enc, mac...))
}

type jwtHeader struct {
	Kid string `json:"kid"`
	Typ string `json:"typ"`
	Alg string `json:"alg"`
}

type vaultClaims struct {
	Jti                 string `json:"jti"`
	Format              int    `json:"format"`
	CipherCombo         string `json:"cipherCombo"`
	ShorteningThreshold int    `json:"shorteningThreshold"`
}

var b64url = base64.RawURLEncoding

func signConfig(keys *Keys) ([]byte, error) {
	header, _ := json.Marshal(jwtHeader{Kid: "masterkeyfile:" + MasterkeyName, Typ: "JWT", Alg: "HS256"})
	claims, _ := json.Marshal(vaultClaims{Jti: newUUID(), Format: vaultFormat, CipherCombo: cipherCombo, ShorteningThreshold: shorteningThreshold})
	signing := b64url.EncodeToString(header) + "." + b64url.EncodeToString(claims)
	h := hmac.New(sha256.New, keys.Raw())
	h.Write([]byte(signing))
	return []byte(signing + "." + b64url.EncodeToString(h.Sum(nil))), nil
}

// parseConfig reads the unverified header so callers can locate the key, then
// verifyConfig checks the signature and supported parameters.
func parseConfig(raw []byte) (jwtHeader, vaultClaims, string, []byte, error) {
	parts := strings.Split(strings.TrimSpace(string(raw)), ".")
	var header jwtHeader
	var claims vaultClaims
	if len(parts) != 3 {
		return header, claims, "", nil, ErrUnsupported
	}
	hb, err1 := b64url.DecodeString(parts[0])
	cb, err2 := b64url.DecodeString(parts[1])
	sig, err3 := b64url.DecodeString(parts[2])
	if errors.Join(err1, err2, err3) != nil || json.Unmarshal(hb, &header) != nil || json.Unmarshal(cb, &claims) != nil {
		return header, claims, "", nil, ErrUnsupported
	}
	return header, claims, parts[0] + "." + parts[1], sig, nil
}

func verifyConfig(raw []byte, keys *Keys) (vaultClaims, error) {
	header, claims, signing, sig, err := parseConfig(raw)
	if err != nil {
		return claims, err
	}
	hashes := map[string]func() hash.Hash{"HS256": sha256.New, "HS384": sha512.New384, "HS512": sha512.New}
	newHash, ok := hashes[header.Alg]
	if !ok {
		return claims, ErrUnsupported
	}
	mac := hmac.New(newHash, keys.Raw())
	mac.Write([]byte(signing))
	if !hmac.Equal(mac.Sum(nil), sig) {
		return claims, errors.New("vault configuration signature does not match this masterkey")
	}
	if claims.Format != vaultFormat || claims.CipherCombo != cipherCombo {
		return claims, ErrUnsupported
	}
	if claims.ShorteningThreshold <= 0 {
		claims.ShorteningThreshold = shorteningThreshold
	}
	return claims, nil
}

func newUUID() string {
	var u [16]byte
	if _, err := rand.Read(u[:]); err != nil {
		panic(err)
	}
	u[6] = u[6]&0x0f | 0x40
	u[8] = u[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}

// dirPath returns the content directory for a directory ID, e.g. d/AB/CDEF...
func (k *Keys) dirPath(dirID string) string {
	sum := sha1.Sum(k.siv.seal([]byte(dirID)))
	hash := base32.StdEncoding.EncodeToString(sum[:])
	return DataDir + "/" + hash[:2] + "/" + hash[2:]
}

func (k *Keys) encryptName(name, dirID string) string {
	return base64.URLEncoding.EncodeToString(k.siv.seal([]byte(name), []byte(dirID))) + ".c9r"
}

func (k *Keys) decryptName(encrypted, dirID string) (string, error) {
	body, ok := strings.CutSuffix(encrypted, ".c9r")
	if !ok {
		return "", errAuth
	}
	raw, err := base64.URLEncoding.DecodeString(body)
	if err != nil {
		return "", errAuth
	}
	plain, err := k.siv.open(raw, []byte(dirID))
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// shortName returns the .c9s node name used when an encrypted name is too long.
func shortName(encrypted string) string {
	sum := sha1.Sum([]byte(encrypted))
	return base64.URLEncoding.EncodeToString(sum[:]) + ".c9s"
}
