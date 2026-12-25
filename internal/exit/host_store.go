package exit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/openvandra/vandra/internal/apppb"
)

const MaxGrants = 256
const MaxEntries = 32
const maxGrantFile = 4 << 20

type hostGrant struct {
	Grant     *apppb.ExitGrant
	InviteKey []byte
	Spent     bool
}

type grantFile struct {
	path    string
	syncDir func(*os.File) error
}

func (f grantFile) load() (map[string]*hostGrant, error) {
	out := map[string]*hostGrant{}
	file, err := os.Open(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	b, err := io.ReadAll(io.LimitReader(file, maxGrantFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxGrantFile {
		return nil, errors.New("exit grant file is too large")
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errors.New("invalid Exit grant file")
	}
	if len(out) > MaxGrants {
		return nil, errors.New("too many Exit grants")
	}
	labels := map[string]bool{}
	for id, r := range out {
		if r == nil || r.Grant == nil || len(r.Grant.Id) != 16 || fmt.Sprintf("%x", r.Grant.Id) != id || len(r.InviteKey) != 32 || len(r.Grant.Entries) == 0 || len(r.Grant.Entries) > MaxEntries || (r.Spent && len(r.Grant.Caller) != 32) || (!r.Spent && len(r.Grant.Caller) != 0) || labels[r.Grant.Label] || r.Grant.InputTokens < 0 || r.Grant.OutputTokens < 0 {
			return nil, errors.New("invalid Exit grant file")
		}
		for _, entry := range r.Grant.Entries {
			if !validEntry(entry) {
				return nil, errors.New("invalid Exit grant entry")
			}
		}
		labels[r.Grant.Label] = true
	}
	return out, nil
}

func (f grantFile) save(records map[string]*hostGrant) error {
	b, err := json.Marshal(records)
	if err != nil {
		return err
	}
	if len(b) > maxGrantFile {
		return errors.New("exit grant file is too large")
	}
	file, err := os.CreateTemp(filepath.Dir(f.path), ".grants-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	defer func() { _ = file.Close() }()
	if _, err = file.Write(b); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(file.Name(), f.path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(f.path))
	if err != nil {
		return err
	}
	if f.syncDir != nil {
		err = f.syncDir(dir)
	} else {
		err = dir.Sync()
	}
	closeErr := dir.Close()
	if err != nil {
		return err
	}
	return closeErr
}
