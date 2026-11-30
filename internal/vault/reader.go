package vault

import (
	"crypto/cipher"
	"errors"
	"io"
	"os"
)

// FileReader decrypts a vault file on demand. Seeking reads and authenticates
// only the 32 KiB chunks that overlap each read, so media can stream without
// decrypting the whole file.
type FileReader struct {
	file  *os.File
	gcm   cipher.AEAD
	nonce []byte
	size  int64
	pos   int64
	chunk int64
	plain []byte
	buf   []byte
	Entry Entry
}

// OpenReader opens a vault file for random access.
func (v *Vault) OpenReader(p string) (*FileReader, error) {
	n, err := v.resolve(p)
	if err != nil {
		return nil, err
	}
	if n.kind != "file" {
		return nil, errors.New("not a vault file")
	}
	entry, err := v.entry(n, cleanPath(p))
	if err != nil {
		return nil, err
	}
	f, err := v.root.Open(n.payload())
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	size, err := CleartextSize(info.Size())
	if err != nil {
		f.Close()
		return nil, err
	}
	header := make([]byte, headerSize)
	if _, err := io.ReadFull(f, header); err != nil {
		f.Close()
		return nil, errAuth
	}
	gcm, nonce, err := v.keys.openHeader(header)
	if err != nil {
		f.Close()
		return nil, err
	}
	entry.Size = size
	return &FileReader{file: f, gcm: gcm, nonce: nonce, size: size, chunk: -1, buf: make([]byte, chunkCipher), Entry: entry}, nil
}

func (r *FileReader) Size() int64  { return r.size }
func (r *FileReader) Close() error { return r.file.Close() }

func (r *FileReader) load(index int64) error {
	if index == r.chunk {
		return nil
	}
	offset := headerSize + index*chunkCipher
	n, err := r.file.ReadAt(r.buf, offset)
	if err != nil && err != io.EOF {
		return err
	}
	if n <= chunkOverhead {
		return errAuth
	}
	plain, err := r.gcm.Open(r.plain[:0], r.buf[:12], r.buf[12:n], chunkAAD(uint64(index), r.nonce))
	if err != nil {
		r.chunk = -1
		return errAuth
	}
	r.plain, r.chunk = plain, index
	return nil
}

func (r *FileReader) Read(p []byte) (int, error) {
	if r.pos >= r.size {
		return 0, io.EOF
	}
	total := 0
	for len(p) > 0 && r.pos < r.size {
		index := r.pos / chunkPlain
		if err := r.load(index); err != nil {
			return total, err
		}
		within := int(r.pos - index*chunkPlain)
		if within >= len(r.plain) {
			return total, errAuth
		}
		n := copy(p, r.plain[within:])
		p = p[n:]
		total += n
		r.pos += int64(n)
	}
	return total, nil
}

func (r *FileReader) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = r.pos + offset
	case io.SeekEnd:
		next = r.size + offset
	default:
		return r.pos, errors.New("invalid whence")
	}
	if next < 0 {
		return r.pos, errors.New("negative position")
	}
	r.pos = next
	return next, nil
}
