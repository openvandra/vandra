package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/browser"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

var member = keywire.Peer{Role: keywire.RoleMember, Key: keywire.Key{1}}

// Only the Network's devices reach the browser: it reaches what the
// Node's machine does.
func TestOnlyDevicesUseTheBrowser(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Browser = t.TempDir() })
	open, _ := proto.Marshal(&apppb.BrowserOpen{Url: "http://127.0.0.1:1/"})
	view, _ := proto.Marshal(&apppb.BrowserView{Tab: "x"})
	for _, peer := range map[string]keywire.Peer{
		"a guest":      {Role: keywire.RoleGuest, Key: keywire.Key{2}, Guest: &keywire.GuestPeer{}},
		"another Node": {Role: keywire.RoleOwner, Key: keywire.Key{3}, Node: keywire.NodeID{9}},
		"a stranger":   {Key: keywire.Key{4}},
	} {
		_, err := browserOpener{f.app.browse}.Query(f.ctx, peer, open)
		refusedAs(t, "forbidden", err)
		_, err = browserActor{f.app.browse}.Query(f.ctx, peer, nil)
		refusedAs(t, "forbidden", err)
		_, err = browserDownloader{f.app.browse}.Query(f.ctx, peer, nil)
		refusedAs(t, "forbidden", err)
		_, err = browserSelection{f.app.browse}.Query(f.ctx, peer, nil)
		refusedAs(t, "forbidden", err)
		_, err = browserFrameable{}.Query(f.ctx, peer, open)
		refusedAs(t, "forbidden", err)
		_, err = browserChecker{f.app.browse}.Query(f.ctx, peer, nil)
		refusedAs(t, "forbidden", err)
		refusedAs(t, "forbidden", f.app.browse.viewBrowser(f.ctx, peer, view, newPipeChannel()))
	}
	// Only web addresses open.
	for _, u := range []string{"file:///etc/passwd", "javascript:alert(1)", "chrome://settings", "data:text/html,x"} {
		args, _ := proto.Marshal(&apppb.BrowserOpen{Url: u})
		_, err := browserOpener{f.app.browse}.Query(f.ctx, member, args)
		refusedAs(t, "invalid", err)
	}
}

