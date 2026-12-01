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

// Paste offers text to the focused editor. Only a confirmed top-document
// focus may update that document's virtual clipboard or receive its event.
func (p *Page) Paste(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(text) > maxClipboard {
		return errors.New("browser: clipboard text exceeds 1 MiB")
	}
	if !p.mainFrameFocused(ctx) {
		return p.Insert(ctx, text)
	}
	raw, _ := json.Marshal(text)
	return p.Evaluate(ctx, `window.__vandraClipboard.paste(`+string(raw)+`)`, nil)
}
