package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/browser"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	browserOpenQuery       = "browser.open"
	browserListQuery       = "browser.list"
	browserOutlineQuery    = "browser.outline"
	browserActQuery        = "browser.act"
	browserScreenshotQuery = "browser.screenshot"
	browserEvaluateCommand = "browser.evaluate"
	browserConsoleCommand  = "browser.console"
	browserMediaCommand    = "browser.media"
	browserDownloadQuery   = "browser.download"
	browserSelectedQuery   = "browser.selection"
	browserCheckQuery      = "browser.check"
	browserViewChannel     = "browser.view"
)

// errNotDevice refuses all but the Network's devices: the browser reaches
// what the Node's machine does, its local network included.
var errNotDevice = &state.Rejection{Code: "forbidden", Message: "only the Network's devices use the browser"}

type browserOpener struct{ bs *browsing }

func (h browserOpener) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !device(peer) {
		return nil, errNotDevice
	}
	var q apppb.BrowserOpen
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed browser.open query")
	}
	row, err := h.bs.open(ctx, q.GetUrl())
	if err != nil {
		return nil, err
	}
	return proto.Marshal(row)
}

type browserDownloader struct{ bs *browsing }

func (h browserDownloader) Query(ctx context.Context, peer keywire.Peer, _ []byte) ([]byte, error) {
	if !device(peer) {
		return nil, errNotDevice
	}
	row, err := h.bs.download(ctx)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(row)
}

// browserChecker answers "browser.check": the Node looks for a browser
// now, tells devices, and answers with what it found.
type browserChecker struct{ bs *browsing }

func (h browserChecker) Query(ctx context.Context, peer keywire.Peer, _ []byte) ([]byte, error) {
	if !device(peer) {
		return nil, errNotDevice
	}
	if err := h.bs.publish(ctx); err != nil {
		return nil, err
	}
	return proto.Marshal(h.bs.row())
}

type browserSelection struct{ bs *browsing }

func (h browserSelection) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !device(peer) {
		return nil, errNotDevice
	}
	var q apppb.BrowserSelection
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed browser.selection query")
	}
	t, err := h.bs.tab(q.GetTab())
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	var viewing *viewer
	var generation uint64
	for v := range t.viewers {
		active, version := v.viewingVersion()
		if v.device == peer.Key && active {
			viewing, generation = v, version
			break
		}
	}
	t.mu.Unlock()
	if viewing == nil {
		return nil, &state.Rejection{Code: "forbidden", Message: "only an active viewer may copy this page"}
	}
	ctx, cancel := context.WithTimeout(ctx, browserCall)
	defer cancel()
	letter := "c"
	if q.GetCut() {
		letter = "x"
	}
	clip, _, err := t.page.ClipboardKey(ctx, browser.Key{Type: "rawKeyDown", Key: letter, Code: "Key" + strings.ToUpper(letter), KeyCode: int(strings.ToUpper(letter)[0])})
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	_, connected := t.viewers[viewing]
	active, version := viewing.viewingVersion()
	t.mu.Unlock()
	if !connected || !active || version != generation {
		return proto.Marshal(&apppb.BrowserSelected{Clipboard: &apppb.BrowserClipboard{}})
	}
	return proto.Marshal(&apppb.BrowserSelected{Clipboard: viewing.offer(clip, generation)})
}

func (bs *browsing) list(ctx context.Context) []*apppb.BrowserTab {
	bs.resume(ctx)
	bs.mu.Lock()
	tabs := make([]*tab, 0, len(bs.tabs))
	for _, t := range bs.tabs {
		tabs = append(tabs, t)
	}
	bs.mu.Unlock()
	rows := make([]*apppb.BrowserTab, 0, len(tabs))
	for _, t := range tabs {
		t.mu.Lock()
		rows = append(rows, proto.Clone(t.row).(*apppb.BrowserTab))
		t.mu.Unlock()
	}
	slices.SortFunc(rows, func(a, b *apppb.BrowserTab) int { return cmp.Compare(a.GetId(), b.GetId()) })
	return rows
}

type browserLister struct{ bs *browsing }

func (h browserLister) Query(ctx context.Context, peer keywire.Peer, _ []byte) ([]byte, error) {
	if !device(peer) {
		return nil, errNotDevice
	}
	return proto.Marshal(&apppb.BrowserTabs{Tabs: h.bs.list(ctx)})
}

