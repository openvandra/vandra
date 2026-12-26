package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/app/internal/hidden"
)

// closeGrace is how long the browser has to close before it is killed.
const closeGrace = 5 * time.Second

// Browser is a running browser of Vandra's own profile.
type Browser struct {
	cmd *exec.Cmd
	// held is the holder running it, if one does, in place of cmd.
	held *agentprocess.Held
	c    *conn
	// UserAgent is what pages are told the browser is, as a browser a
	// person runs would say: without the headless mark.
	UserAgent string

	mu       sync.Mutex
	handlers map[string]func(Event)
	// targets takes pages the browser opened itself, as for a link to a
	// new window, and pages that closed.
	targets func(Target)
	exited  chan struct{}
	// left says the Node let go of the browser's holder.
	left bool
	// dir is where the extension it streams pages with is written.
	dir     string
	capture capturer
	// clipboardGate holds the browser's own clipboard for one copy.
	clipboardOnce sync.Once
	clipboardGate chan struct{}
}

// Target is a page the browser opened or closed of itself.
type Target struct {
	ID string
	// Opener is the page that opened it, if one did.
	Opener string
	URL    string
	Closed bool
}

// OnTargets sets what takes pages the browser opens or closes of itself;
// it must not block.
func (b *Browser) OnTargets(f func(Target)) {
	b.mu.Lock()
	b.targets = f
	b.mu.Unlock()
}

// screen is the display pages are told they are on, a common one, where
// a headless browser would say its own small default.
const screenWidth, screenHeight = 1920, 1080

// args are the browser's switches: headless, of profile, driven through
// debugging (the pipe, or a port of this machine only), and without what
// marks a browser as automated or asks for the user's attention. agent,
// if set, is the user agent it gives everywhere, workers too.
func args(profile, debugging, agent string) []string {
	a := []string{
		"--headless=new",
		debugging,
		"--user-data-dir=" + profile,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-blink-features=AutomationControlled",
		"--mute-audio",
		"--hide-crash-restore-bubble",
		// A screen of twice the pixels, as a laptop's is: frames are never
		// sharper than the screen, whatever the viewer's ratio.
		fmt.Sprintf("--screen-info={%dx%d devicePixelRatio=2}", screenWidth*2, screenHeight*2),
		fmt.Sprintf("--window-size=%d,%d", screenWidth, screenHeight),
		// The extension pages are streamed with, loaded through the pipe,
		// captures them without a person invoking it.
		"--enable-unsafe-extension-debugging",
		"--allowlisted-extension-id=" + captureID(),
	}
	if agent != "" {
		a = append(a, "--user-agent="+agent)
	}
	a = append(a, "about:blank")
	switch runtime.GOOS {
	case "darwin":
		// Its own profile would otherwise ask for the login keychain.
		a = append(a, "--use-mock-keychain")
	case "linux":
		a = append(a, "--password-store=basic")
	}
	return a
}

// agents are the user agents browsers said they were, by path, so the
// next is started saying so without the headless mark.
var agents sync.Map

// Launch starts the browser at path with its profile in profile, driven
// through a pipe, or where a system passes none, a port of this machine.
// A browser first started here is started again, once it has said what
// it is, to say so without the headless mark. With hold, a holder runs
// it, where the system lets a pipe be passed.
func Launch(ctx context.Context, path, profile string, hold func() *Hold) (*Browser, error) {
	asked, _ := agents.Load(path)
	agent, _ := asked.(string)
	b, err := launch(ctx, path, profile, agent, hold)
	if err != nil {
		return nil, err
	}
	if b.UserAgent == agent {
		return b, nil
	}
	agents.Store(path, b.UserAgent)
	_ = b.Close()
	return launch(ctx, path, profile, b.UserAgent, hold)
}

func launch(ctx context.Context, path, profile, agent string, hold func() *Hold) (*Browser, error) {
	var b *Browser
	var err error
	if h := holdOf(hold); h != nil && pipes {
		b, err = launchHeld(ctx, h, path, profile, agent)
	} else {
		b, err = launchPiped(ctx, path, profile, agent)
	}
	if errors.Is(err, errors.ErrUnsupported) {
		b, err = launchPort(ctx, path, profile, agent)
	}
	if err != nil {
		return nil, err
	}
	b.dir = filepath.Dir(profile)
	return b, b.ready(ctx)
}

