package browser

import (
	"context"
	"errors"
)

// ErrNoEntry is returned going back or forward past the history's end.
var ErrNoEntry = errors.New("browser: no such history entry")

// Go moves by steps in the page's history: -1 is back, 1 forward.
func (p *Page) Go(ctx context.Context, steps int) error {
	var h struct {
		Current int `json:"currentIndex"`
		Entries []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	if err := p.Call(ctx, "Page.getNavigationHistory", nil, &h); err != nil {
		return err
	}
	i := h.Current + steps
	if i < 0 || i >= len(h.Entries) {
		return ErrNoEntry
	}
	return p.Call(ctx, "Page.navigateToHistoryEntry", map[string]any{"entryId": h.Entries[i].ID}, nil)
}

// Reload loads the page again.
func (p *Page) Reload(ctx context.Context) error {
	return p.Call(ctx, "Page.reload", nil, nil)
}
