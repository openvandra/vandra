package providersecret

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func (store *Store) Purge(entry string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if !entryID.MatchString(entry) {
		return ErrInvalid
	}
	return store.purge(entry)
}

func (store *Store) purge(entry string) error {
	files, err := os.ReadDir(store.dir)
	if err != nil {
		return err
	}
	for _, file := range files {
		name := file.Name()
		id, _, _ := strings.Cut(name, ".")
		if entry != "" && (entry != id || !strings.HasSuffix(name, ".stage")) {
			continue
		}
		path := filepath.Join(store.dir, name)
		if entryID.MatchString(id) {
			current, ok := store.current(id)
			if ok && current.valid() && current.Entry == id && strings.HasPrefix(name, current.prefix()) {
				if !strings.HasSuffix(name, ".stage") {
					continue
				}
				if path == store.staging(current) {
					value, err := readPrivate(path)
					if err != nil && !errors.Is(err, ErrInvalid) {
						return err
					}
					if err == nil && current.Matches(value) {
						continue
					}
				}
			}
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return syncDir(store.dir)
}

func (store *Store) Remove(entry, holdingID string) (bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if !entryID.MatchString(entry) || !validID(holdingID) {
		return false, ErrInvalid
	}
	if current, ok := store.current(entry); ok && current.HoldingID == holdingID {
		return false, ErrInvalid
	}
	files, err := os.ReadDir(store.dir)
	if err != nil {
		return false, err
	}
	for _, file := range files {
		if strings.HasPrefix(file.Name(), entry+"."+holdingID+".") || strings.HasPrefix(file.Name(), ".pending-") {
			if err = os.Remove(filepath.Join(store.dir, file.Name())); err != nil {
				return false, err
			}
		}
	}
	err = syncDir(store.dir)
	return err == nil, err
}

func (store *Store) Reconcile(expected []Holding) (paused []string, err error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if err = store.purge(""); err != nil {
		return nil, err
	}
	for _, holding := range expected {
		if !store.live(holding) {
			paused = append(paused, holding.Entry)
			continue
		}
		versions, err := store.versions(holding)
		if err != nil {
			return nil, err
		}
		if _, err = store.trim(versions); err != nil {
			return nil, err
		}
		value, err := readPrivate(store.path(holding))
		if err != nil || !holding.Matches(value) || len(versions) == 0 || versions[len(versions)-1] != store.path(holding) {
			paused = append(paused, holding.Entry)
		}
	}
	return paused, nil
}