func launchPiped(ctx context.Context, path, profile, agent string) (*Browser, error) {
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return nil, err
	}
	cmd := hidden.Command(path, args(profile, "--remote-debugging-pipe", agent)...)
	r, w, child, closer, err := attachPipe(cmd)
	if err != nil {
		return nil, err
	}
	err = cmd.Start()
	_ = child.Close()
	if err != nil {
		_ = closer.Close()
		return nil, err
	}
	b := &Browser{cmd: cmd, handlers: map[string]func(Event){}, exited: make(chan struct{})}
	b.c = pipeConn(r, w, b.dispatch)
	go func() {
		_ = cmd.Wait()
		close(b.exited)
		_ = closer.Close()
	}()
	return b, nil
}

// ready reads what the browser says it is, and has it tell of the pages
// it opens itself.
func (b *Browser) ready(ctx context.Context) error {
	var v struct {
		UserAgent string `json:"userAgent"`
		Product   string `json:"product"`
	}
	if err := b.c.call(ctx, "", "Browser.getVersion", nil, &v); err != nil {
		b.kill()
		return err
	}
	b.UserAgent = userAgent(v.UserAgent, v.Product)
	if err := b.c.call(ctx, "", "Target.setDiscoverTargets", map[string]any{"discover": true}, nil); err != nil {
		b.kill()
		return err
	}
	return nil
}

// major is a browser's major version in its user agent.
var major = regexp.MustCompile(`((?:Chrome|Edg)/)\d+\.`)

// userAgent is agent, as the browser of product says it, without the
// headless mark and of product's version, which an update may have
// changed since agent was asked for.
func userAgent(agent, product string) string {
	agent = strings.Replace(agent, "HeadlessChrome/", "Chrome/", 1)
	_, version, _ := strings.Cut(product, "/")
	if m, _, ok := strings.Cut(version, "."); ok {
		agent = major.ReplaceAllString(agent, "${1}"+m+".")
	}
	return agent
}

// dispatch passes an event to its page's handler.
func (b *Browser) dispatch(e Event) {
	b.mu.Lock()
	h := b.handlers[e.Session]
	targets := b.targets
	b.mu.Unlock()
	if e.Method == "Target.detachedFromTarget" {
		var d struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(e.Params, &d) == nil {
			b.mu.Lock()
			h = b.handlers[d.SessionID]
			b.mu.Unlock()
			if h != nil {
				h(e)
			}
		}
		return
	}
	if e.Session == "" && targets != nil {
		var t struct {
			TargetID   string `json:"targetId"`
			TargetInfo struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
				OpenerID string `json:"openerId"`
				URL      string `json:"url"`
			} `json:"targetInfo"`
		}
		if json.Unmarshal(e.Params, &t) == nil {
			switch e.Method {
			case "Target.targetCreated":
				if t.TargetInfo.Type == "page" {
					targets(Target{ID: t.TargetInfo.TargetID, Opener: t.TargetInfo.OpenerID, URL: t.TargetInfo.URL})
				}
			case "Target.targetDestroyed":
				targets(Target{ID: t.TargetID, Closed: true})
			}
		}
		return
	}
	if h != nil {
		h(e)
	}
}

// Call sends a browser-wide method.
func (b *Browser) Call(ctx context.Context, method string, params, out any) error {
	return b.c.call(ctx, "", method, params, out)
}

// Done is closed once the browser has exited.
func (b *Browser) Done() <-chan struct{} { return b.exited }

// Close asks the browser to close, then kills it if it has not.
func (b *Browser) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), closeGrace)
	defer cancel()
	_ = b.c.call(ctx, "", "Browser.close", nil, nil)
	select {
	case <-b.exited:
	case <-ctx.Done():
		b.kill()
	}
	return nil
}

func (b *Browser) kill() {
	if b.held != nil {
		b.held.Kill()
	} else {
		_ = b.cmd.Process.Kill()
	}
	<-b.exited
}

func holdOf(hold func() *Hold) *Hold {
	if hold == nil {
		return nil
	}
	return hold()
}

// Page is one tab of the browser.
type Page struct {
	b       *Browser
	Target  string
	session string
	events  func(Event)

	// life ends when the page is closed or gone.
	life context.Context
	end  context.CancelFunc

	clipboardOnce sync.Once
	clipboardGate chan struct{}
	mu            sync.Mutex
	frame         func(Frame)
	inputActive   time.Time
	inputWaking   bool
	fresh         freshFrames
	// seen takes what the helper sees, if set before the page loads.
	seen func(Seen)
	// frameID is the page's main frame, where the helper runs.
	frameID string
	// at is where the pointer was last.
	at struct{ X, Y float64 }
	// console says whether the page's console is followed.
	console bool
	// drag is what a drag the page began carries, while the mouse drags it.
	drag json.RawMessage
	// dragEntered says the page was told the drag entered it.
	dragEntered bool
	// changes tells the capture page of the page's changes, once streamed.
	changes *changes
}