// A device opens a page, sees it, and types into it; the page goes when
// closed, and the browser with its last page.
func TestADeviceSeesAndUsesAPage(t *testing.T) {
	dir := t.TempDir()
	if from := os.Getenv("VANDRA_TEST_BROWSER_DIR"); from != "" {
		if err := os.Symlink(filepath.Join(from, "chrome"), filepath.Join(dir, "chrome")); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := browser.Find(dir); !ok {
		t.Skip("no Chromium-based browser on this machine")
	}
	startsBrowsers(t)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `<title>Form</title><input id=i style="position:absolute;left:0;top:0;width:300px;height:40px">`)
	}))
	defer site.Close()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Browser = dir })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	args, _ := proto.Marshal(&apppb.BrowserOpen{Url: site.URL})
	b, err := browserOpener{f.app.browse}.Query(ctx, member, args)
	if err != nil {
		t.Fatal(err)
	}
	var tb apppb.BrowserTab
	if err := proto.Unmarshal(b, &tb); err != nil {
		t.Fatal(err)
	}
	// Listed once loaded, as the page says it is.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var row apppb.BrowserTab
		_ = proto.Unmarshal(f.rows(browserTabsName)[tb.GetId()], &row)
		if row.GetTitle() == "Form" && row.GetUrl() == site.URL+"/" && !row.GetLoading() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("listed as %v", &row)
		}
	}

	ch := newPipeChannel()
	view, _ := proto.Marshal(&apppb.BrowserView{Tab: tb.GetId()})
	served := make(chan error, 1)
	go func() { served <- f.app.browse.viewBrowser(ctx, member, view, ch.server()) }()
	send := func(in *apppb.BrowserInput) {
		data, _ := proto.Marshal(in)
		ch.toServer <- data
	}
	send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Resize{Resize: &apppb.BrowserResize{Width: 320, Height: 240, DevicePixelRatio: 1}}})
	for {
		var s apppb.BrowserScreen
		var data []byte
		select {
		case data = <-ch.toClient:
		case err := <-served:
			t.Fatalf("the view ended: %v", err)
		case <-ctx.Done():
			t.Fatal("no frame came")
		}
		if err := proto.Unmarshal(data, &s); err != nil {
			t.Fatal(err)
		}
		if f := s.GetFrame(); f != nil && f.GetWidth() == 320 && f.GetHeight() == 240 {
			break
		}
	}
	go func() {
		for range ch.toClient {
		}
	}()
	for _, typ := range []string{"down", "up"} {
		send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Pointer{Pointer: &apppb.BrowserPointer{Type: typ, X: 20, Y: 20, Button: "left", ClickCount: 1}}})
	}
	send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Text{Text: "typed"}})
	tab, err := f.app.browse.tab(tb.GetId())
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		var value string
		_ = tab.page.Evaluate(ctx, `document.getElementById("i").value`, &value)
		if value == "typed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the input holds %q", value)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// The console is followed once the viewer asks.
	logged := func(text string) bool {
		tab.mu.Lock()
		defer tab.mu.Unlock()
		return slices.ContainsFunc(tab.console, func(m *apppb.BrowserConsoleMessage) bool { return m.GetText() == text })
	}
	send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Console{Console: true}})
	for deadline := time.Now().Add(10 * time.Second); !logged("followed"); time.Sleep(20 * time.Millisecond) {
		_ = tab.page.Evaluate(ctx, `console.log("followed")`, nil)
		if time.Now().After(deadline) {
			t.Fatal("the console is not followed")
		}
	}

	act, _ := proto.Marshal(&apppb.BrowserAct{Tab: tb.GetId(), Kind: &apppb.BrowserAct_Close{Close: true}})
	if _, err := (browserActor{f.app.browse}).Query(ctx, member, act); err != nil {
		t.Fatal(err)
	}
	refusedAs(t, "not_found", <-served)
	if _, ok := f.rows(browserTabsName)[tb.GetId()]; ok {
		t.Fatal("a closed page is still listed")
	}
	f.app.browse.mu.Lock()
	b2 := f.app.browse.b
	f.app.browse.mu.Unlock()
	if b2 != nil {
		select {
		case <-b2.Done():
		case <-time.After(10 * time.Second):
			t.Fatal("the browser runs on with no page")
		}
	}
}

// pipeChannel is a state.Channel in memory, its server side.
type pipeChannel struct {
	toServer chan []byte
	toClient chan []byte
}

func newPipeChannel() *pipeChannel {
	return &pipeChannel{toServer: make(chan []byte, 16), toClient: make(chan []byte, 16)}
}

func (p *pipeChannel) server() state.Channel { return p }

func (p *pipeChannel) Send(ctx context.Context, data []byte) error {
	select {
	case p.toClient <- data:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *pipeChannel) Recv(ctx context.Context) ([]byte, error) {
	select {
	case d, ok := <-p.toServer:
		if !ok {
			return nil, io.EOF
		}
		return d, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *pipeChannel) Close() error { return nil }

// A link to a new window opens a page listed under the page it was in.
func TestALinkToANewWindowIsListedUnderItsOpener(t *testing.T) {
	dir := t.TempDir()
	if from := os.Getenv("VANDRA_TEST_BROWSER_DIR"); from != "" {
		if err := os.Symlink(filepath.Join(from, "chrome"), filepath.Join(dir, "chrome")); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := browser.Find(dir); !ok {
		t.Skip("no Chromium-based browser on this machine")
	}
	startsBrowsers(t)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/two" {
			_, _ = io.WriteString(w, `<title>Two</title>`)
			return
		}
		_, _ = io.WriteString(w, `<a href=/two target=_blank style="position:absolute;inset:0">two</a>`)
	}))
	defer site.Close()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Browser = dir })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tb, err := f.app.browse.open(ctx, site.URL)
	if err != nil {
		t.Fatal(err)
	}
	tab, _ := f.app.browse.tab(tb.GetId())
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var ready string
		_ = tab.page.Evaluate(ctx, `document.readyState`, &ready)
		if ready == "complete" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the page did not load")
		}
	}
	for _, typ := range []string{"mousePressed", "mouseReleased"} {
		if err := tab.page.Mouse(ctx, browser.Mouse{Type: typ, X: 5, Y: 5, Button: "left", Buttons: 1, Clicks: 1}); err != nil {
			t.Fatal(err)
		}
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		for id, b := range f.rows(browserTabsName) {
			var row apppb.BrowserTab
			_ = proto.Unmarshal(b, &row)
			if id != tb.GetId() && row.GetOpener() == tb.GetId() && row.GetTitle() == "Two" {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no page listed under its opener: %d pages", len(f.rows(browserTabsName)))
		}
	}
}

