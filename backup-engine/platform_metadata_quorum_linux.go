//go:build linux

package backup

import (
	"bytes"
	"crypto/sha256"
	"hash"
)

const (
	platformQuorumVersion = 2
	platformQuorumPrefix  = "quorum/"
	platformQuorumFile    = "quorum.etcd.db"
)

// etcd sends the database bytes followed by a SHA-256 integrity trailer.
type platformQuorumDigest struct {
	hash     hash.Hash
	tail     [sha256.Size]byte
	buffered int
	size     int64
}

func newPlatformQuorumDigest() *platformQuorumDigest {
	return &platformQuorumDigest{hash: sha256.New()}
}

func (snapshot *platformQuorumDigest) Write(p []byte) (int, error) {
	size := len(p)
	snapshot.size += int64(size)
	n := copy(snapshot.tail[snapshot.buffered:], p)
	snapshot.buffered += n
	p = p[n:]
	switch {
	case len(p) >= sha256.Size:
		snapshot.hash.Write(snapshot.tail[:])
		snapshot.hash.Write(p[:len(p)-sha256.Size])
		copy(snapshot.tail[:], p[len(p)-sha256.Size:])
	case len(p) > 0:
		snapshot.hash.Write(snapshot.tail[:len(p)])
		copy(snapshot.tail[:], snapshot.tail[len(p):])
		copy(snapshot.tail[sha256.Size-len(p):], p)
	}
	return size, nil
}

func (snapshot *platformQuorumDigest) valid() bool {
	return validPlatformQuorumSize(snapshot.size) && bytes.Equal(snapshot.hash.Sum(nil), snapshot.tail[:])
}

func validPlatformQuorumSize(size int64) bool {
	// This is the sector-aligned database plus the checksum etcdutl requires.
	return size > sha256.Size && size%512 == sha256.Size
}
