package agentprocess

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/tail"
)

// A holder is a small process that runs one agent and holds its pipes, so
// that the agent carries on while the Node restarts. It keeps what went in
// and came out since the turn started for the next Node to catch up on,
// and serves one Node at a time on a unix socket.

const (
	// maxOutLog bounds the output kept since the mark unless a Spec says
	// otherwise; past it the log starts again from the pinned output, and
	// a Node attaching then learns only that and what follows.
	maxOutLog = 64 << 20
	// maxInLog bounds the input kept since the mark.
	maxInLog = 4 << 20
	// maxPins and maxPinned bound the output pinned at once, such as the
	// requests waiting for the user.
	maxPins   = 64
	maxPinned = 8 << 20
	// maxStderr bounds the agent's stderr kept, of which only the end
	// explains why it stopped.
	maxStderr = 8 << 10
	// maxSpec bounds what a holder is told to run.
	maxSpec = 1 << 20
	// readChunk is how much output is read at once.
	readChunk = 32 << 10
	// inputQueue bounds the frames waiting for the agent to take them.
	inputQueue = 16
)

var (
	// sendTimeout bounds writing to the Node or to the agent: one that takes
	// nothing for that long is wedged.
	sendTimeout = 10 * time.Second
	// orphanAfter is how long a holder carries on with no Node before it
	// ends its agent: the Node it served has gone for good.
	orphanAfter = 30 * time.Minute
	// drainGrace bounds waiting for what the Node before wrote ahead of
	// letting go, when another attaches.
	drainGrace = time.Second
)

// Spec is what a holder runs, and where it serves.
type Spec struct {
	// ExtraFiles require an in-process holder. Hold ties its lifetime to
	// the caller's context and waits for it to exit on release.
	ExtraFiles    []*os.File `json:"-"`
	DiscardStderr bool
	Terminal      bool   `json:"terminal,omitempty"`
	Socket        string `json:"socket"`
	// InspectSocket, when set, serves a read-only holder state snapshot without
	// disrupting an attached Node. Failure to bind it never blocks starting.
	InspectSocket string          `json:"inspectSocket,omitempty"`
	Name          string          `json:"name"`
	Args          []string        `json:"args"`
	Env           []string        `json:"env"`
	Dir           string          `json:"dir"`
	Tag           json.RawMessage `json:"tag,omitempty"`
	// WriteTimeout bounds the agent taking a frame of input; one that
	// takes none for that long is wedged, and killed. Zero is ten seconds.
	WriteTimeout time.Duration `json:"writeTimeout,omitempty"`
	// MaxOutput bounds the output kept since the mark. Zero is 64 MiB.
	MaxOutput int `json:"maxOutput,omitempty"`
	// CaptureTail merges the command's output and keeps its latest bytes.
	CaptureTail bool `json:"captureTail,omitempty"`
	// Deadline is the absolute time a Node-held command must stop.
	Deadline time.Time `json:"deadline,omitempty"`
}

type hello struct {
	Version int  `json:"v"`
	Pid     int  `json:"pid"`
	Lost    bool `json:"lost,omitempty"`
	Input   int  `json:"in"`
	// Output is how much output since the mark follows the input; an
	// earlier holder says nothing of it.
	Output *int            `json:"out"`
	Tag    json.RawMessage `json:"tag,omitempty"`
	// Parts says it commits input sent in parts only once the last
	// arrives; an earlier holder does not, and is written to as before.
	Parts bool `json:"parts,omitempty"`
}

// Exit is how a held agent ended.
type Exit struct {
	Status  string `json:"status,omitempty"`
	Stderr  string `json:"stderr,omitempty"`
	Code    *int   `json:"code,omitempty"`
	Expired bool   `json:"expired,omitempty"`
}

