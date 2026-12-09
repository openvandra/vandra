package claude

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxRetryFiles   = 64
	maxRetryPoints  = 32
	maxRetryMessage = 4 << 10
	maxRetryFile    = 288 << 10
)

// Retry metadata survives process shutdown, separately from temporary runs.
// Missing or evicted metadata affects cache reuse, never conversation authority.
func (a *Agent) retryPoints(key string) []retryPoint {
	if a.Engine == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return readRetryPoints(filepath.Join(a.Engine, "retry-replay", key+".json"))
}

func readRetryPoints(path string) []retryPoint {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxRetryFile+1))
	if err != nil || len(b) > maxRetryFile {
		return nil
	}
	var points []retryPoint
	if json.Unmarshal(b, &points) != nil || len(points) > maxRetryPoints {
		return nil
	}
	for _, point := range points {
		anchor, err := hex.DecodeString(point.Anchor)
		thinking, thinkingErr := hex.DecodeString(point.Thinking)
		if err != nil || thinkingErr != nil || len(anchor) != 32 || len(thinking) != 32 || point.Bytes <= 0 || point.Bytes > 16<<20 || len(point.Messages) == 0 || len(point.Messages) > 2 {
			return nil
		}
		if point.SignatureBytes < 0 || point.SignatureBytes > 16<<20 {
			return nil
		}
		if point.SignatureBytes > 0 {
			signature, err := hex.DecodeString(point.Signature)
			if err != nil || len(signature) != 32 {
				return nil
			}
		}
		for _, message := range point.Messages {
			if !retryMessage(message) {
				return nil
			}
		}
	}
	return points
}

// A zero byte count forgets the earlier answer to this input. Repeating an
// input can produce a different answer without a retry, even on another run.
func (a *Agent) saveRetryPoint(key string, point retryPoint) error {
	if a.Engine == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	dir := filepath.Join(a.Engine, "retry-replay")
	path := filepath.Join(dir, key+".json")
	points := readRetryPoints(path)
	before := len(points)
	points = slices.DeleteFunc(points, func(p retryPoint) bool { return p.Anchor == point.Anchor })
	if point.Bytes > 0 {
		points = append(points, point)
	} else if len(points) == before {
		return nil
	}
	if len(points) == 0 {
		if err := os.Remove(path); err != nil {
			return err
		}
		_ = os.Remove(dir) // Only when no other conversation has retry metadata.
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	left, err := filepath.Glob(filepath.Join(dir, ".retry-*"))
	if err != nil {
		return err
	}
	for _, path := range left {
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	if len(points) > maxRetryPoints {
		points = points[len(points)-maxRetryPoints:]
	}
	b, err := json.Marshal(points)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".retry-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var files []os.FileInfo
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		files = append(files, info)
	}
	slices.SortFunc(files, func(a, b os.FileInfo) int { return a.ModTime().Compare(b.ModTime()) })
	for _, info := range files[:max(0, len(files)-maxRetryFiles)] {
		if err := os.Remove(filepath.Join(dir, info.Name())); err != nil {
			return err
		}
	}
	return nil
}
