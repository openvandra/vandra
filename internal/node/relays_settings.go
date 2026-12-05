package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Bowl42/vandra/internal/app"
)

const maxRelaysFile = 4096

// relaySettings is the Network's relay list as this Node holds it. A list
// without changed_ms counts as changed at 0, before any device's change.
type relaySettings struct {
	URLs       []string                   `json:"urls"`
	Cloudflare map[string]cloudflareRelay `json:"cloudflare,omitempty"`
	ChangedMs  int64                      `json:"changed_ms,omitempty"`
}

// cloudflareRelay is the Worker behind one of the URLs.
type cloudflareRelay struct {
	Account string `json:"account"`
	Script  string `json:"script"`
}

// ValidateRelays validates external relay URLs, in dialing order.
func ValidateRelays(urls []string) ([]string, error) {
	if len(urls) > app.MaxRelays {
		return nil, errors.New("at most 2 relay URLs are allowed")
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
			return nil, fmt.Errorf("duplicate relay URL %q", normalized)
		}
		out = append(out, normalized)
	}
	return out, nil
}

func loadRelays(dir string) (app.SharedRelays, error) {
	f, err := os.Open(filepath.Join(dir, "relays.json"))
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
	// Recover the previously accepted three-relay setting before publishing it:
	// keywire otherwise rejects the whole list and registers at no relays.
	trimmed := len(settings.URLs) == 3
	if trimmed {
		for _, url := range settings.URLs[app.MaxRelays:] {
			delete(settings.Cloudflare, url)
		}
		settings.URLs = settings.URLs[:app.MaxRelays]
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
		shared.Cloudflare[url] = app.CloudflareSource{Account: c.Account, Script: c.Script}
	}
	if trimmed {
		if err := saveRelays(dir, shared); err != nil {
			return app.SharedRelays{}, fmt.Errorf("saving two-relay limit: %w", err)
		}
		slog.Warn("Relay list exceeded keywire's two-relay limit; kept the first two and saved the setting")
	}
	return shared, nil
}

func saveRelays(dir string, shared app.SharedRelays) error {
	settings := relaySettings{URLs: shared.URLs, ChangedMs: shared.ChangedMs}
	for url, c := range shared.Cloudflare {
		if settings.Cloudflare == nil {
			settings.Cloudflare = map[string]cloudflareRelay{}
		}
		settings.Cloudflare[url] = cloudflareRelay{Account: c.Account, Script: c.Script}
	}
	b, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "relays.json"), b)
}
