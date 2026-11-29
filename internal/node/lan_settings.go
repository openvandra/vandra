package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const maxLANFile = 1024

type lanSettings struct {
	Enabled bool `json:"enabled"`
}

func loadLAN(dir string) (bool, error) {
	f, err := os.Open(filepath.Join(dir, "lan.json"))
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxLANFile+1))
	if err != nil {
		return false, err
	}
	if len(b) > maxLANFile {
		return false, errors.New("node: LAN settings file is too large")
	}
	var cfg lanSettings
	if err := json.Unmarshal(b, &cfg); err != nil {
		return false, fmt.Errorf("node: malformed LAN settings: %w", err)
	}
	return cfg.Enabled, nil
}

func saveLAN(dir string, enabled bool) error {
	b, err := json.Marshal(lanSettings{Enabled: enabled})
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "lan.json"), b)
}
