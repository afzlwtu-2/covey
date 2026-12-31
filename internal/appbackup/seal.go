package appbackup

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/scrypt"
)

const (
	magic        = "COVEYBK1"
	chunkSize    = 1 << 20
	finalFlag    = 1 << 31
	scryptLogN   = 15
	scryptR      = 8
	scryptP      = 1
	saltLen      = 16
	prefixLen    = 4
	headerLen    = len(magic) + 3 + saltLen + prefixLen
	MinPassphase = 8
)

var ErrWrongPassphrase = errors.New("wrong passphrase, or the backup is damaged")

func deriveKey(passphrase string, salt []byte, logN, r, p int) (cipher.AEAD, error) {
	key, err := scrypt.Key([]byte(passphrase), salt, 1<<logN, r, p, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	clear(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// sealWriter encrypts a stream in authenticated chunks. The last chunk is
// marked in its authenticated data, so a truncated file never decrypts.
type sealWriter struct {
	w       io.Writer
	aead    cipher.AEAD
	header  []byte
	prefix  []byte
	counter uint64
	buf     []byte
	closed  bool
}

func newSealWriter(w io.Writer, passphrase string) (*sealWriter, error) {
	if len([]rune(passphrase)) < MinPassphase {
		return nil, fmt.Errorf("use a passphrase of at least %d characters", MinPassphase)
	}
	header := make([]byte, 0, headerLen)
	header = append(header, magic...)
	header = append(header, scryptLogN, scryptR, scryptP)
	random := make([]byte, saltLen+prefixLen)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	header = append(header, random...)
	aead, err := deriveKey(passphrase, random[:saltLen], scryptLogN, scryptR, scryptP)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(header); err != nil {
		return nil, err
	}
	return &sealWriter{w: w, aead: aead, header: header, prefix: random[saltLen:], buf: make([]byte, 0, chunkSize)}, nil
}

func (s *sealWriter) nonce() []byte {
	n := make([]byte, 12)
	copy(n, s.prefix)
	binary.BigEndian.PutUint64(n[4:], s.counter)
	s.counter++
	return n
}

func (s *sealWriter) flush(final bool) error {
	flag := byte(0)
	length := uint32(len(s.buf))
	if final {
		flag = 1
		length |= finalFlag
	}
	ad := append(append([]byte{}, s.header...), flag)
	sealed := s.aead.Seal(nil, s.nonce(), s.buf, ad)
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], length)
	if _, err := s.w.Write(size[:]); err != nil {
		return err
	}
	_, err := s.w.Write(sealed)
	s.buf = s.buf[:0]
	return err
}

func (s *sealWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		room := chunkSize - len(s.buf)
		n := min(room, len(p))
		s.buf = append(s.buf, p[:n]...)
		p, written = p[n:], written+n
		if len(s.buf) == chunkSize {
			if err := s.flush(false); err != nil {
				return written, err
			}
		}
	}
	return written, nil
}

func (s *sealWriter) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.flush(true)
}

type openReader struct {
	r       io.Reader
	aead    cipher.AEAD
	header  []byte
	prefix  []byte
	counter uint64
	buf     *bytes.Reader
	final   bool
	first   bool
}

func newOpenReader(r io.Reader, passphrase string) (*openReader, error) {
	header := make([]byte, headerLen)
	if _, err := io.ReadFull(r, header); err != nil || string(header[:len(magic)]) != magic {
		return nil, ErrNotBackup
	}
	logN, rr, p := int(header[len(magic)]), int(header[len(magic)+1]), int(header[len(magic)+2])
	if logN < 10 || logN > 20 || rr < 1 || rr > 16 || p < 1 || p > 4 {
		return nil, ErrNotBackup
	}
	salt := header[len(magic)+3 : len(magic)+3+saltLen]
	aead, err := deriveKey(passphrase, salt, logN, rr, p)
	if err != nil {
		return nil, err
	}
	return &openReader{r: r, aead: aead, header: header, prefix: header[headerLen-prefixLen:], buf: bytes.NewReader(nil), first: true}, nil
}

func (o *openReader) Read(p []byte) (int, error) {
	for o.buf.Len() == 0 {
		if o.final {
			return 0, io.EOF
		}
		var size [4]byte
		if _, err := io.ReadFull(o.r, size[:]); err != nil {
			return 0, errors.New("the backup is incomplete")
		}
		length := binary.BigEndian.Uint32(size[:])
		final := length&finalFlag != 0
		length &^= finalFlag
		if length > chunkSize {
			return 0, ErrNotBackup
		}
		sealed := make([]byte, int(length)+o.aead.Overhead())
		if _, err := io.ReadFull(o.r, sealed); err != nil {
			return 0, errors.New("the backup is incomplete")
		}
		nonce := make([]byte, 12)
		copy(nonce, o.prefix)
		binary.BigEndian.PutUint64(nonce[4:], o.counter)
		o.counter++
		flag := byte(0)
		if final {
			flag = 1
		}
		plain, err := o.aead.Open(sealed[:0], nonce, sealed, append(append([]byte{}, o.header...), flag))
		if err != nil {
			if o.first {
				return 0, ErrWrongPassphrase
			}
			return 0, errors.New("the backup is damaged")
		}
		o.first = false
		if final {
			o.final = true
			// Nothing may follow the final chunk.
			var extra [1]byte
			if n, _ := o.r.Read(extra[:]); n != 0 {
				return 0, errors.New("unexpected data after the backup")
			}
		}
		o.buf = bytes.NewReader(plain)
	}
	return o.buf.Read(p)
}

// SealBytes encrypts a small export (such as agent sign-ins) under the owner's passphrase.
func SealBytes(plain []byte, passphrase string) ([]byte, error) {
	var out bytes.Buffer
	w, err := newSealWriter(&out, passphrase)
	if err != nil {
		return nil, err
	}
	if _, err = w.Write(plain); err != nil {
		return nil, err
	}
	if err = w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// OpenBytes decrypts what SealBytes made.
func OpenBytes(sealed []byte, passphrase string) ([]byte, error) {
	r, err := newOpenReader(bytes.NewReader(sealed), passphrase)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}