type holder struct {
	terminal *terminalScreen
	// unlisten stops taking Nodes, once one has let the holder go.
	unlisten        func()
	pty             *PTY
	kill, terminate func()
	wait            func() error
	pid             int
	stderr          *tail.Buffer
	stdin           io.WriteCloser
	// input holds frames for the agent, nil for closing its input.
	input        chan []byte
	writeTimeout time.Duration
	quit         chan struct{}
	// orphanAfter is taken when the holder starts.
	orphanAfter time.Duration
	maxOut      int
	captureTail bool

	mu sync.Mutex
	// node is the Node attached last, whose frames are carried out until
	// it hangs up or another attaches; conn is it while it takes output.
	node, conn net.Conn
	// served is closed once node's frames have all been carried out.
	served   chan struct{}
	lastSeen time.Time
	out, in  []byte
	// lost says the logs miss some of what passed since the mark.
	lost   bool
	inLost bool
	// pins is the output kept apart from the log, oldest first.
	pins     []pin
	pinned   int
	tag      json.RawMessage
	exit     *Exit
	quitOnce sync.Once
	// failed is why the holder killed the agent, if it did.
	failed  string
	expired bool
}

// pin is output kept for a Node attaching after the log outgrew its bound.
type pin struct {
	key  string
	data []byte
}

// RunHolder reads a Spec from spec and holds its agent, telling ready
// once it serves. It returns when the agent has ended and a Node has
// learned so, or when no Node has come for too long.
func RunHolder(spec io.Reader, ready io.WriteCloser) error {
	var s Spec
	err := json.NewDecoder(io.LimitReader(spec, maxSpec)).Decode(&s)
	if err != nil {
		err = fmt.Errorf("hold: reading the spec: %w", err)
	}
	if err == nil {
		err = Serve(s, func(err error) {
			if err != nil {
				_, _ = fmt.Fprintf(ready, "error: %v\n", err)
			} else {
				_, _ = io.WriteString(ready, "ok\n")
			}
			_ = ready.Close()
		})
		return err
	}
	_, _ = fmt.Fprintf(ready, "error: %v\n", err)
	_ = ready.Close()
	return err
}

// Serve holds s's agent, as RunHolder does, calling ready exactly once.
func Serve(s Spec, ready func(error)) error {
	return serve(s, ready, nil)
}

func serve(s Spec, ready func(error), stop <-chan struct{}) error {
	ln, err := listen(s.Socket)
	if err != nil {
		ready(err)
		return err
	}
	var qln net.Listener
	if s.InspectSocket != "" {
		if l, qerr := listen(s.InspectSocket); qerr == nil {
			qln = l
		}
	}
	// Closing the listener unlinks the socket before it stops serving;
	// removing it again could take away the socket of a holder started
	// for the same session since.
	h, out, err := startHeld(s)
	if err != nil {
		if qln != nil {
			_ = qln.Close()
		}
		_ = ln.Close()
		ready(err)
		return err
	}
	defer func() {
		if qln != nil {
			_ = qln.Close()
		}
		_ = ln.Close()
	}()
	// Nothing the agent started outlives its holder.
	h.unlisten = sync.OnceFunc(func() {
		if qln != nil {
			_ = qln.Close()
		}
		_ = ln.Close()
	})
	ready(nil)
	if h.terminal != nil {
		go h.terminalReplies()
		defer h.closeTerminal()
	}
	// A temporary holder may stop before a Node even attaches to it.
	// Reap the process before its caller removes the working directory.
	if h.terminal != nil || stop != nil {
		pumped := make(chan struct{})
		go func() { defer close(pumped); h.pump(out) }()
		defer func() {
			h.kill()
			<-pumped
		}()
	} else {
		defer h.kill()
		go h.pump(out)
	}
	writerDone := make(chan struct{})
	defer close(writerDone)
	go h.write(writerDone)
	if qln != nil {
		go h.acceptInspect(qln)
	}
	go h.accept(ln)
	var deadline <-chan time.Time
	if !s.Deadline.IsZero() {
		t := time.NewTimer(time.Until(s.Deadline))
		defer t.Stop()
		deadline = t.C
	}
	tick := time.NewTicker(min(h.orphanAfter/4, time.Minute))
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return nil
		case <-h.quit:
			return nil
		case <-deadline:
			h.mu.Lock()
			running := h.exit == nil
			h.expired = running
			h.mu.Unlock()
			if running {
				h.kill()
			}
			// Leave the exit available to a Node that reconnects.
			deadline = nil
		case <-tick.C:
			if h.orphaned() {
				return errors.New("hold: no Node came back")
			}
		}
	}
}

