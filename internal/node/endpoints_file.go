package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

const maxEndpointsFile = 2048
const maxEndpoints = 6

type endpointSettings struct {
	Endpoints []string `json:"endpoints"`
}

// Endpoints returns the user-set endpoints, in their dialing order.
func Endpoints(dir string) ([]string, error) {
	f, err := os.Open(filepath.Join(dir, "endpoints.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxEndpointsFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxEndpointsFile {
		return nil, errors.New("node: endpoints settings file is too large")
	}
	var settings endpointSettings
	if err := json.Unmarshal(b, &settings); err != nil {
		return nil, fmt.Errorf("node: malformed endpoints settings: %w", err)
	}
	return validateEndpoints(settings.Endpoints)
}

func validateEndpoints(endpoints []string) ([]string, error) {
	if len(endpoints) > maxEndpoints {
		return nil, errors.New("at most 6 user endpoints are allowed")
	}
	out := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		normalized, err := NormalizeEndpoint(endpoint)
		if err != nil {
			return nil, fmt.Errorf("endpoint %q: %w", endpoint, err)
		}
		if slices.Contains(out, normalized) {
			return nil, fmt.Errorf("duplicate endpoint %q", normalized)
		}
		out = append(out, normalized)
	}
	return out, nil
}

// AddEndpoint stores an endpoint and notifies the running Node, if any.
func AddEndpoint(dir, endpoint string) error { return changeEndpoint(dir, endpoint, false) }

// RemoveEndpoint removes an endpoint and notifies the running Node, if any.
func RemoveEndpoint(dir, endpoint string) error { return changeEndpoint(dir, endpoint, true) }

var endpointsFileMu sync.Mutex

func applyEndpointChange(dir, endpoint string, remove bool) error {
	endpointsFileMu.Lock()
	defer endpointsFileMu.Unlock()
	endpoint, err := NormalizeEndpoint(endpoint)
	if err != nil {
		return err
	}
	endpoints, err := Endpoints(dir)
	if err != nil {
		return err
	}
	index := slices.Index(endpoints, endpoint)
	if remove {
		if index < 0 {
			return fmt.Errorf("endpoint %q is not configured", endpoint)
		}
		endpoints = slices.Delete(endpoints, index, index+1)
	} else {
		if index >= 0 {
			return fmt.Errorf("duplicate endpoint %q", endpoint)
		}
		endpoints = append(endpoints, endpoint)
	}
	endpoints, err = validateEndpoints(endpoints)
	if err != nil {
		return err
	}
	b, err := json.Marshal(endpointSettings{Endpoints: endpoints})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "endpoints.json"), b)
}

func changeEndpoint(dir, endpoint string, remove bool) error {
	endpoint, err := NormalizeEndpoint(endpoint)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := lockDir(dir)
	if err != nil {
		if errors.Is(err, ErrDirLocked) {
			verb := "endpoints add "
			if remove {
				verb = "endpoints remove "
			}
			_, askErr := Ask(dir, verb+endpoint)
			return askErr
		}
		return err
	}
	defer func() { _ = lock.Close() }()
	dir = lock.Dir()
	if err := checkLegacyControlOwner(lock); err != nil {
		return err
	}
	return applyEndpointChange(dir, endpoint, remove)
}
