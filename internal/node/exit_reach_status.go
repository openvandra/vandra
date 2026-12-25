package node

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/openvandra/vandra/internal/exit"
)

func exitReachStatus(dir string, host *exit.Host, relays func() []string, status func(context.Context) (string, error)) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		result, err := status(ctx)
		if err != nil || len(relays()) != 0 {
			return result, err
		}
		if _, err := os.Stat(filepath.Join(dir, "port-changed")); err != nil {
			return result, nil
		}
		for _, g := range host.Grants() {
			if len(g.Caller) == 0 || !exit.ActiveGrant(g, time.Now()) {
				continue
			}
			var rows []json.RawMessage
			if err := json.Unmarshal([]byte(result), &rows); err != nil {
				return "", err
			}
			rows = append(rows, json.RawMessage(`{"Agent":"exit","State":"Listen port changed; existing direct-only grants may need a relay or a new offer."}`))
			b, err := json.Marshal(rows)
			return string(b), err
		}
		return result, nil
	}
}
