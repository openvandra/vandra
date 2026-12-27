package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/browser"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	browserName     = "browser"
	browserTabsName = "browser-tabs"
	// browserShots is the directory pictures of pages are kept in.
	browserShots = "shots"
	// maxTabs bounds the pages open at once.
	maxTabs = 16
	// browserIdle is how long the browser runs with nobody looking at any
	// of its pages before it closes, and its pages with it.
	browserIdle = 30 * time.Minute
	// browserCall bounds one call to the browser.
	browserCall = 30 * time.Second
	maxURL      = 8 << 10
)

// browsing runs the browser pages beside conversations are shown in: one
// for the Node, started when a page is first opened.
type browsing struct {
	a *App

	mu          sync.Mutex
	b           *browser.Browser
	tabs        map[string]*tab
	downloading bool
	failed      string
	idle        *time.Timer
	// idleAfter is browserIdle, but in tests.
	idleAfter time.Duration
	// resumed takes back, once, the browser a Node before left running,
	// ahead of starting one.
	resumed sync.Once
}

func newBrowsing(a *App) *browsing {
	return &browsing{a: a, tabs: map[string]*tab{}, idleAfter: browserIdle}
}

// dir holds the browser's profile and a browser fetched for it.
func (bs *browsing) dir() string { return bs.a.Browser }

// shot is where page t's picture for an agent is kept, one a page.
func (bs *browsing) shot(t *tab) string {
	return filepath.Join(bs.dir(), browserShots, "page-"+t.row.GetId()+".jpg")
}

// row is the browser's state as clients see it.
func (bs *browsing) row() *apppb.Browser {
	bs.mu.Lock()
	defer bs.mu.Unlock()
	return bs.rowLocked()
}

func (bs *browsing) rowLocked() *apppb.Browser {
	r := &apppb.Browser{Error: bs.failed}
	switch {
	case bs.dir() == "":
		r.State = apppb.BrowserState_BROWSER_STATE_UNSUPPORTED
	case bs.downloading:
		r.State = apppb.BrowserState_BROWSER_STATE_DOWNLOADING
	default:
		if f, ok := browser.Find(bs.dir()); ok {
			r.State, r.Name = apppb.BrowserState_BROWSER_STATE_FOUND, f.Name
		} else {
			r.State = apppb.BrowserState_BROWSER_STATE_MISSING
		}
	}
	return r
}

func (bs *browsing) publish(ctx context.Context) error {
	b, err := proto.Marshal(bs.row())
	if err != nil {
		return err
	}
	return bs.a.update(ctx, func(tx state.Tx) error { return tx.Put(browserName, browserName, b) })
}

// webURL is raw if it is an http or https address.
func webURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > maxURL || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", invalid("not an http or https address")
	}
	return u.String(), nil
}

// open opens address in a new page, starting the browser if it is not.
func (bs *browsing) open(ctx context.Context, address string) (*apppb.BrowserTab, error) {
	return bs.openFor(ctx, address, "")
}

// openFor opens address for session's agent, or a person with none.
func (bs *browsing) openFor(ctx context.Context, address, session string) (*apppb.BrowserTab, error) {
	address, err := webURL(address)
	if err != nil {
		return nil, err
	}
	b, err := bs.running(ctx)
	if err != nil {
		// Looked for just now: devices are told what was found.
		_ = bs.publish(ctx)
		return nil, err
	}
	bs.mu.Lock()
	full := len(bs.tabs) >= maxTabs
	bs.mu.Unlock()
	if full {
		return nil, &state.Rejection{Code: "busy", Message: "as many pages are open as may be"}
	}
	t := bs.newTab(address, "")
	t.row.Session = session
	cctx, cancel := context.WithTimeout(ctx, browserCall)
	defer cancel()
	page, err := b.NewPage(cctx, "", t.event, t.seen)
	if err != nil {
		return nil, err
	}
	if err := bs.add(b, t, page); err != nil {
		return nil, err
	}
	if err := page.Navigate(cctx, address); err != nil {
		t.mu.Lock()
		t.row.Error = err.Error()
		t.mu.Unlock()
	}
	t.refresh(cctx)
	t.mu.Lock()
	defer t.mu.Unlock()
	return proto.Clone(t.row).(*apppb.BrowserTab), nil
}

