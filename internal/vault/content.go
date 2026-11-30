package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"io"
)

const (
	headerNonce   = 12
	headerSize    = headerNonce + 40 + 16
	chunkPlain    = 32 << 10
	chunkOverhead = 12 + 16
	chunkCipher   = chunkPlain + chunkOverhead
)

// CleartextSize derives the plaintext length from a ciphertext file length.
func CleartextSize(ciphertext int64) (int64, error) {
	if ciphertext < headerSize {
		return 0, errAuth
	}
	body := ciphertext - headerSize
	full, rest := body/chunkCipher, body%chunkCipher
	if rest > 0 && rest <= chunkOverhead {
		return 0, errAuth
	}
	size := full * chunkPlain
	if rest > 0 {
		size += rest - chunkOverhead
	}
	return size, nil
}

func chunkAAD(index uint64, nonce []byte) []byte {
	aad := make([]byte, 8+len(nonce))
	binary.BigEndian.PutUint64(aad, index)
	copy(aad[8:], nonce)
	return aad
}

// EncryptContent writes a header and authenticated chunks for src to dst.
func (k *Keys) EncryptContent(dst io.Writer, src io.Reader) (int64, error) {
	nonce := make([]byte, headerNonce)
	contentKey := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return 0, err
	}
	if _, err := rand.Read(contentKey); err != nil {
		return 0, err
	}
	defer clear(contentKey)
	payload := make([]byte, 40)
	for i := 0; i < 8; i++ {
		payload[i] = 0xff
	}
	copy(payload[8:], contentKey)
	defer clear(payload)
	header := k.gcm.Seal(append([]byte(nil), nonce...), nonce, payload, nil)
	if _, err := dst.Write(header); err != nil {
		return 0, err
	}
	block, err := aes.NewCipher(contentKey)
	if err != nil {
		return 0, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return 0, err
	}
	plain := make([]byte, chunkPlain)
	out := make([]byte, 0, chunkCipher)
	chunkNonce := make([]byte, 12)
	var total int64
	for index := uint64(0); ; index++ {
		n, err := io.ReadFull(src, plain)
		if n > 0 {
			if _, rerr := rand.Read(chunkNonce); rerr != nil {
				return total, rerr
			}
			out = append(out[:0], chunkNonce...)
			out = gcm.Seal(out, chunkNonce, plain[:n], chunkAAD(index, nonce))
			if _, werr := dst.Write(out); werr != nil {
				return total, werr
			}
			total += int64(n)
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}

// openHeader authenticates a file header and returns its content cipher and nonce.
func (k *Keys) openHeader(header []byte) (cipher.AEAD, []byte, error) {
	if len(header) != headerSize {
		return nil, nil, errAuth
	}
	nonce := header[:headerNonce]
	payload, err := k.gcm.Open(nil, nonce, header[headerNonce:], nil)
	if err != nil || len(payload) != 40 {
		return nil, nil, errAuth
	}
	defer clear(payload)
	reserved := []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	if subtle.ConstantTimeCompare(payload[:8], reserved) != 1 {
		return nil, nil, errAuth
	}
	block, err := aes.NewCipher(payload[8:])
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	return gcm, append([]byte(nil), nonce...), nil
}

// DecryptContent authenticates every chunk before writing its plaintext.
func (k *Keys) DecryptContent(dst io.Writer, src io.Reader) (int64, error) {
	header := make([]byte, headerSize)
	if _, err := io.ReadFull(src, header); err != nil {
		return 0, errAuth
	}
	gcm, nonce, err := k.openHeader(header)
	if err != nil {
		return 0, err
	}
	in := make([]byte, chunkCipher)
	plain := make([]byte, 0, chunkPlain)
	var total int64
	for index := uint64(0); ; index++ {
		n, err := io.ReadFull(src, in)
		if n > 0 {
			if n <= chunkOverhead {
				return total, errAuth
			}
			plain, err = gcm.Open(plain[:0], in[:12], in[12:n], chunkAAD(index, nonce))
			if err != nil {
				return total, errAuth
			}
			if _, werr := dst.Write(plain); werr != nil {
				return total, werr
			}
			total += int64(len(plain))
			if n < chunkCipher {
				return total, nil
			}
			continue
		}
		if err == io.EOF {
			return total, nil
		}
		if err == io.ErrUnexpectedEOF {
			return total, errAuth
		}
		if err != nil {
			return total, err
		}
	}
}
