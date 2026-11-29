package node

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Bowl42/vandra/internal/app"
	"golang.org/x/crypto/scrypt"
)

const (
	entryFile    = "password.json"
	maxEntryFile = 1024
	// minPassword and maxPassword bound the passwords the Node takes; the
	// longest still fits a knock's pairing data beside the device's OS.
	minPassword = 8
	maxPassword = 128
	// entryTries bounds the wrong passwords the Node hears in a minute, from
	// every knock together: a knock needs the Node's own network or its
	// code, so this only slows a guess there.
	entryTries = 5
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
	mu  sync.Mutex
	set *entrySettings
	// wrong counts the wrong passwords heard since wrongSince.
	wrong      int
	wrongSince time.Time
	now        func() time.Time
}

func loadEntry(dir string) (*entry, error) {
	e := &entry{dir: dir, now: time.Now}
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
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.set != nil
}

// change sets the password, or with "" takes it away.
func (e *entry) change(password string) error {
	path := filepath.Join(e.dir, entryFile)
	if password == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		e.mu.Lock()
		e.set = nil
		e.mu.Unlock()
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
	if err := writeFile(path, b); err != nil {
		return err
	}
	e.mu.Lock()
	e.set, e.wrong = s, 0
	e.mu.Unlock()
	return nil
}

// check tells whether password is the Node's. Past entryTries wrong ones
// in a minute, it takes none until the minute is over.
func (e *entry) check(password string) bool {
	e.mu.Lock()
	s := e.set
	now := e.now()
	if now.Sub(e.wrongSince) >= time.Minute {
		e.wrong, e.wrongSince = 0, now
	}
	if s == nil || password == "" || e.wrong >= entryTries {
		e.mu.Unlock()
		return false
	}
	// Counted before the hash is worked out, so that knocks at once share
	// the bound.
	e.wrong++
	e.mu.Unlock()
	hash, err := scrypt.Key([]byte(password), s.Salt, scryptN, scryptR, scryptP, scryptLen)
	if err != nil || subtle.ConstantTimeCompare(hash, s.Hash) != 1 {
		return false
	}
	e.mu.Lock()
	if e.wrong > 0 {
		e.wrong--
	}
	e.mu.Unlock()
	return true
}

// passwordControl sets the Node's password for its clients. A knock that
// brings the password is let in by Approve, which reads it from the
// pairing request; keywire itself knows nothing of the password.
type passwordControl struct {
	e *entry
	// changed is told of each change the password takes.
	changed func()
}

func (c passwordControl) SetPassword(password string) (bool, error) {
	if err := c.e.change(password); errors.Is(err, ErrPasswordLength) {
		return false, fmt.Errorf("%w: %v", app.ErrPassword, err)
	} else if err != nil {
		return false, err
	}
	c.changed()
	return c.e.enabled(), nil
}
