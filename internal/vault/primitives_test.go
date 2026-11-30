package vault

import (
	"bytes"
	"crypto/aes"
	"encoding/hex"
	"strings"
	"testing"
)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCMACRFC4493(t *testing.T) {
	block, _ := aes.NewCipher(unhex(t, "2b7e1516 28aed2a6 abf71588 09cf4f3c"))
	for msg, want := range map[string]string{
		"":                                    "bb1d6929 e9593728 7fa37d12 9b756746",
		"6bc1bee2 2e409f96 e93d7e11 7393172a": "070a16b4 6b4d4144 f79bdd9d d04a287c",
		"6bc1bee2 2e409f96 e93d7e11 7393172a ae2d8a57 1e03ac9c 9eb76fac 45af8e51 30c81c46 a35ce411": "dfa66747 de9ae630 30ca3261 1497c827",
	} {
		got := cmac(block, unhex(t, msg))
		if !bytes.Equal(got[:], unhex(t, want)) {
			t.Errorf("CMAC(%s) = %x", msg, got)
		}
	}
}

func TestAESSIVRFC5297(t *testing.T) {
	// RFC 5297 A.1: key = K1 (S2V) || K2 (CTR).
	key := unhex(t, "fffefdfc fbfaf9f8 f7f6f5f4 f3f2f1f0 f0f1f2f3 f4f5f6f7 f8f9fafb fcfdfeff")
	siv, err := newSIV(key[16:], key[:16])
	if err != nil {
		t.Fatal(err)
	}
	ad := unhex(t, "10111213 14151617 18191a1b 1c1d1e1f 20212223 24252627")
	plaintext := unhex(t, "11223344 55667788 99aabbcc ddee")
	want := unhex(t, "85632d07 c6e8f37f 950acd32 0a2ecc93 40c02b96 90c4dc04 daef7f6a fe5c")
	got := siv.seal(plaintext, ad)
	if !bytes.Equal(got, want) {
		t.Fatalf("SIV = %x", got)
	}
	opened, err := siv.open(got, ad)
	if err != nil || !bytes.Equal(opened, plaintext) {
		t.Fatalf("open: %v %x", err, opened)
	}
	got[20] ^= 1
	if _, err := siv.open(got, ad); err == nil {
		t.Fatal("tampered SIV accepted")
	}

	// RFC 5297 A.2: two associated data strings and a nonce.
	key = unhex(t, "7f7e7d7c 7b7a7978 77767574 73727170 40414243 44454647 48494a4b 4c4d4e4f")
	siv, _ = newSIV(key[16:], key[:16])
	got = siv.seal(
		unhex(t, "74686973 20697320 736f6d65 20706c61 696e7465 78742074 6f20656e 63727970 74207573 696e6720 5349562d 414553"),
		unhex(t, "00112233 44556677 8899aabb ccddeeff deaddada deaddada ffeeddcc bbaa9988 77665544 33221100"),
		unhex(t, "10203040 50607080 90a0"),
		unhex(t, "09f91102 9d74e35b d84156c5 635688c0"),
	)
	want = unhex(t, "7bdb6e3b 432667eb 06f4d14b ff2fbd0f cb900f2f ddbe4043 26601965 c889bf17 dba77ceb 094fa663 b7a3f748 ba8af829 ea64ad54 4a272e9c 485b62a3 fd5c0d")
	if !bytes.Equal(got, want) {
		t.Fatalf("SIV A.2 = %x", got)
	}
}

func TestKeyWrapRFC3394(t *testing.T) {
	kek := unhex(t, "00010203 04050607 08090A0B 0C0D0E0F 10111213 14151617 18191A1B 1C1D1E1F")
	key := unhex(t, "00112233 44556677 8899AABB CCDDEEFF 00010203 04050607 08090A0B 0C0D0E0F")
	want := unhex(t, "28C9F404 C4B810F4 CBCCB35C FB87F826 3F5786E2 D80ED326 CBC7F0E7 1A99F43B FB988B9B 7A02DD21")
	got, err := keyWrap(kek, key)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("wrap = %x %v", got, err)
	}
	back, err := keyUnwrap(kek, got)
	if err != nil || !bytes.Equal(back, key) {
		t.Fatalf("unwrap = %x %v", back, err)
	}
	got[3] ^= 1
	if _, err := keyUnwrap(kek, got); err == nil {
		t.Fatal("tampered wrap accepted")
	}
}
