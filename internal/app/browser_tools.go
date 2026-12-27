package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/browser"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	// settleWait is how long a tool waits for a page to load before it
	// reads it.
	settleWait = 10 * time.Second
	// maxEvaluated bounds what browser_evaluate answers.
	maxEvaluated = 32 << 10
)

// offerBrowser gives every session's agent the Node's browser: the pages
// it opens are shown to the user beside the conversation, and what it
// does in them.
func (a *App) offerBrowser() {
	a.offer("browser_open", a.browserOpenTool)
	a.offer("browser_list", a.browserListTool)
	a.offer("browser_outline", a.browserOutlineTool)
	a.offer("browser_act", a.browserActTool)
	a.offer("browser_screenshot", a.browserScreenshotTool)
	a.offer("browser_console", a.browserConsoleTool)
	a.offer("browser_evaluate", a.browserEvaluateTool)
	a.offer("browser_media", a.browserMediaTool)
}

// pageOf is the open page with id page.
func (a *App) pageOf(page string) (*tab, error) {
	t, err := a.browse.tab(page)
	if err != nil {
		return nil, fmt.Errorf("no page %q is open; browser_list lists them", page)
	}
	a.browse.used()
	return t, nil
}

// outlined answers with what the page is and its outline.
func outlined(ctx context.Context, t *tab, said string) (string, error) {
	out, err := outlinePage(ctx, t)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if said != "" {
		b.WriteString(said + "\n")
	}
	fmt.Fprintf(&b, "page %s: %s\n%s\n\n%s", out.GetTab(), strconv.Quote(out.GetTitle()), out.GetUrl(), out.GetOutline())
	return b.String(), nil
}

func (a *App) browserOpenTool(ctx context.Context, session string, raw json.RawMessage) (string, error) {
	var q apppb.BrowserOpen
	if err := toolRequest("browser_open", raw, &q); err != nil {
		return "", err
	}
	row, err := a.browse.openFor(ctx, q.GetUrl(), session)
	if err != nil {
		var rej *state.Rejection
		if errors.As(err, &rej) && (rej.Code == "missing" || rej.Code == "unavailable") {
			return "", errors.New("this machine has no browser to open pages in; the user can get one from a web page opened beside the conversation")
		}
		return "", err
	}
	t, err := a.browse.tab(row.GetId())
	if err != nil {
		return "", err
	}
	a.browse.used()
	t.act("Opening "+q.GetUrl(), nil)
	return outlined(ctx, t, "")
}

func (a *App) browserListTool(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
	rows := a.browse.list(ctx)
	if len(rows) == 0 {
		return "No pages are open.", nil
	}
	var b strings.Builder
	for _, row := range rows {
		fmt.Fprintf(&b, "page %s: %s %s\n", row.GetId(), strconv.Quote(row.GetTitle()), row.GetUrl())
	}
	return b.String(), nil
}

func (a *App) browserOutlineTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	var q apppb.BrowserOutlineRequest
	if err := toolRequest("browser_outline", raw, &q); err != nil {
		return "", err
	}
	t, err := a.pageOf(q.GetTab())
	if err != nil {
		return "", err
	}
	return outlined(ctx, t, "")
}

func (a *App) browserActTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	var q apppb.BrowserAct
	if err := toolRequest("browser_act", raw, &q); err != nil {
		return "", err
	}
	t, err := a.pageOf(q.GetTab())
	if err != nil {
		return "", err
	}
	switch kind := q.GetKind().(type) {
	case *apppb.BrowserAct_Click:
		if kind.Click.GetTarget().GetKind() == nil {
			return "", errors.New("click needs a target: a ref or a point")
		}
		said, err := actClick(ctx, t, kind.Click.GetTarget())
		if err != nil {
			return "", err
		}
		return outlined(ctx, t, said)
	case *apppb.BrowserAct_Type:
		if kind.Type.GetTarget().GetKind() == nil {
			return "", errors.New("type needs a target: a ref or a point")
		}
		said, err := actType(ctx, t, kind.Type.GetTarget(), kind.Type.GetText(), kind.Type.GetSubmit())
		if err != nil {
			return "", err
		}
		return outlined(ctx, t, said)
	case *apppb.BrowserAct_Navigate:
		address, err := webURL(kind.Navigate)
		if err != nil {
			return "", errors.New("not an http or https address")
		}
		t.act("Opening "+address, nil)
		if err := t.page.Navigate(ctx, address); err != nil {
			return "", err
		}
		time.Sleep(100 * time.Millisecond)
		return outlined(ctx, t, "")
	case *apppb.BrowserAct_Go:
		way := "back"
		switch kind.Go {
		case -1:
		case 1:
			way = "forward"
		default:
			return "", errors.New("go is -1, back, or 1, forward")
		}
		t.act("Going "+way, nil)
		if err := t.page.Go(ctx, int(kind.Go)); errors.Is(err, browser.ErrNoEntry) {
			return "", errors.New("no page that way in the history")
		} else if err != nil {
			return "", err
		}
		time.Sleep(100 * time.Millisecond)
		return outlined(ctx, t, "")
	case *apppb.BrowserAct_Reload:
		t.act("Reloading", nil)
		if err := t.page.Reload(ctx); err != nil {
			return "", err
		}
		time.Sleep(100 * time.Millisecond)
		return outlined(ctx, t, "")
	case *apppb.BrowserAct_Close:
		if err := a.browse.close(ctx, t); err != nil {
			return "", err
		}
		return "Closed.", nil
	}
	return "", errors.New("pass one of navigate, go, reload, close, click or type")
}

