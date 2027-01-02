package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/browser"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// frameQuality is the JPEG quality frames are sent at.
const frameQuality = 70

// tab is one page open in the browser.
type tab struct {
	bs   *browsing
	page *browser.Page
	// poke asks follow to read the page's state again.
	poke chan struct{}

	mu                 sync.Mutex
	row                *apppb.BrowserTab
	viewers            map[*viewer]struct{}
	viewport           browser.Viewport
	viewportGen        uint64
	resizingTo         browser.Viewport
	pendingResizeFrame *apppb.BrowserScreen
	// resizing serializes viewport changes to the browser so an earlier
	// resize cannot land after a newer one while still respecting ctx.
	resizingOnce sync.Once
	resizing     chan struct{}
	// streamGen counts the streams started, to tell them apart.
	streamGen uint64
	// starting has the page's stream start and stop one at a time, the
	// browser's part included: a start decided first could otherwise
	// replace, in the browser, one decided since.
	starting sync.Mutex
	// shown is the latest of each kind of what the page looks like, for a
	// viewer joining: its frame, dialog, cursor, caret and select list.
	shown map[string]*apppb.BrowserScreen
	// console holds the page's latest console messages.
	console []*apppb.BrowserConsoleMessage
	logged  int
	// agentConsole says an agent follows the console; a viewer says so of
	// itself.
	agentConsole bool
	media        tabMedia
	// acting clears what an agent is shown doing, once done.
	acting *time.Timer
	// casting says frames go, for viewers that take no video;
	// streaming is the video, for those that do.
	casting   bool
	streaming tabStream
	ended     bool
	// done closes as the page closes.
	done chan struct{}
}

// viewer is one client looking at the page: it holds what it has not
// sent yet, only the latest of each kind.
// maxTabViewers bounds the viewers of a page at once.
const maxTabViewers = 16

type viewer struct {
	device  keywire.Key
	mu      sync.Mutex
	pending map[string]*apppb.BrowserScreen
	wake    chan struct{}
	// viewing gates clipboard delivery, independently of media and video.
	viewing           bool
	viewingGeneration uint64
	// console says it follows the page's console, and video that it takes
	// the page as video, not frames; under the tab's mu.
	console bool
	video   bool
	// codecs are those of the video it decodes, the one preferred first.
	codecs []string
	// pieces are the video's not sent yet, in order, from a key piece or
	// one sent before: keyed says there was one, else it waits for one.
	pieces     []*apppb.BrowserScreen
	piecesSize int
	keyed      bool
	// copied is what it copied, for it to read, and pasting what it is
	// pasting; under mu, both dropped once it stops viewing.
	copied  *copiedClip
	pasting *pastingClip
	// quality is the picture it asks for, under the tab's mu.
	quality apppb.BrowserQuality
}

func newViewer() *viewer {
	return &viewer{pending: map[string]*apppb.BrowserScreen{}, wake: make(chan struct{}, 1)}
}

func (v *viewer) put(kind string, s *apppb.BrowserScreen) {
	v.mu.Lock()
	if kind == "clipboard" && !v.viewing {
		v.mu.Unlock()
		return
	}
	// Once its video goes, frames are of the past.
	if kind == "frame" && v.keyed {
		v.mu.Unlock()
		return
	}
	v.pending[kind] = s
	v.mu.Unlock()
	select {
	case v.wake <- struct{}{}:
	default:
	}
}

// setViewing drops pending clipboard data as soon as the viewer leaves.
func (v *viewer) setViewing(viewing bool) {
	v.mu.Lock()
	if v.viewing != viewing {
		v.viewingGeneration++
	}
	v.viewing = viewing
	if !viewing {
		delete(v.pending, "clipboard")
		v.dropCopied()
		v.pasting = nil
	}
	v.mu.Unlock()
}

func (v *viewer) viewingVersion() (bool, uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.viewing, v.viewingGeneration
}

func (v *viewer) isViewing() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.viewing
}

