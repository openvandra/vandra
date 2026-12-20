package claude

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
)

const sealHeader = 5 + 32 + 36 + 32 + 8
const sealOverhead = sealHeader + 12 + 16

type sealContext struct {
	id, grant, group string
	binding          [32]byte
	size             uint64
}

func snapshot(k *keptRun, binding []byte, size uint64) sealContext {
	return sealContext{k.ID, k.GrantID, k.Group, sha256.Sum256(binding), size}
}

func (s sealContext) name() string { return hex.EncodeToString(s.binding[:]) + ".seal" }

func (s sealContext) header(salt, nonce []byte) []byte {
	b := append([]byte("VXS2\x02"), salt...)
	b = append(b, s.id...)
	b = append(b, s.binding[:]...)
	b = binary.BigEndian.AppendUint64(b, s.size)
	return append(b, nonce...)
}

func (s sealContext) gcm(key, salt []byte) (cipher.AEAD, error) {
	if len(key) != 32 || !validKeptID(s.id) || s.size == 0 || s.size > maxNative {
		return nil, errors.New("invalid seal context")
	}
	var info []byte
	for _, v := range []string{"vandra.exit.seal.file.v2", s.grant, s.group, s.id, string(s.binding[:])} {
		info = binary.BigEndian.AppendUint32(info, uint32(len(v)))
		info = append(info, v...)
	}
	derived, err := hkdf.Key(sha256.New, key, salt, string(info), 32)
	if err != nil {
		return nil, err
	}
	defer clear(derived)
	block, err := aes.NewCipher(derived)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (s sealContext) encrypt(key, data []byte) ([]byte, error) {
	var salt [32]byte
	var nonce [12]byte
	_, _ = rand.Read(salt[:])
	_, _ = rand.Read(nonce[:])
	g, err := s.gcm(key, salt[:])
	if err != nil {
		return nil, err
	}
	aad := s.header(salt[:], nonce[:])
	return append(aad, g.Seal(nil, nonce[:], data, aad)...), nil
}

func (s sealContext) decrypt(key, blob []byte, digest [32]byte) []byte {
	if s.size > maxNative || uint64(len(blob)) != s.size+sealOverhead {
		return nil
	}
	salt, nonce := blob[5:37], blob[sealHeader:sealHeader+12]
	aad := s.header(salt, nonce)
	if !bytes.HasPrefix(blob, aad) {
		return nil
	}
	g, err := s.gcm(key, salt)
	if err != nil {
		return nil
	}
	data, err := g.Open(nil, nonce, blob[len(aad):], aad)
	if err != nil || uint64(len(data)) != s.size || sha256.Sum256(data) != digest {
		clear(data)
		return nil
	}
	return data
}