// listen serves on socket, unless a holder already does.
func listen(socket string) (net.Listener, error) {
	if c, err := net.DialTimeout("unix", socket, time.Second); err == nil {
		_ = c.Close()
		return nil, fmt.Errorf("hold: %s is already held", socket)
	}
	_ = os.Remove(socket)
	return net.Listen("unix", socket)
}

func startHeld(s Spec) (*holder, io.ReadCloser, error) {
	stderr := tail.New(maxStderr)
	h := &holder{stderr: stderr, input: make(chan []byte, inputQueue), writeTimeout: cmp.Or(s.WriteTimeout, sendTimeout),
		quit: make(chan struct{}), lastSeen: time.Now(), tag: s.Tag, orphanAfter: orphanAfter, maxOut: cmp.Or(s.MaxOutput, maxOutLog), captureTail: s.CaptureTail}
	if !s.Deadline.IsZero() {
		h.orphanAfter = max(orphanAfter, time.Until(s.Deadline))
	}
	if s.Terminal {
		p, err := StartPTY(s.Name, s.Args, s.Dir, s.Env)
		if err != nil {
			return nil, nil, err
		}
		h.pty, h.stdin, h.kill, h.terminate, h.pid = p, p.Stream, p.Kill, p.Kill, p.cmd.Process.Pid
		h.terminal = newTerminalScreen()
		return h, p.Stream, nil
	}
	cmd, err := Command(s.Name, s.Args...)
	if err != nil {
		return nil, nil, err
	}
	cmd.Dir, cmd.Env = s.Dir, s.Env
	cmd.ExtraFiles = s.ExtraFiles
	if !s.DiscardStderr {
		cmd.Stderr = stderr
	}
	cmd.WaitDelay = time.Second
	stdin, in, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	cmd.Stdin = stdin
	out, err := cmd.StdoutPipe()
	if err != nil {
		_, _ = stdin.Close(), in.Close()
		return nil, nil, err
	}
	if s.CaptureTail {
		cmd.Stderr = cmd.Stdout
	}
	tree, err := Start(cmd)
	_ = stdin.Close()
	if err != nil {
		_, _ = in.Close(), out.Close()
		return nil, nil, fmt.Errorf("hold: start: %w", err)
	}
	h.kill, h.terminate, h.stdin, h.wait, h.pid = tree.Kill, tree.Terminate, in, cmd.Wait, cmd.Process.Pid
	return h, out, nil
}

// write passes input on to the agent, apart from the Node's frames, so
// that a wedged agent cannot hold up being killed.
func (h *holder) write(done <-chan struct{}) {
	for {
		var b []byte
		select {
		case <-done:
			return
		case b = <-h.input:
		}
		if b == nil {
			_ = h.stdin.Close()
			continue
		}
		// Killed if it takes none of it for a while, which ends the write:
		// a pipe on Windows has no deadline.
		wedged := time.AfterFunc(h.writeTimeout, func() { h.fail("writing its input: the write timed out") })
		_, err := h.stdin.Write(b)
		wedged.Stop()
		if err != nil {
			// A frame may be half written; nothing after it would parse.
			h.fail("writing its input: " + err.Error())
		}
	}
}

// queue hands b to write, or kills the agent if it is not keeping up.
func (h *holder) queue(b []byte) {
	select {
	case h.input <- b:
	default:
		h.fail("writing its input: the agent is not taking it")
	}
}

// fail kills the agent, saying why.
func (h *holder) fail(why string) {
	h.mu.Lock()
	if h.failed == "" {
		h.failed = why
	}
	h.mu.Unlock()
	h.kill()
}

// pump passes the agent's output on, keeping it for the next Node.
func (h *holder) pump(out io.Reader) {
	var err error
	if h.pty != nil {
		drained := make(chan struct{})
		go func() { defer close(drained); h.readOutput(out) }()
		err = h.pty.Wait(drained)
	} else {
		h.readOutput(out)
		err = h.wait()
	}
	h.finish(err)
}

