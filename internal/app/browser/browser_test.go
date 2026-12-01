package browser

import (
	"bytes"
	"context"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func launched(t *testing.T) *Browser {
	t.Helper()
	// VANDRA_TEST_BROWSER_DIR holds a browser Download fetched, for a
	// machine with none installed.
	found, ok := Find(os.Getenv("VANDRA_TEST_BROWSER_DIR"))
	if !ok {
		t.Skip("no Chromium-based browser on this machine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b, err := Launch(ctx, found.Path, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

// A page sees a browser a person runs: not marked as automated, not
// headless, and the browser goes when closed.
func TestPagesDoNotSeeAnAutomatedBrowser(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<title>t</title><script>
// What logging an error serializes, the page counts: a driver
// following the console does.
window.read = 0;
const e = new Error();
Object.defineProperty(e, "stack", { get() { window.read++; return ""; } });
console.debug(e);
window.worker = new Promise((resolve) => {
  const w = new Worker(URL.createObjectURL(new Blob(["postMessage(navigator.userAgent)"])));
  w.onmessage = (m) => resolve(m.data);
});
</script>`))
	}))
	defer srv.Close()
	p, err := b.NewPage(ctx, srv.URL, func(Event) {}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.Settle(ctx, 10*time.Second)
	var seen struct {
		Webdriver bool   `json:"webdriver"`
		Agent     string `json:"agent"`
		Worker    string `json:"worker"`
		Brands    int    `json:"brands"`
		Read      int    `json:"read"`
		Screen    [2]int `json:"screen"`
		Window    [2]int `json:"window"`
		Inner     [2]int `json:"inner"`
	}
	if err := p.Evaluate(ctx, `(async () => ({webdriver: navigator.webdriver === true, agent: navigator.userAgent,
		worker: await window.worker, brands: navigator.userAgentData.brands.length, read: window.read,
		screen: [screen.width, screen.height], window: [outerWidth, outerHeight], inner: [innerWidth, innerHeight]}))()`, &seen); err != nil {
		t.Fatal(err)
	}
	if seen.Webdriver || strings.Contains(seen.Agent, "Headless") || seen.Worker != seen.Agent || seen.Brands == 0 || seen.Read != 0 {
		t.Fatalf("page sees %+v", seen)
	}
	if seen.Screen == [2]int{800, 600} || seen.Window[1] <= seen.Inner[1] || seen.Screen[1] < seen.Window[1] {
		t.Fatalf("page sees screen %v, window %v, page %v", seen.Screen, seen.Window, seen.Inner)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-b.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("browser still running after close")
	}
	if err := p.Evaluate(ctx, "1", new(int)); err == nil {
		t.Fatal("a closed browser answered")
	}
}

// The page is seen at the size asked for, and a person's clicks and
// typing, input method included, reach it.
func TestFramesShowThePageAndInputReachesIt(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	page := `data:text/html,<input id=i style="position:absolute;left:10px;top:10px;width:200px;height:30px">`
	p, err := b.NewPage(ctx, page, func(Event) {}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetViewport(ctx, Viewport{Width: 400, Height: 300, Scale: 2}); err != nil {
		t.Fatal(err)
	}
	frames := make(chan Frame, 1)
	if err := p.Watch(ctx, 60, func(f Frame) {
		select {
		case frames <- f:
		default:
		}
	}); err != nil {
		t.Fatal(err)
	}
	// At the viewer's pixels, not blurred up from fewer, once the page is
	// laid out at its size: a frame may come before.
	for sized := false; !sized; {
		select {
		case f := <-frames:
			img, err := jpeg.DecodeConfig(bytes.NewReader(f.JPEG))
			if err != nil {
				t.Fatal(err)
			}
			sized = f.Width == 400 && f.Height == 300 && img.Width == 800 && img.Height == 600
		case <-ctx.Done():
			t.Fatal("no frame of the viewer's size")
		}
	}
	for _, m := range []Mouse{{Type: "mousePressed", X: 50, Y: 25, Button: "left", Buttons: 1, Clicks: 1}, {Type: "mouseReleased", X: 50, Y: 25, Button: "left", Clicks: 1}} {
		if err := p.Mouse(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Insert(ctx, "hi "); err != nil {
		t.Fatal(err)
	}
	if err := p.Compose(ctx, "ni", 2, 2); err != nil {
		t.Fatal(err)
	}
	if err := p.Insert(ctx, "你"); err != nil {
		t.Fatal(err)
	}
	var value string
	if err := p.Evaluate(ctx, `document.getElementById("i").value`, &value); err != nil {
		t.Fatal(err)
	}
	if value != "hi 你" {
		t.Fatalf("input holds %q", value)
	}
	// Either wheel axis can be zero; the page must receive both.
	for _, m := range []Mouse{{Type: "mouseWheel", X: 100, Y: 100, DeltaY: 10}, {Type: "mouseWheel", X: 100, Y: 100, DeltaX: 10}} {
		if err := p.Mouse(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Unwatch(ctx); err != nil {
		t.Fatal(err)
	}
}

// What a picture does not show the page's helper tells: the cursor, the
// caret and select lists, which it answers; the page cannot see it.
func TestTheHelperSeesWhatFramesDoNot(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	seen := make(chan Seen, 32)
	page := `data:text/html,<a href=x style="position:absolute;left:0;top:0;width:100px;height:20px">x</a>` +
		`<select id=s style="position:absolute;left:0;top:50px;width:100px;height:20px"><option>a<option>b</select>` +
		`<input id=i style="position:absolute;left:0;top:100px;width:100px;height:20px">`
	p, err := b.NewPage(ctx, page, func(Event) {}, func(s Seen) { seen <- s })
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetViewport(ctx, Viewport{Width: 400, Height: 300, Scale: 1}); err != nil {
		t.Fatal(err)
	}
	wait := func(kind string) Seen {
		t.Helper()
		for {
			select {
			case s := <-seen:
				if s.Kind == kind {
					return s
				}
			case <-ctx.Done():
				t.Fatalf("no %s seen", kind)
			}
		}
	}
	click := func(x, y float64) {
		for _, typ := range []string{"mousePressed", "mouseReleased"} {
			if err := p.Mouse(ctx, Mouse{Type: typ, X: x, Y: y, Button: "left", Buttons: 1, Clicks: 1}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := p.Mouse(ctx, Mouse{Type: "mouseMoved", X: 10, Y: 10}); err != nil {
		t.Fatal(err)
	}
	if s := wait("cursor"); s.Cursor != "pointer" {
		t.Fatalf("cursor over a link %q", s.Cursor)
	}
	click(10, 60)
	s := wait("select")
	if len(s.Options) != 2 || s.Options[1].Label != "b" || s.Box == nil || s.Box.Y != 50 {
		t.Fatalf("select %+v", s)
	}
	if err := p.Choose(ctx, []string{s.Options[1].Value}); err != nil {
		t.Fatal(err)
	}
	click(10, 110)
	if c := wait("caret"); c.Box == nil || c.Box.Y != 100 {
		t.Fatalf("caret %+v", c.Box)
	}
	var got struct {
		Value  string `json:"value"`
		Hidden bool   `json:"hidden"`
	}
	if err := p.Evaluate(ctx, `({value: document.getElementById("s").value, hidden: typeof __vandraNext === "undefined" && typeof __vandraChoose === "undefined"})`, &got); err != nil {
		t.Fatal(err)
	}
	if got.Value != "b" || !got.Hidden {
		t.Fatalf("page sees %+v", got)
	}
}

// Where no pipe can be passed, a port of this machine drives the browser
// alike.
func TestABrowserDrivenThroughAPort(t *testing.T) {
	found, ok := Find(os.Getenv("VANDRA_TEST_BROWSER_DIR"))
	if !ok {
		t.Skip("no Chromium-based browser on this machine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b, err := launchPort(ctx, found.Path, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	if err := b.ready(ctx); err != nil {
		t.Fatal(err)
	}
	p, err := b.NewPage(ctx, "data:text/html,<title>t</title>", func(Event) {}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.Settle(ctx, time.Second)
	var title string
	if err := p.Evaluate(ctx, "document.title", &title); err != nil || title != "t" {
		t.Fatalf("title %q, %v", title, err)
	}
}

// An agent reads a page as an outline and acts on its numbered elements.
func TestAnAgentActsOnTheOutline(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	page := `data:text/html,<label>Name <input id=n></label><button onclick="document.title='hi '+n.value">Greet</button>`
	p, err := b.NewPage(ctx, page, func(Event) {}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.Settle(ctx, 5*time.Second)
	outline, err := p.Outline(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ref := func(line string) int {
		for _, l := range strings.Split(outline, "\n") {
			if strings.Contains(l, line) {
				n, err := ParseRef(strings.Fields(strings.TrimSpace(l))[0])
				if err != nil {
					t.Fatalf("%q: %v", l, err)
				}
				return n
			}
		}
		t.Fatalf("no %q in\n%s", line, outline)
		return 0
	}
	box, err := p.Locate(ctx, ref(`textbox "Name"`))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Click(ctx, box); err != nil {
		t.Fatal(err)
	}
	if err := p.Insert(ctx, "Ada"); err != nil {
		t.Fatal(err)
	}
	box, err = p.Locate(ctx, ref(`button "Greet"`))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Click(ctx, box); err != nil {
		t.Fatal(err)
	}
	p.Settle(ctx, time.Second)
	var title string
	if err := p.Evaluate(ctx, "document.title", &title); err != nil || title != "hi Ada" {
		t.Fatalf("title %q, %v", title, err)
	}
}
