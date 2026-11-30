package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/subtle"
	"encoding/binary"
	"errors"
)

// The Go standard library has no AES-SIV or AES key wrap, which the
// Cryptomator format requires. Both are small constructions over crypto/aes.

func dbl(b *[16]byte) {
	carry := b[0] >> 7
	for i := 0; i < 15; i++ {
		b[i] = b[i]<<1 | b[i+1]>>7
	}
	b[15] = b[15]<<1 ^ (0x87 & -carry)
}

// cmac computes AES-CMAC (RFC 4493).
func cmac(block cipher.Block, msg []byte) [16]byte {
	var k1, k2, x [16]byte
	block.Encrypt(k1[:], k1[:])
	dbl(&k1)
	k2 = k1
	dbl(&k2)
	n := len(msg)
	full := n > 0 && n%16 == 0
	blocks := (n + 15) / 16
	if blocks == 0 {
		blocks = 1
	}
	for i := 0; i < blocks-1; i++ {
		subtle.XORBytes(x[:], x[:], msg[i*16:(i+1)*16])
		block.Encrypt(x[:], x[:])
	}
	var last [16]byte
	tail := msg[(blocks-1)*16:]
	if full {
		subtle.XORBytes(last[:], tail, k1[:])
	} else {
		copy(last[:], tail)
		last[len(tail)] = 0x80
		subtle.XORBytes(last[:], last[:], k2[:])
	}
	subtle.XORBytes(x[:], x[:], last[:])
	block.Encrypt(x[:], x[:])
	return x
}

// s2v is the RFC 5297 string-to-vector function; strings holds AD..., plaintext.
func s2v(block cipher.Block, strings ...[]byte) [16]byte {
	d := cmac(block, make([]byte, 16))
	for _, s := range strings[:len(strings)-1] {
		dbl(&d)
		m := cmac(block, s)
		subtle.XORBytes(d[:], d[:], m[:])
	}
	last := strings[len(strings)-1]
	var t []byte
	if len(last) >= 16 {
		t = append([]byte(nil), last...)
		subtle.XORBytes(t[len(t)-16:], t[len(t)-16:], d[:])
	} else {
		dbl(&d)
		var padded [16]byte
		copy(padded[:], last)
		padded[len(last)] = 0x80
		subtle.XORBytes(padded[:], padded[:], d[:])
		t = padded[:]
	}
	return cmac(block, t)
}

// sivKeys holds AES-SIV keys in Cryptomator order: CTR (encryption) and S2V (MAC).
type sivKeys struct{ ctr, mac cipher.Block }

func newSIV(ctrKey, macKey []byte) (*sivKeys, error) {
	ctr, err := aes.NewCipher(ctrKey)
	if err != nil {
		return nil, err
	}
	mac, err := aes.NewCipher(macKey)
	if err != nil {
		return nil, err
	}
	return &sivKeys{ctr: ctr, mac: mac}, nil
}

func (k *sivKeys) ctrStream(v [16]byte, dst, src []byte) {
	q := v
	q[8] &= 0x7f
	q[12] &= 0x7f
	cipher.NewCTR(k.ctr, q[:]).XORKeyStream(dst, src)
}

func (k *sivKeys) seal(plaintext []byte, ad ...[]byte) []byte {
	v := s2v(k.mac, append(ad, plaintext)...)
	out := make([]byte, 16+len(plaintext))
	copy(out, v[:])
	k.ctrStream(v, out[16:], plaintext)
	return out
}

var errAuth = errors.New("vault data failed authentication")

func (k *sivKeys) open(ciphertext []byte, ad ...[]byte) ([]byte, error) {
	if len(ciphertext) < 16 {
		return nil, errAuth
	}
	var v [16]byte
	copy(v[:], ciphertext)
	plaintext := make([]byte, len(ciphertext)-16)
	k.ctrStream(v, plaintext, ciphertext[16:])
	check := s2v(k.mac, append(ad, plaintext)...)
	if subtle.ConstantTimeCompare(check[:], v[:]) != 1 {
		return nil, errAuth
	}
	return plaintext, nil
}

var wrapIV = [8]byte{0xa6, 0xa6, 0xa6, 0xa6, 0xa6, 0xa6, 0xa6, 0xa6}

// keyWrap implements RFC 3394 AES key wrap.
func keyWrap(kek, key []byte) ([]byte, error) {
	if len(key)%8 != 0 || len(key) < 16 {
		return nil, errors.New("key wrap needs a multiple of 64 bits")
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, err
	}
	n := len(key) / 8
	r := make([]byte, len(key))
	copy(r, key)
	var b [16]byte
	a := wrapIV
	for j := 0; j < 6; j++ {
		for i := 0; i < n; i++ {
			copy(b[:8], a[:])
			copy(b[8:], r[i*8:i*8+8])
			block.Encrypt(b[:], b[:])
			t := uint64(n*j + i + 1)
			binary.BigEndian.PutUint64(a[:], binary.BigEndian.Uint64(b[:8])^t)
			copy(r[i*8:], b[8:])
		}
	}
	return append(a[:], r...), nil
}

func keyUnwrap(kek, wrapped []byte) ([]byte, error) {
	if len(wrapped)%8 != 0 || len(wrapped) < 24 {
		return nil, errAuth
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, err
	}
	n := len(wrapped)/8 - 1
	var a [8]byte
	copy(a[:], wrapped[:8])
	r := make([]byte, n*8)
	copy(r, wrapped[8:])
	var b [16]byte
	for j := 5; j >= 0; j-- {
		for i := n - 1; i >= 0; i-- {
			t := uint64(n*j + i + 1)
			binary.BigEndian.PutUint64(b[:8], binary.BigEndian.Uint64(a[:])^t)
			copy(b[8:], r[i*8:i*8+8])
			block.Decrypt(b[:], b[:])
			copy(a[:], b[:8])
			copy(r[i*8:], b[8:])
		}
	}
	if subtle.ConstantTimeCompare(a[:], wrapIV[:]) != 1 {
		return nil, errAuth
	}
	return r, nil
}