func (bs *browsing) newTab(address, opener string) *tab {
	return &tab{bs: bs, row: &apppb.BrowserTab{Id: newTabID(), Url: address, Loading: true, Opener: opener},
		viewers: map[*viewer]struct{}{}, poke: make(chan struct{}, 1), done: make(chan struct{}), shown: map[string]*apppb.BrowserScreen{}}
}

// add lists t, showing page, while b runs.
func (bs *browsing) add(b *browser.Browser, t *tab, page *browser.Page) error {
	t.page = page
	bs.mu.Lock()
	if bs.b != b {
		bs.mu.Unlock()
		return &state.Rejection{Code: "unavailable", Message: "the browser closed"}
	}
	bs.tabs[t.row.GetId()] = t
	bs.mu.Unlock()
	bs.keep()
	go t.follow()
	return nil
}

// target takes a page the browser opened or closed of itself: one a page
// opened, as a link to a new window, is listed under its opener; one that
// closed itself goes.
func (bs *browsing) target(b *browser.Browser, tg browser.Target) {
	ctx, cancel := context.WithTimeout(context.Background(), browserCall)
	defer cancel()
	bs.mu.Lock()
	var opener, gone *tab
	for _, t := range bs.tabs {
		if t.page != nil && t.page.Target == tg.Opener {
			opener = t
		}
		if t.page != nil && t.page.Target == tg.ID {
			gone = t
		}
	}
	// Told again, as a held browser tells a Node what it told the one
	// before.
	if !tg.Closed && gone != nil {
		bs.mu.Unlock()
		return
	}
	full := len(bs.tabs) >= maxTabs
	bs.mu.Unlock()
	switch {
	case tg.Closed && gone != nil:
		_ = bs.forget(ctx, gone)
	case tg.Closed || tg.Opener == "" || opener == nil:
	case full:
		_ = b.Call(ctx, "Target.closeTarget", map[string]any{"targetId": tg.ID}, nil)
	default:
		t := bs.newTab(tg.URL, opener.row.GetId())
		page, err := b.Attach(ctx, tg.ID, t.event, t.seen)
		if err != nil {
			return
		}
		if bs.add(b, t, page) == nil {
			t.refresh(ctx)
		}
	}
}

// errNoBrowser refuses a page on a Node with no browser yet, which can
// fetch one.
var errNoBrowser = &state.Rejection{Code: "missing", Message: "this Node has no browser"}

// running returns the browser, starting it if it is not.
func (bs *browsing) running(ctx context.Context) (*browser.Browser, error) {
	bs.resume(ctx)
	bs.mu.Lock()
	defer bs.mu.Unlock()
	if bs.b != nil {
		return bs.b, nil
	}
	switch bs.rowLocked().GetState() {
	case apppb.BrowserState_BROWSER_STATE_FOUND:
	case apppb.BrowserState_BROWSER_STATE_UNSUPPORTED:
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node runs no browser"}
	default:
		return nil, errNoBrowser
	}
	found, _ := browser.Find(bs.dir())
	cctx, cancel := context.WithTimeout(ctx, browserCall)
	defer cancel()
	b, err := browser.Launch(cctx, found.Path, filepath.Join(bs.dir(), "profile"), bs.hold())
	if err != nil {
		bs.failed = err.Error()
		return nil, &state.Rejection{Code: "unavailable", Message: "the browser did not start: " + err.Error()}
	}
	bs.b, bs.failed = b, ""
	b.OnTargets(func(t browser.Target) { go bs.target(b, t) })
	go bs.watchExit(b)
	bs.idleLocked()
	return b, nil
}