func outlinePage(ctx context.Context, t *tab) (*apppb.BrowserOutline, error) {
	t.page.Settle(ctx, settleWait)
	outline, err := t.page.Outline(ctx)
	if err != nil {
		return nil, err
	}
	var url, title string
	_ = t.page.Inspect(ctx, "location.href", &url)
	_ = t.page.Inspect(ctx, "document.title", &title)
	return &apppb.BrowserOutline{Tab: t.row.GetId(), Url: url, Title: title, Outline: outline}, nil
}

type browserOutliner struct{ bs *browsing }

func (h browserOutliner) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !device(peer) {
		return nil, errNotDevice
	}
	var q apppb.BrowserOutlineRequest
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed browser.outline query")
	}
	t, err := h.bs.tab(q.GetTab())
	if err != nil {
		return nil, err
	}
	h.bs.used()
	ctx, cancel := context.WithTimeout(ctx, browserCall)
	defer cancel()
	out, err := outlinePage(ctx, t)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

func targetBox(ctx context.Context, t *tab, target *apppb.BrowserTarget) (browser.Box, int, string, error) {
	if target == nil {
		return browser.Box{}, 0, "", invalid("target required")
	}
	switch k := target.GetKind().(type) {
	case *apppb.BrowserTarget_Ref:
		n, err := browser.ParseRef(k.Ref)
		if err != nil {
			return browser.Box{}, 0, "", invalid(err.Error())
		}
		box, err := t.page.Locate(ctx, n)
		if err != nil {
			return browser.Box{}, 0, "", &state.Rejection{Code: "not_found", Message: fmt.Sprintf("element %s is not on the page; read its outline again", k.Ref)}
		}
		return box, n, k.Ref, nil
	case *apppb.BrowserTarget_Point:
		p := k.Point
		if p == nil || math.IsNaN(p.GetX()) || math.IsInf(p.GetX(), 0) || p.GetX() < 0 ||
			math.IsNaN(p.GetY()) || math.IsInf(p.GetY(), 0) || p.GetY() < 0 {
			return browser.Box{}, 0, "", invalid("point requires non-negative finite x and y")
		}
		return browser.Box{X: p.GetX(), Y: p.GetY()}, 0, fmt.Sprintf("(%g, %g)", p.GetX(), p.GetY()), nil
	default:
		return browser.Box{}, 0, "", invalid("target must specify ref or point")
	}
}

func actClick(ctx context.Context, t *tab, target *apppb.BrowserTarget) (string, error) {
	box, _, label, err := targetBox(ctx, t, target)
	if err != nil {
		return "", err
	}
	t.act("Clicking", &box)
	if err := t.page.Click(ctx, box); err != nil {
		return "", err
	}
	return "Clicked " + label + ".", nil
}

func actType(ctx context.Context, t *tab, target *apppb.BrowserTarget, text string, submit bool) (string, error) {
	box, ref, label, err := targetBox(ctx, t, target)
	if err != nil {
		return "", err
	}
	t.act("Typing", &box)
	// Clicked into, as a person would; focused, where something covers it.
	if err := t.page.Click(ctx, box); err != nil {
		return "", err
	}
	if ref > 0 {
		_ = t.page.Focus(ctx, ref)
	}
	if err := t.page.SelectAll(ctx); err != nil {
		return "", err
	}
	if err := t.page.Type(ctx, text); err != nil {
		return "", err
	}
	if submit {
		if err := t.page.Enter(ctx); err != nil {
			return "", err
		}
	}
	return "Typed into " + label + ".", nil
}

type browserActor struct{ bs *browsing }

