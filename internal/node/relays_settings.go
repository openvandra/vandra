package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/app"
)

const maxRelaysFile = 256 << 10

// relaySettings is the Network's relay list as this Node holds it. A list
// without changed_ms counts as changed at 0, before any device's change.
type relaySettings struct {
	URLs       []string                   `json:"urls"`
	Cloudflare map[string]cloudflareRelay `json:"cloudflare,omitempty"`
	ChangedMs  int64                      `json:"changed_ms,omitempty"`
}

// cloudflareRelay is the Worker behind one of the URLs.
type cloudflareRelay struct {
	Account  string   `json:"account"`
	Script   string   `json:"script"`
	Networks []string `json:"networks,omitempty"`
}

// ValidateRelays validates external relay URLs, in dialing order.
func ValidateRelays(urls []string) ([]string, error) {
	if len(urls) > app.MaxRelays {
		return nil, errors.New("at most 256 relay URLs are allowed")
	}
	out := make([]string, 0, len(urls))
	for _, raw := range urls {
		if !strings.HasPrefix(raw, "ws://") && !strings.HasPrefix(raw, "wss://") {
			return nil, errors.New("relay URL must start with ws:// or wss://")
		}
		normalized, err := NormalizeEndpoint(raw)
		if err != nil {
			return nil, err
		}
		u, err := url.Parse(normalized)
		if err != nil || u.User != nil || u.Fragment != "" {
			return nil, errors.New("relay URL must not contain credentials or a fragment")
		}
		if slices.Contains(out, normalized) {
			return nil, fmt.Errorf("duplicate relay URL %q", app.RelayHost(normalized))
		}
		out = append(out, normalized)
	}
	return out, nil
}

func loadRelays(dir string) (app.SharedRelays, error) {
	legacy, err := readRelays(filepath.Join(dir, "relays.json"))
	if err != nil {
		return app.SharedRelays{}, err
	}
	fullPath := filepath.Join(dir, "relays.full.json")
	if _, err := os.Stat(fullPath); errors.Is(err, os.ErrNotExist) {
		return legacy, nil
	} else if err != nil {
		return app.SharedRelays{}, err
	}
	full, err := readRelays(fullPath)
	if err != nil {
		return app.SharedRelays{}, err
	}
	// An older binary may have changed the bootstrap list after downgrade.
	if full.ChangedMs != legacy.ChangedMs || !slices.Equal(full.URLs[:min(len(full.URLs), 2)], legacy.URLs) {
		return legacy, nil
	}
	return full, nil
}

func readRelays(path string) (app.SharedRelays, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return app.SharedRelays{}, nil
	}
	if err != nil {
		return app.SharedRelays{}, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxRelaysFile+1))
	if err != nil {
		return app.SharedRelays{}, err
	}
	if len(b) > maxRelaysFile {
		return app.SharedRelays{}, errors.New("node: relay settings file is too large")
	}
	var settings relaySettings
	if err := json.Unmarshal(b, &settings); err != nil {
		return app.SharedRelays{}, fmt.Errorf("node: malformed relay settings: %w", err)
	}
	if settings.ChangedMs < 0 {
		return app.SharedRelays{}, errors.New("node: malformed relay settings: negative change time")
	}
	urls, err := ValidateRelays(settings.URLs)
	if err != nil {
		return app.SharedRelays{}, err
	}
	shared := app.SharedRelays{URLs: urls, ChangedMs: settings.ChangedMs}
	for url, c := range settings.Cloudflare {
		if !slices.Contains(urls, url) {
			return app.SharedRelays{}, errors.New("node: malformed relay settings: bad Cloudflare relay")
		}
		if shared.Cloudflare == nil {
			shared.Cloudflare = map[string]app.CloudflareSource{}
		}
		shared.Cloudflare[url] = app.CloudflareSource{Account: c.Account, Script: c.Script, Networks: c.Networks}
	}
	if err := app.CheckWorkerNetworks(shared.Cloudflare); err != nil {
		return app.SharedRelays{}, fmt.Errorf("node: malformed relay settings: %w", err)
	}
	return shared, nil
}

func saveRelays(dir string, shared app.SharedRelays) error {
	settings := relaySettings{URLs: shared.URLs, ChangedMs: shared.ChangedMs}
	for url, c := range shared.Cloudflare {
		if settings.Cloudflare == nil {
			settings.Cloudflare = map[string]cloudflareRelay{}
		}
		settings.Cloudflare[url] = cloudflareRelay{Account: c.Account, Script: c.Script, Networks: c.Networks}
	}
	b, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	if len(b) > maxRelaysFile {
		return errors.New("node: relay settings file is too large")
	}
	if err := writeFile(filepath.Join(dir, "relays.full.json"), b); err != nil {
		return err
	}
	settings.URLs = settings.URLs[:min(len(settings.URLs), 2)]
	for url := range settings.Cloudflare {
		if !slices.Contains(settings.URLs, url) {
			delete(settings.Cloudflare, url)
		}
	}
	b, err = json.Marshal(settings)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "relays.json"), b)
}