// An agent opens a page, reads it, types and clicks in it; the page is
// listed as its session's.
func TestAnAgentUsesThePages(t *testing.T) {
	dir := t.TempDir()
	if from := os.Getenv("VANDRA_TEST_BROWSER_DIR"); from != "" {
		if err := os.Symlink(filepath.Join(from, "chrome"), filepath.Join(dir, "chrome")); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := browser.Find(dir); !ok {
		t.Skip("no Chromium-based browser on this machine")
	}
	startsBrowsers(t)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `<title>Form</title><label>Name <input id=n></label><button onclick="document.title='hi '+n.value">Greet</button>`)
	}))
	defer site.Close()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Browser = dir })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	call := func(name string, args any) string {
		t.Helper()
		raw, _ := json.Marshal(args)
		out, err := f.app.toolFuncs[name](ctx, "s1", nil, raw)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return out
	}
	opened := call("browser_open", map[string]string{"url": site.URL})
	page := strings.TrimSuffix(strings.Fields(opened)[1], ":")
	ref := func(outline, what string) string {
		for _, l := range strings.Split(outline, "\n") {
			if strings.Contains(l, what) {
				return strings.Trim(strings.Fields(strings.TrimSpace(l))[0], "[]")
			}
		}
		t.Fatalf("no %q in\n%s", what, outline)
		return ""
	}
	call("browser_act", map[string]any{"page": page, "action": "type", "target": map[string]any{"ref": ref(opened, `textbox "Name"`)}, "text": "Ada"})
	after := call("browser_act", map[string]any{"page": page, "action": "click", "target": map[string]any{"ref": ref(opened, `button "Greet"`)}})
	if !strings.Contains(after, `"hi Ada"`) {
		t.Fatalf("after the click:\n%s", after)
	}
	var row apppb.BrowserTab
	_ = proto.Unmarshal(f.rows(browserTabsName)[page], &row)
	if row.GetSession() != "s1" {
		t.Fatalf("listed as %v", &row)
	}
	if _, err := f.app.toolFuncs["browser_act"](ctx, "s1", nil, json.RawMessage(`{"page":"`+page+`","action":"click","target":{"ref":"e999999"}}`)); err == nil {
		t.Fatal("clicked an element not on the page")
	}
}

// An agent using its page with nobody looking keeps the browser open;
// once it stops, the browser closes.
func TestAnAgentKeepsTheBrowserOpen(t *testing.T) {
	dir := t.TempDir()
	if from := os.Getenv("VANDRA_TEST_BROWSER_DIR"); from != "" {
		if err := os.Symlink(filepath.Join(from, "chrome"), filepath.Join(dir, "chrome")); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := browser.Find(dir); !ok {
		t.Skip("no Chromium-based browser on this machine")
	}
	startsBrowsers(t)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `<title>Page</title>`)
	}))
	defer site.Close()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Browser = dir })
	const idle = 800 * time.Millisecond
	f.app.browse.idleAfter = idle
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	call := func(name string, args any) (string, error) {
		raw, _ := json.Marshal(args)
		return f.app.toolFuncs[name](ctx, "s1", nil, raw)
	}
	opened, err := call("browser_open", map[string]string{"url": site.URL})
	if err != nil {
		t.Fatal(err)
	}
	page := strings.TrimSuffix(strings.Fields(opened)[1], ":")
	for end := time.Now().Add(3 * idle); time.Now().Before(end); time.Sleep(idle / 4) {
		if _, err := call("browser_outline", map[string]string{"page": page}); err != nil {
			t.Fatalf("closed while used: %v", err)
		}
	}
	for end := time.Now().Add(10 * idle); ; time.Sleep(idle / 4) {
		if _, err := call("browser_list", map[string]string{}); err != nil {
			t.Fatal(err)
		}
		f.app.browse.mu.Lock()
		gone := f.app.browse.b == nil
		f.app.browse.mu.Unlock()
		if gone {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the browser stayed open unused")
		}
	}
}