func (h browserActor) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !device(peer) {
		return nil, errNotDevice
	}
	var q apppb.BrowserAct
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed browser.act")
	}
	t, err := h.bs.tab(q.GetTab())
	if err != nil {
		return nil, err
	}
	h.bs.used()
	ctx, cancel := context.WithTimeout(ctx, browserCall)
	defer cancel()
	navigated := false
	closed := false
	switch k := q.GetKind().(type) {
	case *apppb.BrowserAct_Navigate:
		address, err := webURL(k.Navigate)
		if err != nil {
			return nil, err
		}
		err = t.page.Navigate(ctx, address)
		t.mu.Lock()
		t.row.Error = ""
		if err != nil {
			t.row.Error = err.Error()
		}
		t.mu.Unlock()
		t.refresh(ctx)
		navigated = true
	case *apppb.BrowserAct_Go:
		if err := t.page.Go(ctx, int(k.Go)); errors.Is(err, browser.ErrNoEntry) {
			return nil, invalid("no page that far in the history")
		} else if err != nil {
			return nil, err
		}
		navigated = true
	case *apppb.BrowserAct_Reload:
		if err := t.page.Reload(ctx); err != nil {
			return nil, err
		}
		navigated = true
	case *apppb.BrowserAct_Close:
		if err := h.bs.close(ctx, t); err != nil {
			return nil, err
		}
		closed = true
	case *apppb.BrowserAct_Dark:
		scheme := "light"
		if k.Dark {
			scheme = "dark"
		}
		if err := t.page.Call(ctx, "Emulation.setEmulatedMedia", map[string]any{
			"features": []map[string]string{{"name": "prefers-color-scheme", "value": scheme}},
		}, nil); err != nil {
			return nil, err
		}
		t.mu.Lock()
		t.row.Dark = k.Dark
		row := proto.Clone(t.row).(*apppb.BrowserTab)
		t.mu.Unlock()
		t.save(ctx, row)
	case *apppb.BrowserAct_Click:
		if k.Click == nil {
			return nil, invalid("click requires target")
		}
		if _, err := actClick(ctx, t, k.Click.GetTarget()); err != nil {
			return nil, err
		}
	case *apppb.BrowserAct_Type:
		if k.Type == nil {
			return nil, invalid("type requires target")
		}
		if _, err := actType(ctx, t, k.Type.GetTarget(), k.Type.GetText(), k.Type.GetSubmit()); err != nil {
			return nil, err
		}
	default:
		return nil, invalid("browser.act names no act")
	}
	if !q.GetOutline() || closed {
		return nil, nil
	}
	if navigated {
		time.Sleep(100 * time.Millisecond)
	}
	out, err := outlinePage(ctx, t)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

func screenshotPage(ctx context.Context, t *tab, quality int) (*apppb.BrowserScreenshot, error) {
	if quality < 0 || quality > 100 {
		return nil, invalid("quality must be between 0 and 100")
	}
	if quality == 0 {
		quality = 80
	}
	f, err := t.page.Snapshot(ctx, quality)
	if err != nil {
		return nil, err
	}
	return &apppb.BrowserScreenshot{Jpeg: f.JPEG, Width: int32(f.Width), Height: int32(f.Height)}, nil
}

type browserScreenshotter struct{ bs *browsing }

func (h browserScreenshotter) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !device(peer) {
		return nil, errNotDevice
	}
	var q apppb.BrowserScreenshotRequest
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed browser.screenshot query")
	}
	t, err := h.bs.tab(q.GetTab())
	if err != nil {
		return nil, err
	}
	h.bs.used()
	ctx, cancel := context.WithTimeout(ctx, browserCall)
	defer cancel()
	shot, err := screenshotPage(ctx, t, int(q.GetQuality()))
	if err != nil {
		return nil, err
	}
	return proto.Marshal(shot)
}

func evaluatePage(ctx context.Context, t *tab, expression string) (string, error) {
	if strings.TrimSpace(expression) == "" {
		return "", invalid("expression required")
	}
	t.act("Running a script", nil)
	var v json.RawMessage
	if err := t.page.Evaluate(ctx, expression, &v); err != nil {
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

type browserEvaluator struct{ bs *browsing }

func (h browserEvaluator) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !device(peer) {
		return nil, errNotDevice
	}
	var q apppb.BrowserEvaluate
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed browser.evaluate")
	}
	t, err := h.bs.tab(q.GetTab())
	if err != nil {
		return nil, err
	}
	h.bs.used()
	ctx, cancel := context.WithTimeout(ctx, browserCall)
	defer cancel()
	val, err := evaluatePage(ctx, t, q.GetExpression())
	if err != nil {
		return nil, err
	}
	return proto.Marshal(&apppb.BrowserEvaluated{Value: val})
}

func consolePage(ctx context.Context, t *tab, stop bool) (*apppb.BrowserConsoleResult, error) {
	t.mu.Lock()
	was := t.agentConsole
	t.agentConsole = !stop
	list := make([]*apppb.BrowserConsoleMessage, len(t.console))
	for i, m := range t.console {
		list[i] = proto.CloneOf(m)
	}
	t.mu.Unlock()
	if err := t.followConsole(ctx); err != nil {
		return nil, err
	}
	return &apppb.BrowserConsoleResult{
		Started:  !stop && !was,
		Stopped:  stop,
		Messages: list,
	}, nil
}

