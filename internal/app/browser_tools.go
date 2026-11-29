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
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// settleWait is how long a tool waits for a page to load before it
	// reads it.
	settleWait = 10 * time.Second
	// maxEvaluated bounds what browser_evaluate answers.
	maxEvaluated = 32 << 10
)

const pageSchema = `{"type":"object","properties":{"page":{"type":"string","description":"The page's id, as browser_open or browser_pages gave it."}},"required":["page"]}`

// offerBrowser gives every session's agent the Node's browser: the pages
// it opens are shown to the user beside the conversation, and what it
// does in them.
func (a *App) offerBrowser() {
	a.offer(Tool{Name: "browser_open", Description: "Open a web page in this machine's browser, which the user sees beside the conversation. It reaches what this machine does, local addresses (http://localhost:5173) too. Answers with the page's id and its outline: the page as its accessibility tree reads, the elements to act on numbered [e12].",
		Schema: json.RawMessage(`{"type":"object","properties":{"url":{"type":"string","description":"An http or https address."}},"required":["url"]}`)}, a.browserOpenTool)
	a.offer(Tool{Name: "browser_pages", Description: "List the pages open in this machine's browser.", Schema: json.RawMessage(`{"type":"object","properties":{}}`)}, a.browserPagesTool)
	a.offer(Tool{Name: "browser_outline", Description: "Read a page's outline again: the page as its accessibility tree reads, the elements to act on numbered [e12].", Schema: json.RawMessage(pageSchema)}, a.browserOutlineTool)
	a.offer(Tool{Name: "browser_click", Description: "Click an element of a page's outline, as a person would. Answers with the outline after.",
		Schema: json.RawMessage(`{"type":"object","properties":{"page":{"type":"string"},"element":{"type":"string","description":"The element's number in the outline, as e12."}},"required":["page","element"]}`)}, a.browserClickTool)
	a.offer(Tool{Name: "browser_type", Description: "Type text into an element of a page's outline, in place of what it holds, as a person would; with submit, press Enter after. Answers with the outline after.",
		Schema: json.RawMessage(`{"type":"object","properties":{"page":{"type":"string"},"element":{"type":"string","description":"The element's number in the outline, as e12."},"text":{"type":"string"},"submit":{"type":"boolean"}},"required":["page","element","text"]}`)}, a.browserTypeTool)
	a.offer(Tool{Name: "browser_navigate", Description: "Load an address in a page, or go back, forward or reload. Answers with the outline after.",
		Schema: json.RawMessage(`{"type":"object","properties":{"page":{"type":"string"},"url":{"type":"string"},"action":{"type":"string","enum":["back","forward","reload"]}},"required":["page"]}`)}, a.browserNavigateTool)
	a.offer(Tool{Name: "browser_screenshot", Description: "Take a picture of a page as it looks now. Answers with the path of a JPEG file, to read to see it.", Schema: json.RawMessage(pageSchema)}, a.browserScreenshotTool)
	a.offer(Tool{Name: "browser_console", Description: "Follow a page's console messages and uncaught errors, and read the latest. The first call starts following; while it follows, the site can tell the page is driven, so stop when done.",
		Schema: json.RawMessage(`{"type":"object","properties":{"page":{"type":"string"},"stop":{"type":"boolean","description":"Stop following the console."}},"required":["page"]}`)}, a.browserConsoleTool)
	a.offer(Tool{Name: "browser_evaluate", Description: "Run a JavaScript expression in a page and answer with its value, as JSON; a promise is awaited. The page's own scripts can see it run.",
		Schema: json.RawMessage(`{"type":"object","properties":{"page":{"type":"string"},"expression":{"type":"string"}},"required":["page","expression"]}`)}, a.browserEvaluateTool)
	a.offer(Tool{Name: "browser_media", Description: "Give a page files on this machine, played over and over, as its microphone and camera, for the next time it asks for them (getUserMedia); with neither, a person's devices again. Only pages of this machine or its network can have a microphone or camera.",
		Schema: json.RawMessage(`{"type":"object","properties":{"page":{"type":"string"},"microphone":{"type":"string","description":"An audio file's absolute path."},"camera":{"type":"string","description":"A video file's absolute path."}},"required":["page"]}`)}, a.browserMediaTool)
	a.offer(Tool{Name: "browser_close", Description: "Close a page.", Schema: json.RawMessage(pageSchema)}, a.browserCloseTool)
}

type pageArgs struct {
	Page       string `json:"page"`
	URL        string `json:"url"`
	Element    string `json:"element"`
	Text       string `json:"text"`
	Submit     bool   `json:"submit"`
	Action     string `json:"action"`
	Expression string `json:"expression"`
	Stop       bool   `json:"stop"`
	Microphone string `json:"microphone"`
	Camera     string `json:"camera"`
}

func (a *App) pageOf(raw json.RawMessage) (*tab, pageArgs, error) {
	var args pageArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, args, errors.New("malformed arguments")
	}
	t, err := a.browse.tab(args.Page)
	if err != nil {
		return nil, args, fmt.Errorf("no page %q is open; browser_pages lists them", args.Page)
	}
	a.browse.used()
	return t, args, nil
}

