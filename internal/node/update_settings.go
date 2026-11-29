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

const maxUpdateFile = 1024

type updateSettings struct {
	AutoCheck bool `json:"auto_check"`
}

// loadUpdateAutoCheck is whether the Node looks for releases on its own;
// it does until the owner turns it off.
func loadUpdateAutoCheck(dir string) (bool, error) {
	f, err := os.Open(filepath.Join(dir, "update.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return true, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxUpdateFile+1))
	if err != nil {
		return true, err
	}
	if len(b) > maxUpdateFile {
		return true, errors.New("node: update settings file is too large")
	}
	var cfg updateSettings
	if err := json.Unmarshal(b, &cfg); err != nil {
		return true, fmt.Errorf("node: malformed update settings: %w", err)
	}
	return cfg.AutoCheck, nil
}

func saveUpdateAutoCheck(dir string, on bool) error {
	b, err := json.Marshal(updateSettings{AutoCheck: on})
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "update.json"), b)
}