type browserConsoler struct{ bs *browsing }

func (h browserConsoler) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !device(peer) {
		return nil, errNotDevice
	}
	var q apppb.BrowserConsoleRequest
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed browser.console")
	}
	t, err := h.bs.tab(q.GetTab())
	if err != nil {
		return nil, err
	}
	h.bs.used()
	ctx, cancel := context.WithTimeout(ctx, browserCall)
	defer cancel()
	res, err := consolePage(ctx, t, q.GetStop())
	if err != nil {
		return nil, err
	}
	return proto.Marshal(res)
}

func mediaPage(t *tab, microphone, camera string) (bool, error) {
	audio, err := readMediaFile(microphone)
	if err != nil {
		return false, invalid(err.Error())
	}
	video, err := readMediaFile(camera)
	if err != nil {
		return false, invalid(err.Error())
	}
	t.setMediaFiles(audio, video)
	return audio == nil && video == nil, nil
}

type browserMediar struct{ bs *browsing }

func (h browserMediar) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !device(peer) {
		return nil, errNotDevice
	}
	var q apppb.BrowserMediaRequest
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed browser.media")
	}
	t, err := h.bs.tab(q.GetTab())
	if err != nil {
		return nil, err
	}
	h.bs.used()
	if _, err := mediaPage(t, q.GetMicrophone(), q.GetCamera()); err != nil {
		return nil, err
	}
	return nil, nil
}

// viewBrowser serves channel "browser.view": the page's frames and dialogs
// out, a person's input in.
func (bs *browsing) viewBrowser(ctx context.Context, peer keywire.Peer, payload []byte, ch state.Channel) error {
	if !device(peer) {
		return errNotDevice
	}
	var q apppb.BrowserView
	if err := proto.Unmarshal(payload, &q); err != nil {
		return invalid("malformed browser.view")
	}
	t, err := bs.tab(q.GetTab())
	if err != nil {
		return err
	}
	v := newViewer()
	v.device = peer.Key
	v.codecs = streamable(q.GetCodecs())
	v.quality = q.GetQuality()
	v.video = len(v.codecs) > 0
	if err := t.watch(ctx, v); err != nil {
		t.unwatch(context.WithoutCancel(ctx), v)
		return err
	}
	defer t.unwatch(context.WithoutCancel(ctx), v)
	done := t.done
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// A page closing ends a send waiting on a client that reads slowly.
	go func() {
		select {
		case <-done:
			cancel()
		case <-ctx.Done():
		}
	}()
	closed := func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
	inputs := make(chan error, 1)
	go func() { inputs <- t.take(ctx, v, ch) }()
	for {
		select {
		case <-v.wake:
		case err := <-inputs:
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		case <-ctx.Done():
			if closed() {
				return &state.Rejection{Code: "not_found", Message: "the page closed"}
			}
			return nil
		}
		for _, out := range v.take() {
			if _, clipboard := out.GetKind().(*apppb.BrowserScreen_Clipboard); clipboard && !v.isViewing() {
				continue
			}
			b, err := proto.Marshal(out)
			if err != nil {
				return err
			}
			if err := ch.Send(ctx, b); err != nil {
				if closed() {
					return &state.Rejection{Code: "not_found", Message: "the page closed"}
				}
				return err
			}
		}
	}
}

var pointerTypes = map[string]string{"move": "mouseMoved", "down": "mousePressed", "up": "mouseReleased"}