func (h *holder) readOutput(out io.Reader) {
	buf := make([]byte, readChunk)
	for {
		n, err := out.Read(buf)
		if n > 0 {
			h.output(buf[:n])
		}
		if err != nil {
			break
		}
	}
}

func (h *holder) finish(err error) {
	status := ""
	if err != nil {
		status = err.Error()
	}
	h.mu.Lock()
	if h.failed != "" {
		status = h.failed
	}
	exit := &Exit{Status: status, Stderr: h.stderr.Last(maxStderr)}
	if h.captureTail {
		code := 0
		if err != nil {
			code = -1
			var processExit *exec.ExitError
			if errors.As(err, &processExit) {
				code = processExit.ExitCode()
			}
		}
		exit.Code, exit.Expired = &code, h.expired
	}
	b, _ := json.Marshal(exit)
	h.exit = exit
	if h.conn != nil && h.terminal != nil && h.terminal.dirty {
		h.send(frameOutput, h.terminal.paint(false))
	}
	if h.conn != nil {
		h.send(frameExit, b)
	}
	h.mu.Unlock()
}

// keepOut appends b to the output log. One outgrowing its bound starts
// again from the pinned output. Called with h.mu held.
func (h *holder) keepOut(b []byte) {
	if h.captureTail {
		if len(b) > h.maxOut {
			b = b[len(b)-h.maxOut:]
			h.out, h.lost = h.out[:0], true
		}
		if over := len(h.out) + len(b) - h.maxOut; over > 0 {
			h.out, h.lost = h.out[:copy(h.out, h.out[over:])], true
		}
		h.out = append(h.out, b...)
		return
	}
	if len(h.out)+len(b) > h.maxOut {
		h.out = h.out[:0]
		for _, p := range h.pins {
			h.out = append(h.out, p.data...)
		}
		h.lost = true
	}
	if len(h.out)+len(b) <= h.maxOut {
		h.out = append(h.out, b...)
	}
}

// keepIn appends b to the input log, which is given up once it outgrows
// its bound. Called with h.mu held.
func (h *holder) keepIn(b []byte) {
	switch {
	case h.inLost:
	case len(h.in)+len(b) > maxInLog:
		h.in, h.inLost, h.lost = nil, true, true
	default:
		h.in = append(h.in, b...)
	}
}

// pin keeps data under key apart from the log, within bounds. Called with
// h.mu held.
func (h *holder) pin(b []byte) {
	key, data, ok := bytes.Cut(b, []byte{0})
	if !ok {
		return
	}
	h.unpin(key)
	if len(h.pins) >= maxPins || h.pinned+len(data) > maxPinned {
		return
	}
	h.pins = append(h.pins, pin{key: string(key), data: bytes.Clone(data)})
	h.pinned += len(data)
}

// unpin forgets the data pinned under key. Called with h.mu held.
func (h *holder) unpin(key []byte) {
	for i, p := range h.pins {
		if p.key == string(key) {
			h.pinned -= len(p.data)
			h.pins = slices.Delete(h.pins, i, i+1)
			return
		}
	}
}

// send writes a frame to the Node, sending it no more if it does not
// take it. What it wrote before hanging up is still carried out, as its
// last tag. Called with h.mu held.
func (h *holder) send(kind byte, b []byte) {
	_ = h.conn.SetWriteDeadline(time.Now().Add(sendTimeout))
	if err := writeChunks(h.conn, kind, b); err != nil {
		// Hung up on for writing only: a Node that hung up may have left
		// frames unread, and a wedged one learns it is let go.
		_ = h.conn.(*net.UnixConn).CloseWrite()
		h.conn, h.lastSeen = nil, time.Now()
	}
}

func (h *holder) dropLocked(c net.Conn) {
	_ = c.Close()
	if h.conn == c {
		h.conn, h.lastSeen = nil, time.Now()
	}
	if h.node == c {
		h.node = nil
	}
}

func (h *holder) accept(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		h.attach(c)
	}
}

func (h *holder) acceptInspect(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go h.serveInspect(c)
	}
}

