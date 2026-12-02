package browser

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// capture is an extension the browser streams its pages with: it encodes
// a page's video and passes it on by a binding on its own page, which no
// site sees.
//
//go:embed capture
var capture embed.FS

// The codecs pages are streamed in, as WebCodecs names them: H.264,
// where the machine encodes it, else VP9; AV1, to save data.
const (
	H264 = "avc1.640034"
	VP9  = "vp09.00.10.08"
	AV1  = "av01.0.08M.08"
)

// StreamCodecs are the codecs pages are streamed in, the one preferred
// first.
var StreamCodecs = []string{H264, VP9, AV1}

const (
	// streamFPS is the frames a second a stream goes at, at most.
	streamFPS = 60
	// captureWait bounds the extension's worker starting.
	captureWait = 5 * time.Second
	// captureBinding is what the capture page passes pieces by.
	captureBinding = "vandraCapture"
)

// captureID is the extension's ID, which its key sets.
var captureID = sync.OnceValue(func() string {
	raw, err := capture.ReadFile("capture/manifest.json")
	if err != nil {
		panic(err)
	}
	var m struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		panic(err)
	}
	der, err := base64.StdEncoding.DecodeString(m.Key)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(der)
	id := []byte(hex.EncodeToString(sum[:16]))
	for i, c := range id {
		n, _ := strconv.ParseUint(string(c), 16, 8)
		id[i] = 'a' + byte(n)
	}
	return string(id)
})

// Piece is a piece of a page's video.
type Piece struct {
	// Codec is the one of StreamCodecs it is in.
	Codec string
	Key   bool
	// Timestamp is in microseconds.
	Timestamp int64
	// Width and Height are the picture's, in device pixels.
	Width, Height int
	Data          []byte
	// Slow, in a piece of no data, says the encoder put out fewer than
	// half the frames it was to for a second while the page changed.
	Slow bool
}

// ErrNoStream says the browser cannot stream pages.
var ErrNoStream = errors.New("browser: pages cannot be streamed")

// capturer drives the extension in a browser.
type capturer struct {
	// order has streams start and stop one at a time; never taken on the
	// browser's reading goroutine.
	order sync.Mutex

	mu sync.Mutex
	// worker and page are the sessions of its worker and its page, once
	// attached.
	worker, page string
	streams      map[string]captureStream
	last         int64
}

// captureStream is a page's stream, told from the one before it by id.
type captureStream struct {
	id    int64
	piece func(Piece, error)
	// at is when its last piece came, and width by height its size then.
	at            time.Time
	width, height int
	// fps is the frames a second it is encoded at, at most.
	fps int
}

// sessions returns the extension's worker's and page's sessions.
func (c *capturer) sessions() (worker, page string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.worker, c.page
}

// Stream streams the page's video at width by height device pixels,
// encoded at fps frames a second at most, in the first of codecs the
// browser encodes, passing each piece to piece, which must not block,
// until Unstream or the stream ends, when it is passed an error. It
// returns the stream's id, which its changes name.
func (p *Page) Stream(ctx context.Context, width, height, fps, bitrate int, codecs []string, piece func(Piece, error)) (int64, error) {
	fps = min(max(fps, 1), streamFPS)
	b := p.b
	c := &b.capture
	c.order.Lock()
	defer c.order.Unlock()
	worker, err := b.loadCapture(ctx)
	if err != nil {
		return 0, err
	}
	// A tab's stream is stopped before the worker gives another, and
	// what the one before says once stopped goes to nobody.
	c.mu.Lock()
	delete(c.streams, p.Target)
	c.last++
	id := c.last
	page := c.page
	c.mu.Unlock()
	if page != "" {
		_ = b.evaluate(ctx, page, fmt.Sprintf("stop(%q)", p.Target), nil)
	}
	var stream string
	if err := b.evaluate(ctx, worker, fmt.Sprintf("streamOf(%q)", p.Target), &stream); err != nil {
		return 0, fmt.Errorf("%w: %w", ErrNoStream, err)
	}
	page, err = b.capturePage(ctx)
	if err != nil {
		return 0, err
	}
	c.mu.Lock()
	c.streams[p.Target] = captureStream{id: id, piece: piece, fps: fps}
	c.mu.Unlock()
	opts, _ := json.Marshal(map[string]any{"id": id, "width": width, "height": height, "fps": streamFPS, "encode": fps, "bitrate": bitrate, "codecs": codecs})
	if err := b.evaluate(ctx, page, fmt.Sprintf("start(%q, %q, %s)", p.Target, stream, opts), nil); err != nil {
		c.mu.Lock()
		delete(c.streams, p.Target)
		c.mu.Unlock()
		return 0, fmt.Errorf("%w: %w", ErrNoStream, err)
	}
	if err := p.watchChanges(ctx); err != nil {
		c.mu.Lock()
		delete(c.streams, p.Target)
		c.mu.Unlock()
		_ = b.evaluate(ctx, page, fmt.Sprintf("stop(%q)", p.Target), nil)
		return 0, fmt.Errorf("%w: %w", ErrNoStream, err)
	}
	return id, nil
}