func (t *tab) input(ctx context.Context, v *viewer, in *apppb.BrowserInput) error {
	switch k := in.GetKind().(type) {
	case *apppb.BrowserInput_Viewing:
		v.setViewing(k.Viewing)
		// Who looks decides the picture.
		t.stream(ctx, false)
		return nil
	case *apppb.BrowserInput_Quality:
		t.mu.Lock()
		v.quality = k.Quality
		t.mu.Unlock()
		t.stream(ctx, false)
		return nil
	case *apppb.BrowserInput_Pointer:
		p := k.Pointer
		typ := pointerTypes[p.GetType()]
		if typ == "" {
			return invalid("unknown pointer event")
		}
		button := p.GetButton()
		if button == "" {
			button = "none"
		}
		return t.page.Mouse(ctx, browser.Mouse{Type: typ, X: p.GetX(), Y: p.GetY(), Button: button, Buttons: int(p.GetButtons()), Modifiers: int(p.GetModifiers()), Clicks: int(p.GetClickCount())})
	case *apppb.BrowserInput_Wheel:
		w := k.Wheel
		return t.page.Mouse(ctx, browser.Mouse{Type: "mouseWheel", X: w.GetX(), Y: w.GetY(), DeltaX: w.GetDeltaX(), DeltaY: w.GetDeltaY(), Modifiers: int(w.GetModifiers())})
	case *apppb.BrowserInput_Key:
		key := k.Key
		typ := "keyUp"
		if key.GetType() == "down" {
			typ = "rawKeyDown"
			if key.GetText() != "" {
				typ = "keyDown"
			}
		}
		event := browser.Key{Type: typ, Key: key.GetKey(), Code: key.GetCode(), KeyCode: int(key.GetKeyCode()), Modifiers: int(key.GetModifiers()), Text: key.GetText(), Repeat: key.GetRepeat()}
		letter := strings.ToLower(key.GetKey())
		// A paste comes as a clipboard input only: a paste key would paste
		// the browser's own clipboard, which a copy may have left.
		if pasteKey(letter, key.GetCode(), key.GetModifiers()) {
			return nil
		}
		if key.GetType() == "down" && !key.GetRepeat() && key.GetModifiers()&(browser.Ctrl|browser.Meta) != 0 && key.GetModifiers()&(browser.Alt|browser.Shift) == 0 && (letter == "c" || letter == "x") {
			clip, copied, err := t.page.ClipboardKey(ctx, event)
			if err != nil {
				return err
			}
			if copied {
				_, generation := v.viewingVersion()
				v.put("clipboard", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Clipboard{Clipboard: v.offer(clip, generation)}})
			}
			return nil
		}
		return t.page.Key(ctx, event)
	case *apppb.BrowserInput_Composition:
		c := k.Composition
		return t.page.Compose(ctx, c.GetText(), int(c.GetSelectionStart()), int(c.GetSelectionEnd()))
	case *apppb.BrowserInput_Keyframe:
		t.streamKey(ctx)
		return nil
	case *apppb.BrowserInput_Clipboard:
		clip, done, err := v.pastePart(k.Clipboard)
		if err != nil || !done {
			return err
		}
		return t.page.Paste(ctx, clip)
	case *apppb.BrowserInput_Text:
		return t.page.Insert(ctx, k.Text)
	case *apppb.BrowserInput_Resize:
		return t.resize(ctx, k.Resize)
	case *apppb.BrowserInput_MediaAnswer:
		return t.mediaAnswer(ctx, v, k.MediaAnswer)
	case *apppb.BrowserInput_MediaChunk:
		return t.mediaChunk(ctx, v, k.MediaChunk)
	case *apppb.BrowserInput_MediaFile:
		return t.mediaFilePart(v, k.MediaFile)
	case *apppb.BrowserInput_Console:
		t.mu.Lock()
		v.console = k.Console
		t.mu.Unlock()
		return t.followConsole(ctx)
	case *apppb.BrowserInput_Select:
		// Answered, the list is gone for every viewer.
		t.show("select", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Select{Select: &apppb.BrowserSelect{}}})
		if k.Select.GetCancel() {
			return t.page.Choose(ctx, nil)
		}
		return t.page.Choose(ctx, k.Select.GetValues())
	case *apppb.BrowserInput_Dialog:
		return t.page.Call(ctx, "Page.handleJavaScriptDialog", map[string]any{"accept": k.Dialog.GetAccept(), "promptText": k.Dialog.GetText()}, nil)
	case nil:
		// A kind of another version, as a client's of before a field
		// moved: dropped, not the view with it.
		return nil
	}
	return invalid("unknown browser input")
}

// pasteKey says a key is a paste shortcut: Ctrl or Meta with V, whatever
// else is held, or Shift with Insert.
func pasteKey(letter, code string, modifiers int32) bool {
	switch {
	case modifiers&(browser.Ctrl|browser.Meta) != 0 && (letter == "v" || code == "KeyV"):
		return true
	case modifiers&browser.Shift != 0 && (letter == "insert" || code == "Insert"):
		return true
	}
	return false
}