// take returns pending control state and one video piece. The rest stays
// queued so a slow send cannot hide it from backpressure or cursor updates.
func (v *viewer) take() []*apppb.BrowserScreen {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]*apppb.BrowserScreen, 0, len(v.pending))
	for _, kind := range screenKinds {
		if s := v.pending[kind]; s != nil {
			out = append(out, s)
		}
	}
	clear(v.pending)
	if len(v.pieces) > 0 {
		piece := v.pieces[0]
		out = append(out, piece)
		v.pieces[0] = nil
		v.pieces = v.pieces[1:]
		v.piecesSize -= len(piece.GetVideo().GetData())
		if len(v.pieces) > 0 {
			select {
			case v.wake <- struct{}{}:
			default:
			}
		}
	}
	return out
}

// screenKinds are sent in this order: the frame last, as the largest.
var screenKinds = []string{"dialog", "select", "media", "agent", "clipboard", "cursor", "caret", "console", "frame"}

// show tells every viewer s, the latest of its kind.
func (t *tab) show(kind string, s *apppb.BrowserScreen) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.showLocked(kind, s)
}

func (t *tab) showLocked(kind string, s *apppb.BrowserScreen) {
	t.shown[kind] = s
	for v := range t.viewers {
		v.put(kind, s)
	}
}

// seen takes what the page's helper saw.
func (t *tab) seen(s browser.Seen) {
	box := func(b *browser.Box) *apppb.BrowserBox {
		if b == nil {
			return &apppb.BrowserBox{}
		}
		return &apppb.BrowserBox{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}
	}
	switch s.Kind {
	case "cursor":
		t.show("cursor", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Cursor{Cursor: s.Cursor}})
	case "caret":
		t.show("caret", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Caret{Caret: box(s.Box)}})
	case "select":
		sel := &apppb.BrowserSelect{Box: box(s.Box), Multiple: s.Multiple}
		for _, o := range s.Options {
			sel.Options = append(sel.Options, &apppb.BrowserOption{Label: o.Label, Value: o.Value, Disabled: o.Disabled, Selected: o.Selected})
		}
		t.show("select", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Select{Select: sel}})
	case "media":
		t.mediaAsked(s)
	case "media-end":
		t.mediaEnded()
	}
}