// Unstream stops the page's stream, if one goes.
func (p *Page) Unstream(ctx context.Context) error {
	c := &p.b.capture
	c.order.Lock()
	defer c.order.Unlock()
	c.mu.Lock()
	_, ok := c.streams[p.Target]
	delete(c.streams, p.Target)
	page := c.page
	c.mu.Unlock()
	if !ok {
		return nil
	}
	_ = p.unwatchChanges(ctx)
	return p.b.evaluate(ctx, page, fmt.Sprintf("stop(%q)", p.Target), nil)
}

// StreamKey has the stream's next piece be one to start from.
func (p *Page) StreamKey(ctx context.Context) error {
	_, page := p.b.capture.sessions()
	return p.b.evaluate(ctx, page, fmt.Sprintf("key(%q)", p.Target), nil)
}

// StreamFPS sets the frames a second stream id is encoded at, at most
// streamFPS: the page is captured at that rate all the same. A stream
// started since is left as it is.
func (p *Page) StreamFPS(ctx context.Context, id int64, fps int) error {
	fps = min(max(fps, 1), streamFPS)
	c := &p.b.capture
	c.mu.Lock()
	if s, ok := c.streams[p.Target]; ok && s.id == id {
		s.fps = fps
		c.streams[p.Target] = s
	}
	page := c.page
	c.mu.Unlock()
	return p.b.evaluate(ctx, page, fmt.Sprintf("fps(%q, %d, %d)", p.Target, id, fps), nil)
}

// StreamRate sets the bits a second stream id aims at; a stream started
// since is left as it is.
func (p *Page) StreamRate(ctx context.Context, id int64, bitrate int) error {
	_, page := p.b.capture.sessions()
	return p.b.evaluate(ctx, page, fmt.Sprintf("rate(%q, %d, %d)", p.Target, id, bitrate), nil)
}

