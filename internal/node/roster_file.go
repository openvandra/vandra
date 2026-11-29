package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

const maxRosterFile = 3 << 20

type rosterFile struct{ path string }

type storedRoster struct {
	Records [][]byte `json:"records"`
}

func (s *rosterFile) Load() ([][]byte, error) {
	f, err := os.Open(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxRosterFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxRosterFile {
		return nil, errors.New("node: roster file is too large")
	}
	var stored storedRoster
	if err := json.Unmarshal(b, &stored); err != nil {
		return nil, fmt.Errorf("node: %s: %w", s.path, err)
	}
	return stored.Records, nil
}

func (s *rosterFile) Save(records [][]byte) error {
	b, err := json.Marshal(storedRoster{Records: records})
	if err != nil {
		return err
	}
	return writeFile(s.path, b)
}