// outlined answers with what the page is and its outline.
func outlined(ctx context.Context, t *tab, said string) (string, error) {
	t.page.Settle(ctx, settleWait)
	outline, err := t.page.Outline(ctx)
	if err != nil {
		return "", err
	}
	var url, title string
	_ = t.page.Inspect(ctx, "location.href", &url)
	_ = t.page.Inspect(ctx, "document.title", &title)
	var b strings.Builder
	if said != "" {
		b.WriteString(said + "\n")
	}
	fmt.Fprintf(&b, "page %s: %s\n%s\n\n%s", t.row.GetId(), strconv.Quote(title), url, outline)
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

func (a *App) browserPagesTool(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
	a.browse.resume(ctx)
	a.browse.mu.Lock()
	tabs := make([]*tab, 0, len(a.browse.tabs))
	for _, t := range a.browse.tabs {
		tabs = append(tabs, t)
	}
	a.browse.mu.Unlock()
	if len(tabs) == 0 {
		return "No pages are open.", nil
	}
	var b strings.Builder
	for _, t := range tabs {
		t.mu.Lock()
		row := proto.Clone(t.row).(*apppb.BrowserTab)
		t.mu.Unlock()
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

// element finds element ref of the page, scrolled into view.
func element(ctx context.Context, t *tab, ref string) (browser.Box, error) {
	n, err := browser.ParseRef(ref)
	if err != nil {
		return browser.Box{}, err
	}
	box, err := t.page.Locate(ctx, n)
	if err != nil {
		return browser.Box{}, fmt.Errorf("element %s is not on the page; read its outline again", ref)
	}
	return box, nil
}

func (a *App) browserClickTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	t, args, err := a.pageOf(raw)
	if err != nil {
		return "", err
	}
	box, err := element(ctx, t, args.Element)
	if err != nil {
		return "", err
	}
	t.act("Clicking", &box)
	if err := t.page.Click(ctx, box); err != nil {
		return "", err
	}
	return outlined(ctx, t, "Clicked "+args.Element+".")
}

func (a *App) browserTypeTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	t, args, err := a.pageOf(raw)
	if err != nil {
		return "", err
	}
	box, err := element(ctx, t, args.Element)
	if err != nil {
		return "", err
	}
	t.act("Typing", &box)
	// Clicked into, as a person would; focused, where something covers it.
	if err := t.page.Click(ctx, box); err != nil {
		return "", err
	}
	n, _ := browser.ParseRef(args.Element)
	_ = t.page.Focus(ctx, n)
	if err := t.page.SelectAll(ctx); err != nil {
		return "", err
	}
	if err := t.page.Type(ctx, args.Text); err != nil {
		return "", err
	}
	if args.Submit {
		if err := t.page.Enter(ctx); err != nil {
			return "", err
		}
	}
	return outlined(ctx, t, "Typed into "+args.Element+".")
}

func (a *App) browserNavigateTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	t, args, err := a.pageOf(raw)
	if err != nil {
		return "", err
	}
	switch {
	case args.URL != "":
		address, err := webURL(args.URL)
		if err != nil {
			return "", errors.New("not an http or https address")
		}
		t.act("Opening "+address, nil)
		if err := t.page.Navigate(ctx, address); err != nil {
			return "", err
		}
	case args.Action == "back" || args.Action == "forward":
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
	case args.Action == "reload":
		t.act("Reloading", nil)
		if err := t.page.Reload(ctx); err != nil {
			return "", err
		}
	default:
		return "", errors.New("give a url or an action")
	}
	// The navigation has to begin before the page is read as loaded.
	time.Sleep(100 * time.Millisecond)
	return outlined(ctx, t, "")
}

func (a *App) browserScreenshotTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	t, _, err := a.pageOf(raw)
	if err != nil {
		return "", err
	}
	f, err := t.page.Snapshot(ctx, 80)
	if err != nil {
		return "", err
	}
	// One a page, gone with it, so there are never more than pages.
	file := a.browse.shot(t)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(file, f.JPEG, 0o600); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s (%v×%v CSS pixels)", file, f.Width, f.Height), nil
}

func (a *App) browserEvaluateTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	t, args, err := a.pageOf(raw)
	if err != nil {
		return "", err
	}
	t.act("Running a script", nil)
	var v json.RawMessage
	if err := t.page.Evaluate(ctx, args.Expression, &v); err != nil {
		return "", err
	}
	out := string(v)
	if out == "" {
		out = "undefined"
	}
	if len(out) > maxEvaluated {
		out = out[:maxEvaluated] + "…"
	}
	return out, nil
}

func (a *App) browserConsoleTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	t, args, err := a.pageOf(raw)
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	was := t.agentConsole
	t.agentConsole = !args.Stop
	list := append([]*apppb.BrowserConsoleMessage(nil), t.console...)
	t.mu.Unlock()
	if err := t.followConsole(ctx); err != nil {
		return "", err
	}
	switch {
	case args.Stop:
		return "No longer following the console.", nil
	case !was:
		return "Following the console from now; read it again after the page has run. While it is followed the site can tell the page is driven, so stop when done.", nil
	case len(list) == 0:
		return "The console is empty.", nil
	}
	var b strings.Builder
	for _, m := range list {
		fmt.Fprintf(&b, "%s %s", m.GetLevel(), m.GetText())
		if m.GetSource() != "" {
			fmt.Fprintf(&b, " (%s)", m.GetSource())
		}
		b.WriteByte('\n')
	}
	return b.String(), nil
}

func (a *App) browserCloseTool(ctx context.Context, _ string, raw json.RawMessage) (string, error) {
	t, _, err := a.pageOf(raw)
	if err != nil {
		return "", err
	}
	if err := a.browse.close(ctx, t); err != nil {
		return "", err
	}
	return "Closed.", nil
}

func (a *App) browserMediaTool(_ context.Context, _ string, raw json.RawMessage) (string, error) {
	t, args, err := a.pageOf(raw)
	if err != nil {
		return "", err
	}
	audio, err := readMediaFile(args.Microphone)
	if err != nil {
		return "", err
	}
	video, err := readMediaFile(args.Camera)
	if err != nil {
		return "", err
	}
	t.setMediaFiles(audio, video)
	if audio == nil && video == nil {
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
