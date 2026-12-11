package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

const maxLANFile = 1024

// lanSettings are what lan.json keeps: whether the local network is
// served, and whether the API answers plain HTTP from it.
type lanSettings struct {
	Enabled bool `json:"enabled"`
	API     bool `json:"api,omitempty"`
}

func loadLAN(dir string) (bool, error) {
	s, err := readLAN(dir)
	return s.Enabled, err
}

func readLAN(dir string) (lanSettings, error) {
	f, err := os.Open(filepath.Join(dir, "lan.json"))
	if err != nil {
		return lanSettings{}, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxLANFile+1))
	if err != nil {
		return lanSettings{}, err
	}
	if len(b) > maxLANFile {
		return lanSettings{}, errors.New("node: LAN settings file is too large")
	}
	var cfg lanSettings
	if err := json.Unmarshal(b, &cfg); err != nil {
		return lanSettings{}, fmt.Errorf("node: malformed LAN settings: %w", err)
	}
	return cfg, nil
}

// saveLAN keeps enabled, and the API setting as kept.
func saveLAN(dir string, enabled bool) error {
	s, _ := readLAN(dir)
	s.Enabled = enabled
	return writeLAN(dir, s)
}

// saveLANAPI keeps api, and whether the network is served as kept, or as
// it is served by default if nothing was kept.
func saveLANAPI(dir string, api, byDefault bool) error {
	s, err := readLAN(dir)
	if errors.Is(err, fs.ErrNotExist) {
		s, err = lanSettings{Enabled: byDefault}, nil
	}
	if err != nil {
		return err
	}
	s.API = api
	return writeLAN(dir, s)
}

func writeLAN(dir string, s lanSettings) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "lan.json"), b)
}
