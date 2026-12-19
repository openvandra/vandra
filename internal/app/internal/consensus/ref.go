package consensus

import (
	"encoding/binary"
	"errors"
)

var errShortRef = errors.New("consensus: malformed snapshot ref")

// MarshalRef encodes a snapshot ref for a consensus message.
func MarshalRef(r SnapshotRef) []byte {
	b := make([]byte, 0, 32+len(r.Digest)+8+9*len(r.Members)+8*len(r.Removed))
	b = binary.BigEndian.AppendUint64(b, r.Epoch.N)
	b = binary.BigEndian.AppendUint64(b, r.Epoch.Node)
	b = binary.BigEndian.AppendUint64(b, r.Index)
	b = binary.BigEndian.AppendUint64(b, r.Term)
	b = append(b, r.Digest[:]...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(r.Members)))
	for _, m := range r.Members {
		b = binary.BigEndian.AppendUint64(b, m.ID)
		b = append(b, byte(m.Role))
	}
	b = binary.BigEndian.AppendUint32(b, uint32(len(r.Removed)))
	for _, id := range r.Removed {
		b = binary.BigEndian.AppendUint64(b, id)
	}
	return b
}

// UnmarshalRef decodes what MarshalRef wrote.
func UnmarshalRef(b []byte) (SnapshotRef, error) {
	var r SnapshotRef
	if len(b) < 32+len(r.Digest)+4 {
		return r, errShortRef
	}
	r.Epoch.N = binary.BigEndian.Uint64(b)
	r.Epoch.Node = binary.BigEndian.Uint64(b[8:])
	r.Index = binary.BigEndian.Uint64(b[16:])
	r.Term = binary.BigEndian.Uint64(b[24:])
	copy(r.Digest[:], b[32:])
	b = b[32+len(r.Digest):]
	n := binary.BigEndian.Uint32(b)
	b = b[4:]
	if uint64(len(b)) < uint64(n)*9+4 {
		return r, errShortRef
	}
	for i := uint32(0); i < n; i++ {
		r.Members = append(r.Members, Member{ID: binary.BigEndian.Uint64(b), Role: Role(b[8])})
		b = b[9:]
	}
	k := binary.BigEndian.Uint32(b)
	b = b[4:]
	if uint64(len(b)) != uint64(k)*8 {
		return r, errShortRef
	}
	for i := uint32(0); i < k; i++ {
		r.Removed = append(r.Removed, binary.BigEndian.Uint64(b))
		b = b[8:]
	}
	return r, nil
}
