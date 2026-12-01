package browser

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
)

const maxClipboard = 1 << 20

// The browser's clipboard belongs to its remote viewers, not the Node's
// desktop. Keeping it in the page avoids granting sites access to the
// machine's system clipboard.
//
//go:embed clipboard.js
var clipboard string

func (p *Page) Copy(ctx context.Context) (string, error) {
	var text string
	err := p.Evaluate(ctx, "window.__vandraClipboard.copy()", &text)
	if len(text) > maxClipboard {
		return "", errors.New("browser: clipboard text exceeds 1 MiB")
	}
	return text, err
}

// Paste updates the remote clipboard and offers a text paste to the page.
// Its handler can consume it; otherwise the focused editor inserts it.
func (p *Page) Paste(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(text) > maxClipboard {
		return errors.New("browser: clipboard text exceeds 1 MiB")
	}
	raw, _ := json.Marshal(text)
	var pasted bool
	if err := p.Evaluate(ctx, `window.__vandraClipboard.paste(`+string(raw)+`)`, &pasted); err != nil {
		return err
	}
	if !pasted {
		return p.Insert(ctx, text)
	}
	return nil
}
