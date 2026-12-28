package pi

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/openvandra/vandra/internal/app"
)

//go:embed vandra.js
var extension []byte

// toolPrefix starts the names pi knows the turn's tools by, which keeps
// them apart from pi's own: the Node has a "read" too.
const (
	toolPrefix         = "vandra_"
	maxTurnConfigBytes = 2 << 20
)

// writeExtension writes Vandra's extension under dir, where every pi the
// Node runs loads it from, unless it is there already.
func writeExtension(dir string) (string, error) {
	dir = filepath.Join(dir, "pi")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "vandra.mjs")
	if b, err := os.ReadFile(path); err == nil && bytes.Equal(b, extension) {
		return path, nil
	}
	tmp, err := os.CreateTemp(dir, ".vandra-*.mjs")
	if err != nil {
		return "", err
	}
	_, err = tmp.Write(extension)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	return path, nil
}

// turnConfig is what the extension is told of a turn, in VANDRA_PI.
type turnConfig struct {
	Token string     `json:"token"`
	Level string     `json:"level"`
	Tools []turnTool `json:"tools"`
	// Provider is the session's, nil for pi's own configuration.
	Provider *turnProvider `json:"provider,omitempty"`
}

type turnTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	RawName     bool            `json:"rawName,omitempty"`
}

// newTurnConfig gives a turn a token of its own, which the extension's
// requests carry: dialogs without it are other extensions'.
func newTurnConfig(level string, tools []app.Tool) turnConfig {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	c := turnConfig{Token: hex.EncodeToString(b), Level: level, Tools: []turnTool{}}
	for _, t := range tools {
		schema := t.Schema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		c.Tools = append(c.Tools, turnTool{Name: t.Name, Description: t.Description, Parameters: schema})
	}
	return c
}

// writeConfigFile writes c to a mode-0600 temporary JSON file so large tool
// catalogs never exceed OS environment variable limits (E2BIG).
func (c turnConfig) writeConfigFile(dir string) (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	if len(b) > maxTurnConfigBytes {
		return "", errors.New("pi: turn configuration exceeds size limit")
	}
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
	}
	f, err := os.CreateTemp(dir, "vandra-pi-*.json")
	if err != nil {
		return "", err
	}
	path := f.Name()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}