// loadCapture loads the extension, once, and returns its worker's
// session.
func (b *Browser) loadCapture(ctx context.Context) (string, error) {
	c := &b.capture
	if worker, _ := c.sessions(); worker != "" {
		return worker, nil
	}
	if b.dir == "" {
		return "", ErrNoStream
	}
	dir := filepath.Join(b.dir, "capture")
	if err := writeCapture(dir); err != nil {
		return "", err
	}
	var r struct {
		ID string `json:"id"`
	}
	if err := b.c.call(ctx, "", "Extensions.loadUnpacked", map[string]any{"path": dir}, &r); err != nil {
		return "", fmt.Errorf("%w: %w", ErrNoStream, err)
	}
	if r.ID != captureID() {
		return "", fmt.Errorf("%w: the extension loaded as %s", ErrNoStream, r.ID)
	}
	worker, err := b.attachCapture(ctx, "service_worker", "/worker.js", b.captureGone)
	if err != nil {
		return "", err
	}
	// Attached, it may not have run its script yet.
	for deadline := time.Now().Add(captureWait); ; {
		var ready bool
		if err := b.evaluate(ctx, worker, `typeof streamOf === "function"`, &ready); err != nil {
			return "", fmt.Errorf("%w: %w", ErrNoStream, err)
		}
		if ready {
			break
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("%w: its worker did not start", ErrNoStream)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	c.mu.Lock()
	c.worker = worker
	if c.streams == nil {
		c.streams = map[string]captureStream{}
	}
	c.mu.Unlock()
	return worker, nil
}

// capturePage takes the page the worker opens to stream on, returning
// its session.
func (b *Browser) capturePage(ctx context.Context) (string, error) {
	c := &b.capture
	if _, page := c.sessions(); page != "" {
		return page, nil
	}
	page, err := b.attachCapture(ctx, "", "/capture.html", b.captured)
	if err != nil {
		return "", err
	}
	if err := b.c.call(ctx, page, "Runtime.addBinding", map[string]any{"name": captureBinding}, nil); err != nil {
		return "", err
	}
	if err := b.c.call(ctx, page, "Runtime.enable", nil, nil); err != nil {
		return "", err
	}
	// Focused, its page may read and write the browser's clipboard.
	if err := b.c.call(ctx, page, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true}, nil); err != nil {
		return "", err
	}
	c.mu.Lock()
	c.page = page
	c.mu.Unlock()
	return page, nil
}

// captureGone forgets the extension's worker, once gone: the extension
// is loaded again for the next stream.
func (b *Browser) captureGone(e Event) {
	if e.Method != "Target.detachedFromTarget" {
		return
	}
	b.capture.mu.Lock()
	b.capture.worker = ""
	b.capture.mu.Unlock()
}

// attachCapture attaches to the extension's target of kind (any, if
// empty) at path, waiting for it to start, passing its events to events.
func (b *Browser) attachCapture(ctx context.Context, kind, path string, events func(Event)) (string, error) {
	url := "chrome-extension://" + captureID() + path
	deadline := time.Now().Add(captureWait)
	for {
		var r struct {
			TargetInfos []struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
				URL      string `json:"url"`
			} `json:"targetInfos"`
		}
		if err := b.c.call(ctx, "", "Target.getTargets", nil, &r); err != nil {
			return "", err
		}
		for _, t := range r.TargetInfos {
			if t.URL == url && (kind == "" || t.Type == kind) {
				var s struct {
					SessionID string `json:"sessionId"`
				}
				if err := b.c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": t.TargetID, "flatten": true}, &s); err != nil {
					return "", err
				}
				b.mu.Lock()
				b.handlers[s.SessionID] = events
				b.mu.Unlock()
				return s.SessionID, nil
			}
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("%w: its %s did not start", ErrNoStream, path)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// captured takes the capture page's events, on the reading goroutine.
func (b *Browser) captured(e Event) {
	c := &b.capture
	switch e.Method {
	case "Target.detachedFromTarget":
		// Its page closed: every stream ends.
		c.mu.Lock()
		c.page = ""
		streams := c.streams
		c.streams = map[string]captureStream{}
		c.mu.Unlock()
		for _, s := range streams {
			s.piece(Piece{}, ErrNoStream)
		}
		return
	case "Runtime.bindingCalled":
	default:
		return
	}
	var call struct {
		Name    string `json:"name"`
		Payload string `json:"payload"`
	}
	if json.Unmarshal(e.Params, &call) != nil || call.Name != captureBinding {
		return
	}
	var m struct {
		Tab       string `json:"tab"`
		Stream    int64  `json:"stream"`
		Codec     string `json:"codec"`
		Key       bool   `json:"key"`
		Timestamp int64  `json:"timestamp"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		Data      string `json:"data"`
		Ended     bool   `json:"ended"`
		Error     string `json:"error"`
		Slow      bool   `json:"slow"`
	}
	if json.Unmarshal([]byte(call.Payload), &m) != nil {
		return
	}
	c.mu.Lock()
	s, ok := c.streams[m.Tab]
	ok = ok && s.id == m.Stream
	if ok && m.Ended {
		delete(c.streams, m.Tab)
	} else if ok && !m.Slow {
		s.at, s.width, s.height = time.Now(), m.Width, m.Height
		c.streams[m.Tab] = s
	}
	c.mu.Unlock()
	if !ok {
		return
	}
	if m.Slow {
		s.piece(Piece{Slow: true}, nil)
		return
	}
	if m.Ended {
		err := ErrNoStream
		if m.Error != "" {
			err = fmt.Errorf("%w: %s", ErrNoStream, m.Error)
		}
		s.piece(Piece{}, err)
		return
	}
	data, err := base64.StdEncoding.DecodeString(m.Data)
	if err != nil {
		return
	}
	if !slices.Contains(StreamCodecs, m.Codec) {
		return
	}
	s.piece(Piece{Codec: m.Codec, Key: m.Key, Timestamp: m.Timestamp, Width: m.Width, Height: m.Height, Data: data}, nil)
}

// evaluate runs expression in a session's page or worker, awaiting what
// it returns into out, if set.
func (b *Browser) evaluate(ctx context.Context, session, expression string, out any) error {
	if session == "" {
		return ErrNoStream
	}
	var r struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	err := b.c.call(ctx, session, "Runtime.evaluate", map[string]any{"expression": expression, "awaitPromise": true, "returnByValue": true}, &r)
	if err != nil {
		return err
	}
	if d := r.ExceptionDetails; d != nil {
		text := d.Exception.Description
		if text == "" {
			text = d.Text
		}
		text, _, _ = strings.Cut(text, "\n")
		return errors.New(text)
	}
	if out == nil || len(r.Result.Value) == 0 {
		return nil
	}
	return json.Unmarshal(r.Result.Value, out)
}

// writeCapture writes the extension's files to dir.
func writeCapture(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return fs.WalkDir(capture, "capture", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := capture.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, d.Name()), raw, 0o600)
	})
}
