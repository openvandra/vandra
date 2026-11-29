package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const maxHTTPSFile = 16 << 10

func loadHTTPS(dir string) (HTTPSConfig, error) {
	var cfg HTTPSConfig
	f, err := os.Open(filepath.Join(dir, "https.json"))
	if err != nil {
		return cfg, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxHTTPSFile+1))
	if err != nil {
		return cfg, err
	}
	if len(b) > maxHTTPSFile {
		return cfg, errors.New("node: HTTPS settings file is too large")
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return HTTPSConfig{}, fmt.Errorf("node: malformed HTTPS settings: %w", err)
	}
	return cfg, nil
}

func saveHTTPS(dir string, cfg HTTPSConfig) error {
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "https.json"), b)
}