// watchExit forgets the browser and its pages once it exits.
func (bs *browsing) watchExit(b *browser.Browser) {
	<-b.Done()
	bs.mu.Lock()
	if bs.b != b {
		bs.mu.Unlock()
		return
	}
	bs.b = nil
	tabs := bs.tabs
	bs.tabs = map[string]*tab{}
	if bs.idle != nil {
		bs.idle.Stop()
	}
	bs.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), browserCall)
	defer cancel()
	for id, t := range tabs {
		t.end()
		_ = bs.a.srv.Update(ctx, func(tx state.Tx) error { return tx.Delete(browserTabsName, id) })
	}
}

// idleLocked closes the browser once nobody has looked at its pages, nor
// an agent used them, for browserIdle.
func (bs *browsing) idleLocked() {
	if bs.idle != nil {
		bs.idle.Stop()
	}
	for _, t := range bs.tabs {
		if t.watched() {
			return
		}
	}
	b := bs.b
	bs.idle = time.AfterFunc(bs.idleAfter, func() {
		bs.mu.Lock()
		still := bs.b == b
		bs.mu.Unlock()
		if still && b != nil {
			_ = b.Close()
		}
	})
}

// used keeps the browser open for browserIdle from now, as an agent uses
// its pages with nobody looking.
func (bs *browsing) used() {
	bs.mu.Lock()
	defer bs.mu.Unlock()
	if bs.b != nil {
		bs.idleLocked()
	}
}

// tab returns the open page id, among those a Node before left too.
func (bs *browsing) tab(id string) (*tab, error) {
	bs.resume(context.Background())
	bs.mu.Lock()
	defer bs.mu.Unlock()
	t := bs.tabs[id]
	if t == nil {
		return nil, &state.Rejection{Code: "not_found", Message: "no such page"}
	}
	return t, nil
}

// close closes page t.
func (bs *browsing) close(ctx context.Context, t *tab) error {
	err := t.page.Close(ctx)
	if ferr := bs.forget(ctx, t); err == nil {
		err = ferr
	}
	return err
}

// forget unlists t, closed, and closes the browser with its last page.
func (bs *browsing) forget(ctx context.Context, t *tab) error {
	bs.mu.Lock()
	_, listed := bs.tabs[t.row.GetId()]
	delete(bs.tabs, t.row.GetId())
	b, last := bs.b, len(bs.tabs) == 0
	bs.mu.Unlock()
	if !listed {
		return nil
	}
	t.end()
	bs.keep()
	_ = os.Remove(bs.shot(t))
	err := bs.a.update(ctx, func(tx state.Tx) error { return tx.Delete(browserTabsName, t.row.GetId()) })
	if last && b != nil {
		_ = b.Close()
	}
	return err
}

// shutdown closes the browser as the Node stops, or for a while, as cause
// says, leaves a held one for the next.
func (bs *browsing) shutdown(cause error) {
	bs.mu.Lock()
	b := bs.b
	bs.mu.Unlock()
	switch {
	case b == nil:
	case b.Held() && errors.Is(cause, ErrDetached):
		b.Leave()
	default:
		_ = b.Close()
	}
}

// heldSocket names the sockets the browser's holders serve on.
const heldSocket = "held-*.sock"

// hold is how the browser is held, if it may be: on a socket of its own
// each time, as a holder let go of may not have gone yet. With no
// Holder, the holder runs within the Node, as in tests.
func (bs *browsing) hold() func() *browser.Hold {
	if len(bs.a.BrowserPipe) == 0 {
		return nil
	}
	return func() *browser.Hold {
		name := strings.Replace(heldSocket, "*", newTabID()[:8], 1)
		return &browser.Hold{Holder: bs.a.Holder, Pipe: bs.a.BrowserPipe, Socket: filepath.Join(bs.dir(), name)}
	}
}

// heldTab is a page as the browser's holder keeps it for the next Node.
type heldTab struct {
	ID      string `json:"id"`
	Target  string `json:"target"`
	CDP     string `json:"cdp"`
	Session string `json:"session,omitempty"`
	Opener  string `json:"opener,omitempty"`
}

