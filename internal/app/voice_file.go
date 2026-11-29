package app

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// loadVoiceSetting reads the kept setting or removal; a file missing,
// unreadable or malformed holds neither.
func loadVoiceSetting(path string) voiceSetting {
	f, err := os.Open(path)
	if err != nil {
		return voiceSetting{}
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxVoiceFile+1))
	var held voiceSetting
	if err != nil || len(b) > maxVoiceFile || json.Unmarshal(b, &held) != nil || !held.valid() {
		return voiceSetting{}
	}
	return held
}

// errVoiceTooLarge is a setting larger than loadVoiceSetting reads.
var errVoiceTooLarge = errors.New("voice setting too large to keep")

// saveVoiceSetting keeps held whole, as it is written, or refuses it with
// errVoiceTooLarge and keeps what it held.
func saveVoiceSetting(path string, held voiceSetting) error {
	b, err := json.Marshal(held)
	if err != nil {
		return err
	}
	if len(b) > maxVoiceFile {
		return errVoiceTooLarge
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".voice-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
