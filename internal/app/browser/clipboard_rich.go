package browser

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

// Each format a clipboard carries is bounded on its own.
const (
	maxClipboardHTML = 4 << 20
	maxClipboardPNG  = 8 << 20
	// clearWait bounds clearing the browser's clipboard after a copy.
	clearWait = 250 * time.Millisecond
)

// ClipboardLimits are the formats a clipboard carries, with the bytes each
// may have.
var ClipboardLimits = map[string]int{"text/plain": maxClipboard, "text/html": maxClipboardHTML, "image/png": maxClipboardPNG}

// Clip is what a clipboard holds, in the formats viewers carry.
type Clip struct {
	Text, HTML string
	PNG        []byte
}

// check refuses a clip past its limits.
func (c Clip) check() error {
	switch {
	case len(c.Text) > maxClipboard:
		return errors.New("browser: clipboard text exceeds 1 MiB")
	case len(c.HTML) > maxClipboardHTML:
		return errors.New("browser: clipboard HTML exceeds 4 MiB")
	case len(c.PNG) > maxClipboardPNG:
		return errors.New("browser: clipboard image exceeds 8 MiB")
	case !utf8.ValidString(c.Text) || !utf8.ValidString(c.HTML):
		return errors.New("browser: clipboard text is not UTF-8")
	}
	return nil
}

// The browser's own clipboard is one for all its pages, apart from the
// machine's: headless, the browser keeps it in memory. A copy reads its
// richer formats from it, through the capture extension, only while
// holding it, and clears it after.
func (b *Browser) lockBrowserClipboard(ctx context.Context) error {
	b.clipboardOnce.Do(func() { b.clipboardGate = make(chan struct{}, 1) })
	select {
	case b.clipboardGate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-b.clipboardGate
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// richCopy is the browser's clipboard, held and marked for one copy.
type richCopy struct {
	b       *Browser
	session string
	nonce   string
}

// markClipboard holds the browser's clipboard and puts a nonce on it, so
// that what a copy puts there is told from what was there before. It is
// nil where the capture extension's page is not open: the copy is then of
// plain text only.
func (b *Browser) markClipboard(ctx context.Context) *richCopy {
	_, session := b.capture.sessions()
	if session == "" || b.lockBrowserClipboard(ctx) != nil {
		return nil
	}
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	r := &richCopy{b: b, session: session, nonce: base64.RawURLEncoding.EncodeToString(nonce)}
	if b.evaluate(ctx, session, fmt.Sprintf("clipboardMark(%q)", r.nonce), nil) != nil {
		r.release()
		return nil
	}
	return r
}

// take reads what the copy put on the browser's clipboard, each format
// within its limit, and clears it. ok is false if the copy put nothing.
func (r *richCopy) take(ctx context.Context) (Clip, bool) {
	limits, _ := json.Marshal(ClipboardLimits)
	var formats map[string]string
	if r.b.evaluate(ctx, r.session, fmt.Sprintf("clipboardTake(%q, %s)", r.nonce, limits), &formats) != nil || formats == nil {
		return Clip{}, false
	}
	clip := Clip{Text: formats["text/plain"], HTML: formats["text/html"]}
	if png, err := base64.StdEncoding.DecodeString(formats["image/png"]); err == nil {
		clip.PNG = png
	}
	if clip.check() != nil {
		return Clip{}, false
	}
	return clip, true
}

// release clears the browser's clipboard, whatever the copy came to, and
// lets it go. A write made after this, by a page's own script, is cleared
// by the next copy's mark.
func (r *richCopy) release() {
	ctx, cancel := context.WithTimeout(context.Background(), clearWait)
	_ = r.b.evaluate(ctx, r.session, `navigator.clipboard.writeText("")`, nil)
	cancel()
	<-r.b.clipboardGate
}