// NewPage opens a tab at url, passing its events to events, which must
// not block.
func (b *Browser) NewPage(ctx context.Context, url string, events func(Event), seen func(Seen)) (*Page, error) {
	var t struct {
		TargetID string `json:"targetId"`
	}
	if err := b.c.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &t); err != nil {
		return nil, err
	}
	p, err := b.Attach(ctx, t.TargetID, events, seen)
	if err != nil {
		return nil, err
	}
	if url != "" && url != "about:blank" {
		if err := p.Navigate(ctx, url); err != nil {
			_ = p.Close(ctx)
			return nil, err
		}
	}
	return p, nil
}

// Attach drives a page the browser opened itself, passing its events to
// events and what its helper sees to seen, neither of which may block.
func (b *Browser) Attach(ctx context.Context, target string, events func(Event), seen func(Seen)) (*Page, error) {
	t := struct{ TargetID string }{target}
	var s struct {
		SessionID string `json:"sessionId"`
	}
	if err := b.c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": t.TargetID, "flatten": true}, &s); err != nil {
		return nil, err
	}
	p := &Page{b: b, Target: t.TargetID, session: s.SessionID, events: events, seen: seen}
	p.life, p.end = context.WithCancel(context.Background())
	b.mu.Lock()
	b.handlers[s.SessionID] = p.handle
	b.mu.Unlock()
	// Runtime is not enabled: a page can tell it is, by what it logs.
	err := p.Call(ctx, "Page.enable", nil, nil)
	if err == nil {
		// Its drags are carried by Mouse: the browser has no window to.
		err = p.Call(ctx, "Input.setInterceptDrags", map[string]any{"enabled": true}, nil)
	}
	if err == nil {
		err = p.SetViewport(ctx, DefaultViewport)
	}
	if err == nil {
		err = p.instrument(ctx)
	}
	if err != nil {
		_ = p.Close(ctx)
		return nil, err
	}
	go p.listen()
	return p, nil
}

// Console has the page's console messages and errors passed on as
// events, or not. While they are, the page can tell it is driven.
func (p *Page) Console(ctx context.Context, on bool) error {
	p.mu.Lock()
	was := p.console
	p.console = on
	p.mu.Unlock()
	if was == on {
		return nil
	}
	method := "Runtime.disable"
	if on {
		method = "Runtime.enable"
	}
	return p.Call(ctx, method, nil, nil)
}

// Call sends method to the page.
func (p *Page) Call(ctx context.Context, method string, params, out any) error {
	return p.b.c.call(ctx, p.session, method, params, out)
}

// Navigate loads url in the page.
func (p *Page) Navigate(ctx context.Context, url string) error {
	var r struct {
		ErrorText string `json:"errorText"`
	}
	if err := p.Call(ctx, "Page.navigate", map[string]any{"url": url}, &r); err != nil {
		return err
	}
	if r.ErrorText != "" {
		return errors.New("browser: " + r.ErrorText)
	}
	return nil
}

// Close closes the tab.
func (p *Page) Close(ctx context.Context) error {
	p.end()
	p.mu.Lock()
	ch := p.changes
	p.mu.Unlock()
	p.b.mu.Lock()
	delete(p.b.handlers, p.session)
	if ch != nil {
		delete(p.b.handlers, ch.session)
	}
	p.b.mu.Unlock()
	return p.b.c.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": p.Target}, nil)
}

// Evaluate runs expression in the page, among its own scripts, and
// decodes its value into out. They can see it run; Inspect is unseen.
func (p *Page) Evaluate(ctx context.Context, expression string, out any) error {
	return p.evaluate(ctx, 0, expression, out)
}

// Inspect runs expression in the page's document apart from its
// scripts, which cannot see it, and decodes its value into out.
func (p *Page) Inspect(ctx context.Context, expression string, out any) error {
	id, err := p.helperContext(ctx)
	if err != nil {
		return err
	}
	return p.evaluate(ctx, id, expression, out)
}

func (p *Page) evaluate(ctx context.Context, context int, expression string, out any) error {
	params := map[string]any{"expression": expression, "returnByValue": true, "awaitPromise": true}
	if context != 0 {
		params["contextId"] = context
	}
	var r struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := p.Call(ctx, "Runtime.evaluate", params, &r); err != nil {
		return err
	}
	if r.Exception != nil {
		return errors.New("browser: " + r.Exception.Text)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(r.Result.Value, out)
}
