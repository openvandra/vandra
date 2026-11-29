package claude

import (
	"context"
	"encoding/json"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	maxCommands           = 256
	maxCommandDescription = 1024
	maxCommandHint        = 256
)

// Commands lists commands from the same probe that discovers models.
func (a *Agent) Commands(ctx context.Context) ([]*apppb.Command, error) {
	r, err := a.probe(ctx)
	if err != nil {
		return nil, err
	}
	return r.commands, nil
}

func decodeCommands(raw json.RawMessage) []*apppb.Command {
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil || entries == nil {
		return nil
	}
	out := make([]*apppb.Command, 0, min(len(entries), maxCommands))
	for _, entry := range entries {
		var c struct {
			Name         string `json:"name"`
			Description  string `json:"description"`
			ArgumentHint string `json:"argumentHint"`
		}
		if json.Unmarshal(entry, &c) != nil || c.Name == "" {
			continue
		}
		out = append(out, &apppb.Command{
			Name: c.Name, Description: truncate(c.Description, maxCommandDescription),
			ArgumentHint: truncate(c.ArgumentHint, maxCommandHint),
		})
		if len(out) == maxCommands {
			break
		}
	}
	return out
}