// event takes the page's events, on the browser's reading goroutine.
func (t *tab) event(e browser.Event) {
	switch e.Method {
	case "Page.frameNavigated", "Page.navigatedWithinDocument", "Page.loadEventFired",
		"Page.domContentEventFired", "Page.frameStartedLoading", "Page.frameStoppedLoading":
		if e.Method == "Page.frameNavigated" {
			var n struct {
				Frame struct {
					ParentID string `json:"parentId"`
				} `json:"frame"`
			}
			if json.Unmarshal(e.Params, &n) == nil && n.Frame.ParentID == "" {
				t.mediaGone()
			}
		}
		select {
		case t.poke <- struct{}{}:
		default:
		}
	case "Page.javascriptDialogOpening":
		var d struct {
			Message       string `json:"message"`
			Type          string `json:"type"`
			DefaultPrompt string `json:"defaultPrompt"`
		}
		if json.Unmarshal(e.Params, &d) == nil {
			t.setDialog(&apppb.BrowserDialog{Type: d.Type, Message: d.Message, DefaultText: d.DefaultPrompt})
		}
	case "Page.javascriptDialogClosed":
		t.setDialog(&apppb.BrowserDialog{})
	case "Runtime.consoleAPICalled":
		var c struct {
			Type string `json:"type"`
			Args []struct {
				Value       any    `json:"value"`
				Description string `json:"description"`
			} `json:"args"`
			Stack struct {
				Frames []struct {
					URL  string `json:"url"`
					Line int    `json:"lineNumber"`
				} `json:"callFrames"`
			} `json:"stackTrace"`
		}
		if json.Unmarshal(e.Params, &c) != nil {
			return
		}
		var parts []string
		for _, a := range c.Args {
			if a.Value != nil {
				parts = append(parts, fmt.Sprint(a.Value))
			} else {
				parts = append(parts, a.Description)
			}
		}
		source := ""
		if len(c.Stack.Frames) > 0 {
			f := c.Stack.Frames[0]
			source = fmt.Sprintf("%s:%d", path.Base(f.URL), f.Line+1)
		}
		level := map[string]string{"error": "error", "assert": "error", "warning": "warning", "info": "info"}[c.Type]
		if level == "" {
			level = "log"
		}
		t.log(level, strings.Join(parts, " "), source)
	case "Runtime.exceptionThrown":
		var x struct {
			Details struct {
				Text      string `json:"text"`
				URL       string `json:"url"`
				Line      int    `json:"lineNumber"`
				Exception struct {
					Description string `json:"description"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		}
		if json.Unmarshal(e.Params, &x) == nil {
			text := x.Details.Exception.Description
			if text == "" {
				text = x.Details.Text
			}
			source := ""
			if x.Details.URL != "" {
				source = fmt.Sprintf("%s:%d", path.Base(x.Details.URL), x.Details.Line+1)
			}
			t.log("error", text, source)
		}
	}
}

const (
	// maxConsole bounds the console messages a page keeps, and
	// maxConsoleText one's text.
	maxConsole     = 200
	maxConsoleText = 2 << 10
)

// log keeps a console message and shows the latest to viewers.
func (t *tab) log(level, text, source string) {
	t.mu.Lock()
	t.logged++
	m := &apppb.BrowserConsoleMessage{Id: strconv.Itoa(t.logged), Level: level, Text: truncate(text, maxConsoleText), Source: source}
	t.console = append(t.console, m)
	if len(t.console) > maxConsole {
		t.console = slices.Clone(t.console[len(t.console)-maxConsole:])
	}
	list := slices.Clone(t.console)
	t.mu.Unlock()
	t.show("console", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Console{Console: &apppb.BrowserConsole{Messages: list}}})
}

// act shows viewers what an agent is doing in the page, on target if
// any, until a moment after it is done.
func (t *tab) act(action string, target *browser.Box) {
	a := &apppb.BrowserAgentAct{Action: action}
	if target != nil {
		a.Target = &apppb.BrowserBox{X: target.X, Y: target.Y, Width: target.Width, Height: target.Height}
	}
	t.show("agent", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Agent{Agent: a}})
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.acting != nil {
		t.acting.Stop()
	}
	t.acting = time.AfterFunc(actShown, func() {
		t.show("agent", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Agent{Agent: &apppb.BrowserAgentAct{}}})
	})
}

// actShown is how long an agent's act stays shown after it began.
const actShown = 1500 * time.Millisecond

func (t *tab) setDialog(d *apppb.BrowserDialog) {
	t.show("dialog", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Dialog{Dialog: d}})
}

// follow reads the page's state each time it changes, until it ends.
func (t *tab) follow() {
	for {
		select {
		case <-t.poke:
		case <-t.done:
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), browserCall)
		t.refresh(ctx)
		cancel()
	}
}

// refresh reads the page's address, title and history, and publishes them.
func (t *tab) refresh(ctx context.Context) {
	var h struct {
		Current int `json:"currentIndex"`
		Entries []struct {
			URL   string `json:"url"`
			Title string `json:"title"`
		} `json:"entries"`
	}
	if err := t.page.Call(ctx, "Page.getNavigationHistory", nil, &h); err != nil || h.Current < 0 || h.Current >= len(h.Entries) {
		return
	}
	var loading bool
	_ = t.page.Inspect(ctx, `document.readyState !== "complete"`, &loading)
	t.mu.Lock()
	if t.ended {
		t.mu.Unlock()
		return
	}
	cur := h.Entries[h.Current]
	if cur.URL != "about:blank" || t.row.GetUrl() == "" {
		t.row.Url = cur.URL
	}
	t.row.Title = cur.Title
	t.row.Loading = loading
	t.row.CanBack = h.Current > 0
	t.row.CanForward = h.Current < len(h.Entries)-1
	row := proto.Clone(t.row).(*apppb.BrowserTab)
	t.mu.Unlock()
	t.save(ctx, row)
}

func (t *tab) save(ctx context.Context, row *apppb.BrowserTab) {
	b, err := proto.Marshal(row)
	if err != nil {
		return
	}
	_ = t.bs.a.update(ctx, func(tx state.Tx) error { return tx.Put(browserTabsName, row.GetId(), b) })
}

// end stops following the page, as it closes.
func (t *tab) end() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ended {
		return
	}
	t.ended = true
	t.pendingResizeFrame = nil
	close(t.done)
}

func (t *tab) watched() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.viewers) > 0
}

// watch adds v, streaming the page while anyone looks: as video to those
// that take it, else in frames.
func (t *tab) watch(ctx context.Context, v *viewer) error {
	t.mu.Lock()
	// Each viewer may hold a copy and a paste of up to 13 MiB each.
	if len(t.viewers) >= maxTabViewers {
		t.mu.Unlock()
		return &state.Rejection{Code: "limit", Message: "too many viewers of this page"}
	}
	t.viewers[v] = struct{}{}
	for kind, s := range t.shown {
		v.put(kind, s)
	}
	v.put("media", t.mediaScreen(v))
	// In no codec the others decode too, it takes frames.
	if v.video && len(t.codecsLocked()) == 0 {
		v.video = false
	}
	video := v.video
	t.mu.Unlock()
	t.bs.mu.Lock()
	if t.bs.idle != nil {
		t.bs.idle.Stop()
	}
	t.bs.mu.Unlock()
	if video {
		if t.stream(ctx, false) {
			// Something to see until its first piece.
			t.snapshot(ctx, t.viewportVersion())
		} else {
			t.streamKey(ctx)
		}
	}
	return t.cast(ctx)
}

// cast sends frames while a viewer takes no video, and only then.
func (t *tab) cast(ctx context.Context) error {
	t.mu.Lock()
	wanted := false
	for v := range t.viewers {
		wanted = wanted || !v.video
	}
	wanted = wanted && !t.ended
	change := wanted != t.casting
	t.casting = wanted
	gen := t.viewportGen
	t.mu.Unlock()
	switch {
	case !change:
		return nil
	case wanted:
		if err := t.page.Watch(ctx, frameQuality, t.screencastFrame); err != nil {
			return err
		}
		t.snapshot(ctx, gen)
		return nil
	default:
		return t.page.Unwatch(ctx)
	}
}

// followConsole follows the page's console while an agent or a viewer
// asks to, and only then: while it does, the page's site can tell.
func (t *tab) followConsole(ctx context.Context) error {
	t.mu.Lock()
	on := t.agentConsole
	for v := range t.viewers {
		on = on || v.console
	}
	t.mu.Unlock()
	return t.page.Console(ctx, on)
}

func (t *tab) viewportVersion() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.viewportGen
}

// snapshot shows viewers the page as it is now, unless a resize has
// superseded gen.
func (t *tab) snapshot(ctx context.Context, gen uint64) {
	if f, err := t.page.Snapshot(ctx, frameQuality); err == nil {
		t.snapshotFrame(f, gen)
	}
}

// unwatch removes v, stopping the frames and the video once nobody
// takes them.
func (t *tab) unwatch(ctx context.Context, v *viewer) {
	t.mu.Lock()
	delete(t.viewers, v)
	t.mu.Unlock()
	v.leave()
	_ = t.cast(ctx)
	t.unstream(ctx)
	// Without it, the others may all decode a codec preferred.
	t.stream(ctx, false)
	_ = t.followConsole(ctx)
	t.mediaLeft(ctx, v)
	t.bs.mu.Lock()
	t.bs.idleLocked()
	t.bs.mu.Unlock()
}

func frameScreen(f browser.Frame) (*apppb.BrowserScreen, bool) {
	if len(f.JPEG) > state.DefaultLimits().MaxChannelMessage-1024 {
		return nil, false
	}
	return &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Frame{Frame: &apppb.BrowserFrame{Jpeg: f.JPEG, Width: f.Width, Height: f.Height}}}, true
}

// frameFitsViewport rejects invalid or pre-resize screencast frames while
// allowing sub-pixel rounding from fractional device pixel ratios.
func frameFitsViewport(f browser.Frame, vp browser.Viewport) bool {
	if !(f.Width > 0 && f.Height > 0) || math.IsInf(f.Width, 0) || math.IsInf(f.Height, 0) {
		return false
	}
	if vp.Width == 0 || vp.Height == 0 {
		return true
	}
	return math.Abs(f.Width-float64(vp.Width)) < 1 && math.Abs(f.Height-float64(vp.Height)) < 1
}

func (t *tab) snapshotFrame(f browser.Frame, gen uint64) {
	s, ok := frameScreen(f)
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ended || t.viewportGen != gen {
		return
	}
	t.showLocked("frame", s)
}

func (t *tab) screencastFrame(f browser.Frame) {
	s, ok := frameScreen(f)
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ended {
		return
	}
	if !frameFitsViewport(f, t.viewport) {
		// Stash at most one live frame matching an in-flight resize target so
		// it is not lost if SetViewport completes or ends with uncertain state.
		if t.resizingTo.Width > 0 && t.resizingTo.Height > 0 && frameFitsViewport(f, t.resizingTo) {
			t.pendingResizeFrame = s
		}
		return
	}
	if t.viewport.Width == 0 || t.viewport.Height == 0 {
		// While the viewport is unknown, a live frame supersedes any
		// earlier in-flight snapshot without treating its size as confirmed.
		t.viewportGen++
	}
	t.showLocked("frame", s)
}

func (t *tab) lockResize(ctx context.Context) error {
	t.resizingOnce.Do(func() { t.resizing = make(chan struct{}, 1) })
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case t.resizing <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-t.resizing
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// resize lays the page out at the size a viewer shows it at.
func (t *tab) resize(ctx context.Context, r *apppb.BrowserResize) error {
	vp := browser.Viewport{
		Width:  clampInt(int(r.GetWidth()), 100, 4096),
		Height: clampInt(int(r.GetHeight()), 100, 4096),
		Scale:  clampFloat(r.GetDevicePixelRatio(), 1, 3),
	}
	return t.applyResize(ctx, vp, t.page.SetViewport, t.snapshot)
}

func (t *tab) applyResize(ctx context.Context, vp browser.Viewport, setViewport func(context.Context, browser.Viewport) error, snapshot func(context.Context, uint64)) error {
	if err := t.lockResize(ctx); err != nil {
		return err
	}
	t.mu.Lock()
	same := vp == t.viewport
	if !same {
		t.resizingTo = vp
		t.pendingResizeFrame = nil
	}
	t.mu.Unlock()
	if same {
		<-t.resizing
		return nil
	}
	if err := setViewport(ctx, vp); err != nil {
		var refused *browser.Error
		t.mu.Lock()
		stashed := t.pendingResizeFrame
		t.resizingTo = browser.Viewport{}
		t.pendingResizeFrame = nil
		if !errors.As(err, &refused) {
			// The override may still have reached the browser: stop
			// filtering frames against the prior size and force the
			// next resize to re-apply rather than short-circuiting.
			t.viewport = browser.Viewport{}
			if stashed != nil && !t.ended {
				t.viewportGen++
				t.showLocked("frame", stashed)
			}
		}
		t.mu.Unlock()
		<-t.resizing
		return err
	}
	t.mu.Lock()
	stashed := t.pendingResizeFrame
	t.resizingTo = browser.Viewport{}
	t.pendingResizeFrame = nil
	t.viewport = vp
	t.viewportGen++
	gen := t.viewportGen
	if stashed != nil && !t.ended {
		t.showLocked("frame", stashed)
	}
	t.mu.Unlock()
	<-t.resizing
	t.restream()
	snapshot(ctx, gen)
	return nil
}

func clampInt(v, lo, hi int) int {
	return max(lo, min(hi, v))
}

func clampFloat(v, lo, hi float64) float64 {
	if v != v {
		return lo
	}
	return max(lo, min(hi, v))
}
