package browser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/app/internal/hidden"
)

// heldOutput bounds what the browser says while no Node listens, kept for
// the next: frames stop once not taken, so events are most of it.
const heldOutput = 16 << 20

// Hold has a holder run the browser, so that it carries on with its pages
// while the Node restarts. Holder runs a holder and Pipe the browser on
// its stdin and stdout, as the vandra command does with arguments; the
// holder serves on Socket.
type Hold struct {
	Holder []string
	Pipe   []string
	Socket string
}

// ErrNotHeld says no holder runs a browser on a socket.
var ErrNotHeld = agentprocess.ErrNotHeld

func launchHeld(ctx context.Context, h *Hold, path, profile, agent string) (*Browser, error) {
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return nil, err
	}
	command := append(append([]string{}, h.Pipe[1:]...), path)
	command = append(command, args(profile, "--remote-debugging-pipe", agent)...)
	held, err := agentprocess.Hold(ctx, h.Holder, agentprocess.Spec{
		Socket: h.Socket, Name: h.Pipe[0], Args: command, Env: os.Environ(), MaxOutput: heldOutput,
	})
	if err != nil {
		return nil, err
	}
	b := fromHeld(held)
	// Marked with its switches from the start, for the next Node to know.
	if err := b.Keep(nil); err != nil {
		b.kill()
		return nil, err
	}
	return b, nil
}

// heldTag is what a holder keeps with the browser: the switches it was
// started with, and what the Node kept with it.
type heldTag struct {
	Switches string          `json:"switches"`
	Kept     json.RawMessage `json:"kept,omitempty"`
}

// switches names the switches a browser is started with now.
var switches = sync.OnceValue(func() string {
	sum := sha256.Sum256([]byte(strings.Join(args("", "", ""), "\n")))
	return hex.EncodeToString(sum[:8])
})

// errSwitches says a held browser was started with other switches than
// one would be now, as by an older Node: it is closed, for one started
// anew.
var errSwitches = errors.New("browser: started with other switches")

// Reattach takes the browser a holder runs on socket, as a Node before
// left it, with what that Node last kept with it. One started with other
// switches than a browser is now is closed.
func Reattach(ctx context.Context, socket string) (*Browser, []byte, error) {
	held, err := agentprocess.Attach(ctx, socket)
	if err != nil {
		return nil, nil, err
	}
	// What it said while nobody listened went to nobody.
	if err := held.Mark(); err != nil {
		held.Release()
		return nil, nil, err
	}
	b := fromHeld(held)
	b.dir = filepath.Dir(socket)
	var tag heldTag
	if json.Unmarshal(held.Tag, &tag) != nil || tag.Switches != switches() {
		_ = b.Close()
		return nil, nil, errSwitches
	}
	if err := b.ready(ctx); err != nil {
		return nil, nil, err
	}
	return b, tag.Kept, nil
}

func fromHeld(held *agentprocess.Held) *Browser {
	b := &Browser{held: held, handlers: map[string]func(Event){}, exited: make(chan struct{})}
	b.c = pipeConn(held.Output(), heldInput{held}, b.dispatch)
	go func() {
		<-held.Done()
		b.mu.Lock()
		left := b.left
		b.mu.Unlock()
		if !left {
			held.Forget()
		}
		close(b.exited)
	}()
	return b
}

// heldInput writes each message to the browser as one frame.
type heldInput struct{ h *agentprocess.Held }

func (w heldInput) Write(p []byte) (int, error) {
	if err := w.h.Write(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (w heldInput) WriteContext(ctx context.Context, p []byte) (int, error) {
	if err := w.h.WriteContext(ctx, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Keep leaves b with the browser's holder, for the next Node to find.
func (b *Browser) Keep(tag []byte) error {
	if b.held == nil {
		return nil
	}
	raw, err := json.Marshal(heldTag{Switches: switches(), Kept: tag})
	if err != nil {
		return err
	}
	return b.held.SetTag(raw)
}

// Held says whether a holder runs the browser.
func (b *Browser) Held() bool { return b.held != nil }

// Leave lets go of a held browser, which carries on for the next Node.
func (b *Browser) Leave() {
	b.mu.Lock()
	b.left = true
	b.mu.Unlock()
	// The next Node catches up from here, not on what this one took.
	_ = b.held.Mark()
	b.held.Release()
	<-b.exited
}

// RunPipe runs the browser of command, passing it stdin as its DevTools
// pipe's input and its output to stdout, for a holder to hold. It
// returns once the browser has exited.
func RunPipe(command []string, stdin io.Reader, stdout io.Writer) error {
	if len(command) == 0 {
		return errors.New("browser: no browser to run")
	}
	cmd := hidden.Command(command[0], command[1:]...)
	r, w, child, own, err := attachPipe(cmd)
	if err != nil {
		return err
	}
	defer func() { _ = own.Close() }()
	if err := cmd.Start(); err != nil {
		_ = child.Close()
		return err
	}
	_ = child.Close()
	var copies sync.WaitGroup
	copies.Go(func() {
		_, _ = io.Copy(stdout, r)
	})
	go func() {
		// Its input closed: the browser closes.
		_, _ = io.Copy(w, stdin)
		_ = own.Close()
	}()
	err = cmd.Wait()
	_ = own.Close()
	copies.Wait()
	return err
}

// Session is the page's DevTools session, which the next Node lets go of
// before it takes the page again.
func (p *Page) Session() string { return p.session }

// Open is a page open in the browser.
type Open struct {
	Target, URL, Title string
}

// Pages lists the pages open in the browser.
func (b *Browser) Pages(ctx context.Context) ([]Open, error) {
	var r struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
			URL      string `json:"url"`
			Title    string `json:"title"`
		} `json:"targetInfos"`
	}
	if err := b.c.call(ctx, "", "Target.getTargets", nil, &r); err != nil {
		return nil, err
	}
	var open []Open
	for _, t := range r.TargetInfos {
		if t.Type == "page" {
			open = append(open, Open{Target: t.TargetID, URL: t.URL, Title: t.Title})
		}
	}
	return open, nil
}

// Detach ends a page's DevTools session, as a Node before left it.
func (b *Browser) Detach(ctx context.Context, session string) error {
	return b.c.call(ctx, "", "Target.detachFromTarget", map[string]any{"sessionId": session}, nil)
}