// keep leaves the pages with the browser's holder, as they are now.
func (bs *browsing) keep() {
	bs.mu.Lock()
	b := bs.b
	kept := make([]heldTab, 0, len(bs.tabs))
	for _, t := range bs.tabs {
		t.mu.Lock()
		kept = append(kept, heldTab{ID: t.row.GetId(), Target: t.page.Target, CDP: t.page.Session(), Session: t.row.GetSession(), Opener: t.row.GetOpener()})
		t.mu.Unlock()
	}
	bs.mu.Unlock()
	if b == nil || !b.Held() {
		return
	}
	if raw, err := json.Marshal(kept); err == nil {
		_ = b.Keep(raw)
	}
}

// resume takes back, the first time, the browser a Node before this one
// left running, with its pages as they were.
func (bs *browsing) resume(ctx context.Context) {
	bs.resumed.Do(func() {
		if bs.hold() == nil || bs.dir() == "" {
			return
		}
		sockets, _ := filepath.Glob(filepath.Join(bs.dir(), heldSocket))
		for _, socket := range sockets {
			cctx, cancel := context.WithTimeout(ctx, browserCall)
			b, tag, err := browser.Reattach(cctx, socket)
			cancel()
			if err != nil {
				continue
			}
			bs.mu.Lock()
			if bs.b != nil {
				// One a Node before let go of as it started another.
				bs.mu.Unlock()
				_ = b.Close()
				continue
			}
			bs.b = b
			b.OnTargets(func(t browser.Target) { go bs.target(b, t) })
			go bs.watchExit(b)
			bs.mu.Unlock()
			bs.reopen(ctx, b, tag)
			bs.mu.Lock()
			bs.idleLocked()
			bs.mu.Unlock()
		}
	})
}

// reopen takes back the pages kept in tag that are still open in b.
func (bs *browsing) reopen(ctx context.Context, b *browser.Browser, tag []byte) {
	var kept []heldTab
	_ = json.Unmarshal(tag, &kept)
	cctx, cancel := context.WithTimeout(ctx, browserCall)
	defer cancel()
	open, err := b.Pages(cctx)
	if err != nil {
		return
	}
	urls := map[string]string{}
	for _, o := range open {
		urls[o.Target] = o.URL
	}
	for _, k := range kept {
		address, ok := urls[k.Target]
		if !ok {
			continue
		}
		_ = b.Detach(cctx, k.CDP)
		t := bs.newTab(address, k.Opener)
		t.row.Id, t.row.Session = k.ID, k.Session
		page, err := b.Attach(cctx, k.Target, t.event, t.seen)
		if err != nil {
			continue
		}
		if bs.add(b, t, page) == nil {
			t.refresh(cctx)
		}
	}
}

// download fetches a browser for a Node with none.
func (bs *browsing) download(ctx context.Context) (*apppb.Browser, error) {
	bs.mu.Lock()
	r := bs.rowLocked()
	if r.GetState() != apppb.BrowserState_BROWSER_STATE_MISSING {
		bs.mu.Unlock()
		return r, nil
	}
	bs.downloading, bs.failed = true, ""
	bs.mu.Unlock()
	if err := bs.publish(ctx); err != nil {
		return nil, err
	}
	begun := bs.a.turns.begin(func() {
		dctx, cancel := context.WithTimeout(WithoutTx(context.WithoutCancel(ctx)), 30*time.Minute)
		defer cancel()
		_, err := browser.Download(dctx, http.DefaultClient, bs.dir())
		bs.mu.Lock()
		bs.downloading = false
		if err != nil {
			bs.failed = err.Error()
			slog.Warn("fetching a browser failed", "error", err)
		}
		bs.mu.Unlock()
		_ = bs.publish(dctx)
	})
	if !begun {
		bs.mu.Lock()
		bs.downloading = false
		bs.mu.Unlock()
		return nil, &state.Rejection{Code: "unavailable", Message: "the Node is stopping"}
	}
	return bs.row(), nil
}

func newTabID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
