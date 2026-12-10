package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/browser"
	"github.com/Bowl42/vandra/internal/apppb"
)

const (
	// settleWait is how long a tool waits for a page to load before it
	// reads it.
	settleWait = 10 * time.Second
	// maxEvaluated bounds what browser_evaluate answers.
	maxEvaluated = 32 << 10
)

const pageSchema = `{"type":"object","properties":{"page":{"type":"string","description":"The page's id, as browser_open or browser_list gave it."}},"required":["page"]}`

const actSchema = `{"type":"object","properties":{"page":{"type":"string","description":"The page's id, as browser_open or browser_list gave it."},"action":{"type":"string","enum":["click","type","navigate","back","forward","reload","close"],"description":"What to do on the page."},"target":{"type":"object","description":"For click and type: either an element ref from the outline (e.g. e12) or a point in CSS pixels.","properties":{"ref":{"type":"string","description":"The element's number in the outline, as e12."},"point":{"type":"object","properties":{"x":{"type":"number"},"y":{"type":"number"}},"required":["x","y"]}}},"text":{"type":"string","description":"For type: the text to enter."},"submit":{"type":"boolean","description":"For type: press Enter after typing."},"url":{"type":"string","description":"For navigate: an http or https address."}},"required":["page","action"]}`

// offerBrowser gives every session's agent the Node's browser: the pages
// it opens are shown to the user beside the conversation, and what it
// does in them.
func (a *App) offerBrowser() {
	a.offer("browser_open", `{"type":"object","properties":{"url":{"type":"string","description":"An http or https address."}},"required":["url"]}`, a.browserOpenTool)
	a.offer("browser_list", `{"type":"object","properties":{}}`, a.browserListTool)
	a.offer("browser_outline", pageSchema, a.browserOutlineTool)
	a.offer("browser_act", actSchema, a.browserActTool)
	a.offer("browser_screenshot", pageSchema, a.browserScreenshotTool)
	a.offer("browser_console", `{"type":"object","properties":{"page":{"type":"string"},"stop":{"type":"boolean","description":"Stop following the console."}},"required":["page"]}`, a.browserConsoleTool)
	a.offer("browser_evaluate", `{"type":"object","properties":{"page":{"type":"string"},"expression":{"type":"string"}},"required":["page","expression"]}`, a.browserEvaluateTool)
	a.offer("browser_media", `{"type":"object","properties":{"page":{"type":"string"},"microphone":{"type":"string","description":"An audio file's absolute path."},"camera":{"type":"string","description":"A video file's absolute path."}},"required":["page"]}`, a.browserMediaTool)
}

type pointArg struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type targetArg struct {
	Ref   string    `json:"ref"`
	Point *pointArg `json:"point"`
}

func (t *targetArg) proto() (*apppb.BrowserTarget, error) {
	if t == nil {
		return nil, errors.New("target is required (ref or point)")
	}
	hasRef := strings.TrimSpace(t.Ref) != ""
	hasPoint := t.Point != nil
	switch {
	case hasRef && hasPoint:
		return nil, errors.New("target takes either ref or point, not both")
	case hasRef:
		return &apppb.BrowserTarget{Kind: &apppb.BrowserTarget_Ref{Ref: t.Ref}}, nil
	case hasPoint:
		return &apppb.BrowserTarget{Kind: &apppb.BrowserTarget_Point{Point: &apppb.BrowserPoint{X: t.Point.X, Y: t.Point.Y}}}, nil
	default:
		return nil, errors.New("target must specify ref or point")
	}
}

type pageArgs struct {
	Page       string     `json:"page"`
	URL        string     `json:"url"`
	Target     *targetArg `json:"target"`
	Text       string     `json:"text"`
	Submit     bool       `json:"submit"`
	Action     string     `json:"action"`
	Expression string     `json:"expression"`
	Stop       bool       `json:"stop"`
	Microphone string     `json:"microphone"`
	Camera     string     `json:"camera"`
}

func (a *App) pageOf(raw json.RawMessage) (*tab, pageArgs, error) {
	var args pageArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, args, errors.New("malformed arguments")
	}
	t, err := a.browse.tab(args.Page)
	if err != nil {
		return nil, args, fmt.Errorf("no page %q is open; browser_list lists them", args.Page)
	}
	a.browse.used()
	return t, args, nil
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
	var args pageArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", errors.New("malformed arguments")
	}
	row, err := a.browse.openFor(ctx, args.URL, session)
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
	t.act("Opening "+args.URL, nil)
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
	t, _, err := a.pageOf(raw)
	if err != nil {
		return "", err
	}
	return outlined(ctx, t, "")
}

func (a *App) browserActTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	t, args, err := a.pageOf(raw)
	if err != nil {
		return "", err
	}
	switch args.Action {
	case "click":
		target, err := args.Target.proto()
		if err != nil {
			return "", err
		}
		said, err := actClick(ctx, t, target)
		if err != nil {
			return "", err
		}
		return outlined(ctx, t, said)
	case "type":
		target, err := args.Target.proto()
		if err != nil {
			return "", err
		}
		said, err := actType(ctx, t, target, args.Text, args.Submit)
		if err != nil {
			return "", err
		}
		return outlined(ctx, t, said)
	case "navigate":
		address, err := webURL(args.URL)
		if err != nil {
			return "", errors.New("not an http or https address")
		}
		t.act("Opening "+address, nil)
		if err := t.page.Navigate(ctx, address); err != nil {
			return "", err
		}
		time.Sleep(100 * time.Millisecond)
		return outlined(ctx, t, "")
	case "back", "forward":
		steps := -1
		if args.Action == "forward" {
			steps = 1
		}
		t.act("Going "+args.Action, nil)
		if err := t.page.Go(ctx, steps); errors.Is(err, browser.ErrNoEntry) {
			return "", errors.New("no page that way in the history")
		} else if err != nil {
			return "", err
		}
		time.Sleep(100 * time.Millisecond)
		return outlined(ctx, t, "")
	case "reload":
		t.act("Reloading", nil)
		if err := t.page.Reload(ctx); err != nil {
			return "", err
		}
		time.Sleep(100 * time.Millisecond)
		return outlined(ctx, t, "")
	case "close":
		if err := a.browse.close(ctx, t); err != nil {
			return "", err
		}
		return "Closed.", nil
	default:
		return "", errors.New("action must be one of: click, type, navigate, back, forward, reload, close")
	}
}

func (a *App) browserScreenshotTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	t, _, err := a.pageOf(raw)
	if err != nil {
		return "", err
	}
	shot, err := screenshotPage(ctx, t, 80)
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
	t, args, err := a.pageOf(raw)
	if err != nil {
		return "", err
	}
	return evaluatePage(ctx, t, args.Expression)
}

func (a *App) browserConsoleTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	t, args, err := a.pageOf(raw)
	if err != nil {
		return "", err
	}
	res, err := consolePage(ctx, t, args.Stop)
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

func (a *App) browserMediaTool(_ context.Context, _ string, raw json.RawMessage) (string, error) {
	t, args, err := a.pageOf(raw)
	if err != nil {
		return "", err
	}
	cleared, err := mediaPage(t, args.Microphone, args.Camera)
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
func readMediaFile(path string) (*mediaFile, error) {
	if path == "" {
		return nil, nil
	}
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("%q is not an absolute path", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxMediaFile {
		return nil, fmt.Errorf("%s is larger than %d MB", path, maxMediaFile>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	kind := mime.TypeByExtension(filepath.Ext(path))
	return &mediaFile{kind: kind, data: data, done: true}, nil
}