func (a *App) browserScreenshotTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	var q apppb.BrowserScreenshotRequest
	if err := toolRequest("browser_screenshot", raw, &q); err != nil {
		return "", err
	}
	t, err := a.pageOf(q.GetTab())
	if err != nil {
		return "", err
	}
	quality := q.GetQuality()
	if quality == 0 {
		quality = 80
	}
	shot, err := screenshotPage(ctx, t, int(quality))
	if err != nil {
		return "", err
	}
	// One a page, gone with it, so there are never more than pages.
	file := a.browse.shot(t)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(file, shot.GetJpeg(), 0o600); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s (%v×%v CSS pixels)", file, shot.GetWidth(), shot.GetHeight()), nil
}

func (a *App) browserEvaluateTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	var q apppb.BrowserEvaluate
	if err := toolRequest("browser_evaluate", raw, &q); err != nil {
		return "", err
	}
	t, err := a.pageOf(q.GetTab())
	if err != nil {
		return "", err
	}
	return evaluatePage(ctx, t, q.GetExpression())
}

func (a *App) browserConsoleTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	var q apppb.BrowserConsoleRequest
	if err := toolRequest("browser_console", raw, &q); err != nil {
		return "", err
	}
	t, err := a.pageOf(q.GetTab())
	if err != nil {
		return "", err
	}
	res, err := consolePage(ctx, t, q.GetStop())
	if err != nil {
		return "", err
	}
	switch {
	case res.GetStopped():
		return "No longer following the console.", nil
	case res.GetStarted():
		return "Following the console from now; read it again after the page has run. While it is followed the site can tell the page is driven, so stop when done.", nil
	case len(res.GetMessages()) == 0:
		return "The console is empty.", nil
	}
	var b strings.Builder
	for _, m := range res.GetMessages() {
		fmt.Fprintf(&b, "%s %s", m.GetLevel(), m.GetText())
		if m.GetSource() != "" {
			fmt.Fprintf(&b, " (%s)", m.GetSource())
		}
		b.WriteByte('\n')
	}
	return b.String(), nil
}

func (a *App) browserMediaTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	var q apppb.BrowserMediaRequest
	if err := toolRequest("browser_media", raw, &q); err != nil {
		return "", err
	}
	t, err := a.pageOf(q.GetTab())
	if err != nil {
		return "", err
	}
	cleared, err := mediaPage(ctx, t, q.GetMicrophone(), q.GetCamera())
	if err != nil {
		return "", err
	}
	if cleared {
		return "The page will ask a person for their microphone and camera.", nil
	}
	return "The page will have them when it asks.", nil
}

// readMediaFile is the file at path to play as a microphone or camera;
// nil for no path.
func (a *App) readMediaFile(ctx context.Context, path string) (*mediaFile, error) {
	if path == "" {
		return nil, nil
	}
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("%q is not an absolute path", path)
	}
	_, f, info, err := a.openReadable(ctx, filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	large := fmt.Errorf("%s is larger than %d MB", path, maxMediaFile>>20)
	if info.Size() > maxMediaFile {
		return nil, large
	}
	data, err := io.ReadAll(io.LimitReader(f, maxMediaFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxMediaFile {
		return nil, large
	}
	kind := mime.TypeByExtension(filepath.Ext(path))
	return &mediaFile{kind: kind, data: data, done: true}, nil
}
