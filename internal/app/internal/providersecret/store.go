package providersecret

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/app/internal/plugin"
)

var ErrInvalid = errors.New("invalid provider credential or holding")
var entryID = regexp.MustCompile(`^[a-z2-7]{26}$`)

type Mode string

const (
	Rotate  Mode = "rotate"
	Replace Mode = "replace"
)

type Metadata struct {
	Version uint64   `json:"version"`
	KeyID   string   `json:"key_id"`
	Lineage string   `json:"lineage"`
	Digest  [32]byte `json:"digest"`
}

func randomID() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && strings.ToLower(id) == id
}

func (meta Metadata) Valid() bool {
	return meta.Version != 0 && validID(meta.KeyID) && validID(meta.Lineage) && meta.Digest != [32]byte{}
}

func (meta Metadata) Matches(value []byte) bool {
	return len(value) > 0 && len(value) <= 8192 && utf8.Valid(value) && strings.IndexFunc(string(value), unicode.IsControl) < 0 && sha256.Sum256(value) == meta.Digest
}

func Change(previous Metadata, mode Mode, value []byte) (Metadata, error) {
	if len(value) > 8192 || previous != (Metadata{}) && !previous.Valid() {
		return Metadata{}, ErrInvalid
	}
	next := Metadata{previous.Version + 1, randomID(), previous.Lineage, sha256.Sum256(value)}
	switch mode {
	case Replace:
		next.Lineage = randomID()
	case Rotate:
	default:
		return Metadata{}, ErrInvalid
	}
	if !next.Valid() || !next.Matches(value) {
		return Metadata{}, ErrInvalid
	}
	return next, nil
}

type Holding struct {
	Entry      string
	HoldingID  string
	Generation plugin.Generation
	Metadata
}

func (holding Holding) valid() bool {
	return entryID.MatchString(holding.Entry) && validID(holding.HoldingID) && holding.Generation != (plugin.Generation{}) && holding.Valid()
}

type Store struct {
	mu      sync.Mutex
	dir     string
	current func(string) (Holding, bool)
}

func New(root string, current func(string) (Holding, bool)) (*Store, error) {
	dir := filepath.Join(root, "Secrets")
	if root == "" || current == nil {
		return nil, ErrInvalid
	}
	if err := PrivateDir(dir); err != nil {
		return nil, err
	}
	return &Store{dir: dir, current: current}, nil
}

func (store *Store) live(holding Holding) bool {
	if !holding.valid() {
		return false
	}
	current, ok := store.current(holding.Entry)
	return ok && current == holding
}

func (holding Holding) prefix() string {
	return fmt.Sprintf("%s.%s.%s.", holding.Entry, holding.HoldingID, holding.Generation)
}

func (store *Store) path(holding Holding) string {
	return filepath.Join(store.dir, fmt.Sprintf("%s%020d.%s.%x.%s", holding.prefix(), holding.Version, holding.Lineage, holding.Digest, holding.KeyID))
}

func (store *Store) staging(holding Holding) string {
	return store.path(holding) + ".stage"
}

func (store *Store) Stage(holding Holding, value []byte) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if !store.live(holding) || !holding.Matches(value) {
		return ErrInvalid
	}
	if err := store.purge(holding.Entry); err != nil {
		return err
	}
	return WritePrivate(store.staging(holding), value)
}

func (store *Store) versions(holding Holding) ([]string, error) {
	files, err := os.ReadDir(store.dir)
	if err != nil {
		return nil, err
	}
	prefix := filepath.Join(store.dir, holding.prefix())
	var paths []string
	for _, file := range files {
		path := filepath.Join(store.dir, file.Name())
		if strings.HasPrefix(path, prefix) && !strings.HasSuffix(path, ".stage") {
			suffix := strings.TrimPrefix(path, prefix)
			parts := strings.Split(suffix, ".")
			if len(parts) != 4 || len(parts[0]) != 20 || !validID(parts[1]) || len(parts[2]) != 64 || !validID(parts[3]) {
				return nil, ErrInvalid
			}
			if _, err := strconv.ParseUint(parts[0], 10, 64); err != nil {
				return nil, ErrInvalid
			}
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func (store *Store) rejectStage(holding Holding) error {
	if !holding.valid() {
		return ErrInvalid
	}
	err := os.Remove(store.staging(holding))
	if errors.Is(err, os.ErrNotExist) {
		return ErrInvalid
	}
	if err == nil {
		err = syncDir(store.dir)
	}
	if err != nil {
		return errors.Join(ErrInvalid, err)
	}
	return ErrInvalid
}

func (store *Store) Settle(holding Holding) ([]string, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if !store.live(holding) {
		return nil, store.rejectStage(holding)
	}
	path := store.path(holding)
	versions, err := store.versions(holding)
	if err != nil {
		return nil, err
	}
	for _, previous := range versions {
		if previous == path {
			continue
		}
		if previous > path || strings.HasSuffix(previous, "."+holding.KeyID) || strings.HasPrefix(filepath.Base(previous), fmt.Sprintf("%s%020d.", holding.prefix(), holding.Version)) {
			return nil, store.rejectStage(holding)
		}
	}
	value, err := readPrivate(store.staging(holding))
	if errors.Is(err, os.ErrNotExist) {
		value, err = readPrivate(path)
	} else if errors.Is(err, ErrInvalid) || (err == nil && !holding.Matches(value)) {
		return nil, store.rejectStage(holding)
	} else if err == nil {
		err = os.Rename(store.staging(holding), path)
	}
	if err != nil {
		return nil, err
	}
	if !holding.Matches(value) {
		return nil, ErrInvalid
	}
	if err = syncDir(store.dir); err != nil {
		return nil, err
	}
	if !slices.Contains(versions, path) {
		versions = append(versions, path)
	}
	evicted, err := store.trim(versions)
	if err != nil {
		return evicted, err
	}
	files, err := os.ReadDir(store.dir)
	if err != nil {
		return evicted, err
	}
	for _, file := range files {
		name := file.Name()
		if !strings.HasPrefix(name, holding.Entry+".") || strings.HasPrefix(name, holding.prefix()) || strings.HasSuffix(name, ".stage") {
			continue
		}
		if err := os.Remove(filepath.Join(store.dir, name)); err != nil {
			return evicted, err
		}
		if key := filepath.Ext(name); len(key) == 33 && key[1:] != holding.KeyID {
			evicted = append(evicted, key[1:])
		}
	}
	return evicted, syncDir(store.dir)
}

func (store *Store) trim(versions []string) ([]string, error) {
	var evicted []string
	for len(versions) > 2 {
		path := versions[0]
		evicted = append(evicted, path[len(path)-32:])
		if err := os.Remove(path); err != nil {
			return evicted, err
		}
		versions = versions[1:]
	}
	return evicted, syncDir(store.dir)
}

func (store *Store) Read(holding Holding) ([]byte, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if !holding.valid() {
		return nil, ErrInvalid
	}
	current, ok := store.current(holding.Entry)
	if !ok || !current.valid() || current.Entry != holding.Entry || current.HoldingID != holding.HoldingID || current.Generation != holding.Generation || current.Version < holding.Version || current.Version == holding.Version && current != holding {
		return nil, ErrInvalid
	}
	value, err := readPrivate(store.path(holding))
	if err != nil {
		return nil, err
	}
	if !holding.Matches(value) {
		return nil, ErrInvalid
	}
	return value, nil
}
