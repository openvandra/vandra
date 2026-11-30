package app

import (
	"crypto/sha256"
	"io"
	"os"
)

// verifiedBlob serves a file on disk as a blob, chunk by chunk: each
// whole chunk is read once into its buffer and checked against its hash
// before any of its bytes are given out, so bytes changed on disk since
// the file was shown are never sent, even in part. A chunk that is not
// its hash fails the read as gone.
type verifiedBlob struct {
	f      *os.File
	size   uint64
	digest [32]byte
	hashes [][32]byte
	// buf holds chunk at, verified; at is -1 while it holds none.
	buf []byte
	at  int64
	// done, if set, is called once it is closed.
	done func()
}

func newVerifiedBlob(f *os.File, size uint64, digest [32]byte, hashes [][32]byte) *verifiedBlob {
	return &verifiedBlob{f: f, size: size, digest: digest, hashes: hashes, buf: make([]byte, min(uint64(blobChunk), size)), at: -1}
}

func (b *verifiedBlob) Size() uint64       { return b.size }
func (b *verifiedBlob) Digest() [32]byte   { return b.digest }
func (b *verifiedBlob) Hashes() [][32]byte { return b.hashes }
func (b *verifiedBlob) Close() error {
	if b.done != nil {
		b.done()
	}
	return b.f.Close()
}

func (b *verifiedBlob) ReadAt(p []byte, off int64) (int, error) {
	n := 0
	for n < len(p) {
		pos := uint64(off) + uint64(n)
		if off < 0 || pos >= b.size {
			return n, io.EOF
		}
		i := pos / uint64(blobChunk)
		if b.at != int64(i) {
			if err := b.load(i); err != nil {
				return n, err
			}
		}
		start := i * uint64(blobChunk)
		end := min(start+uint64(blobChunk), b.size)
		n += copy(p[n:], b.buf[pos-start:end-start])
	}
	return n, nil
}

// load reads chunk i whole into buf and checks it against its hash.
func (b *verifiedBlob) load(i uint64) error {
	b.at = -1
	start := i * uint64(blobChunk)
	end := min(start+uint64(blobChunk), b.size)
	chunk := b.buf[:end-start]
	// A file cut short reads as one changed.
	if k, _ := b.f.ReadAt(chunk, int64(start)); k != len(chunk) {
		return gone()
	}
	if sha256.Sum256(chunk) != b.hashes[i] {
		return gone()
	}
	b.at = int64(i)
	return nil
}
