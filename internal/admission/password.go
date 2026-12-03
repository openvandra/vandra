package admission

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"golang.org/x/crypto/scrypt"
)

const (
	entryFile    = "password.json"
	maxEntryFile = 1024
	// minPassword and maxPassword bound the passwords the Node takes; the
	// longest still fits a knock's pairing data beside the device's OS.
	minPassword = 8
	maxPassword = 128
)

// scrypt's cost: about a tenth of a second for each password checked.
const scryptN, scryptR, scryptP, scryptLen = 1 << 15, 8, 1, 32

// ErrPasswordLength says a password is too short or too long.
var ErrPasswordLength = fmt.Errorf("node: a password must be %d to %d bytes", minPassword, maxPassword)

// entrySettings is the password a knock may bring instead of waiting for a
// person to let it in, as its file keeps it: only its hash.
type entrySettings struct {
	Salt []byte `json:"salt"`
	Hash []byte `json:"hash"`
}

// entry is the Node's password, if it has one.
type entry struct {
	dir string
	set *entrySettings
}

func loadEntry(dir string) (*entry, error) {
	e := &entry{dir: dir}
	f, err := os.Open(filepath.Join(dir, entryFile))
	if errors.Is(err, os.ErrNotExist) {
		return e, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxEntryFile+1))
	if err != nil {
		return nil, err
	}
	var s entrySettings
	if len(b) > maxEntryFile || json.Unmarshal(b, &s) != nil || len(s.Salt) != 16 || len(s.Hash) != scryptLen {
		return nil, errors.New("node: malformed password file")
	}
	e.set = &s
	return e, nil
}

// enabled tells whether the Node has a password.
func (e *entry) enabled() bool {
	return e.set != nil
}

// change sets the password, or with "" takes it away.
func (e *entry) change(password string) error {
	path := filepath.Join(e.dir, entryFile)
	if password == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		e.set = nil
		return nil
	}
	if len(password) < minPassword || len(password) > maxPassword || !utf8.ValidString(password) {
		return ErrPasswordLength
	}
	s := &entrySettings{Salt: make([]byte, 16)}
	_, _ = rand.Read(s.Salt)
	hash, err := scrypt.Key([]byte(password), s.Salt, scryptN, scryptR, scryptP, scryptLen)
	if err != nil {
		return err
	}
	s.Hash = hash
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := writePassword(path, b); err != nil {
		return err
	}
	e.set = s
	return nil
}

// check compares evidence with the stored password. The Node limits calls.
func (e *entry) check(password string) bool {
	s := e.set
	if s == nil || password == "" || len(password) > maxPassword || !utf8.ValidString(password) {
		return false
	}
	hash, err := scrypt.Key([]byte(password), s.Salt, scryptN, scryptR, scryptP, scryptLen)
	return err == nil && subtle.ConstantTimeCompare(hash, s.Hash) == 1
}

func writePassword(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".password-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