// serveInspect answers a read-only snapshot of the holder's tag and attachment
// state without touching or disrupting any active Node connection.
func (h *holder) serveInspect(c net.Conn) {
	defer func() { _ = c.Close() }()
	h.mu.Lock()
	info := HeldInfo{
		Version:  holdVersion,
		Pid:      h.pid,
		Attached: h.node != nil,
		Exited:   h.exit != nil,
		Lost:     h.lost,
		Input:    len(h.in),
		Tag:      bytes.Clone(h.tag),
	}
	in := bytes.Clone(h.in)
	h.mu.Unlock()
	b, err := json.Marshal(info)
	if err != nil {
		return
	}
	_ = c.SetWriteDeadline(time.Now().Add(sendTimeout))
	if err := writeChunks(c, frameHello, b); err != nil {
		return
	}
	if len(in) > 0 {
		_ = writeChunks(c, frameInput, in)
	}
}

// attach serves a Node, in place of any before it: first what it missed.
func (h *holder) attach(c net.Conn) {
	h.mu.Lock()
	served := h.served
	h.mu.Unlock()
	// A Node that lets go just after writing, as its last tag, has its
	// frames carried out before the next one learns the state.
	if served != nil {
		select {
		case <-served:
		case <-time.After(drainGrace):
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.node != nil {
		h.dropLocked(h.node)
	}
	output := h.out
	if h.terminal != nil {
		output = h.terminal.paint(true)
	}
	out := len(output)
	b, _ := json.Marshal(hello{Version: holdVersion, Pid: h.pid, Lost: h.lost, Input: len(h.in), Output: &out, Tag: h.tag, Parts: true})
	h.node, h.conn = c, c
	h.send(frameHello, b)
	if len(h.in) > 0 && h.conn == c {
		h.send(frameInput, h.in)
	}
	if len(output) > 0 && h.conn == c {
		h.send(frameOutput, output)
	}
	if h.exit != nil && h.conn == c {
		b, _ := json.Marshal(h.exit)
		h.send(frameExit, b)
	}
	h.served = make(chan struct{})
	go h.serve(c, h.served)
}

// serve carries out what the Node on c asks, then closes served.
func (h *holder) serve(c net.Conn, served chan struct{}) {
	defer close(served)
	defer func() {
		h.mu.Lock()
		h.dropLocked(c)
		h.mu.Unlock()
	}()
	var pending []byte
	for {
		kind, b, err := readFrame(c)
		if err != nil {
			return
		}
		h.mu.Lock()
		current := h.node == c
		h.mu.Unlock()
		if !current {
			return
		}
		if len(pending) > 0 && kind != frameWrite && kind != frameWritePart {
			return
		}

		switch kind {
		case frameWritePart:
			if len(pending)+len(b) > maxAtomicInput {
				return
			}
			pending = append(pending, b...)

		case frameWrite:
			if len(pending) > 0 {
				if len(pending)+len(b) > maxAtomicInput {
					return
				}
				b = append(pending, b...)
				pending = nil
			}

			h.mu.Lock()
			if h.terminal == nil {
				h.keepIn(b)
			}
			h.mu.Unlock()
			h.queue(b)
		case frameResize:
			h.resizeTerminal(b)
		case frameMark:
			h.mu.Lock()
			h.in, h.out, h.lost, h.inLost, h.pins, h.pinned = nil, nil, false, false, nil, 0
			h.mu.Unlock()
		case framePin:
			h.mu.Lock()
			h.pin(b)
			h.mu.Unlock()
		case frameUnpin:
			h.mu.Lock()
			h.unpin(b)
			h.mu.Unlock()
		case frameTag:
			h.mu.Lock()
			h.tag = json.RawMessage(b)
			h.mu.Unlock()
		case frameClose:
			h.queue(nil)
		case frameTerm:
			h.terminate()
		case frameKill:
			h.kill()
		case frameQuit:
			// Unlistened before the Node is hung up on, so that no Node
			// attaches to a holder that is going.
			h.unlisten()
			h.quitOnce.Do(func() { close(h.quit) })
			return
		}
	}
}

func (h *holder) orphaned() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conn == nil && time.Since(h.lastSeen) > h.orphanAfter
}
