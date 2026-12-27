package agentprocess

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrNotHeld says no holder serves a socket.
var ErrNotHeld = errors.New("hold: no agent held there")

// ErrNotStarted means this Hold attempt could not have launched the agent.
var ErrNotStarted = errors.New("hold: agent did not start")

// readyTimeout bounds a new holder starting its agent.
const readyTimeout = 30 * time.Second

// Held is the Node's side of a holder: the agent it runs, and what it kept
// from before this Node attached.
type Held struct {
	conn   net.Conn
	finish func() // waits for a temporary holder and its child
	// Pid is the agent's process id.
	Pid int
	// Tag is what the Node last left with the holder.
	Tag json.RawMessage
	// Input is what went to the agent since the mark, and Lost says the
	// logs miss some of it, or of the output, having outgrown their bounds.
	Input []byte
	Lost  bool
	// Replay is how much of Output is what the holder kept since the
	// mark, which comes first; -1 where the holder did not say, as an
	// earlier one does not, and when that ends is not known.
	Replay int

	// parts: the holder commits input sent in parts only when it is whole.
	parts bool

	// agent and holder are the processes, told from any given their ids
	// later; holder's id is the system's word.
	agent, holder identity

	out     *outBuffer
	writeMu sync.Mutex
	done    chan struct{}
	exit    Exit
	err     error // the holder went before the agent's exit was known
}

// Hold starts a holder for spec and attaches to it. With no command the
// holder runs within this process, and ends with it.
func Hold(ctx context.Context, command []string, spec Spec) (*Held, error) {
	if len(spec.ExtraFiles) != 0 {
		if len(command) != 0 {
			return nil, fmt.Errorf("%w: extra files require an in-process holder", ErrNotStarted)
		}
		h, finish, err := HoldTemporary(ctx, spec)
		if err != nil {
			return nil, err
		}
		h.finish = finish
		return h, nil
	}
	ctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	ready := make(chan error, 1)
	if len(command) == 0 {
		go func() {
			_ = Serve(spec, func(err error) {
				if err != nil {
					err = fmt.Errorf("%w: %w", ErrNotStarted, err)
				}
				ready <- err
			})
		}()
	} else if err := spawnHolder(command, spec, ready); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotStarted, err)
	}
	select {
	case err := <-ready:
		if err != nil {
			return nil, err
		}
	case <-ctx.Done():
		return nil, fmt.Errorf("hold: the holder did not start: %w", ctx.Err())
	}
	return Attach(ctx, spec.Socket)
}

// HoldTemporary ties an in-process holder to ctx, including the interval
// before Attach succeeds. There is no later Node to take over this child.
// Call finish after ending the child to wait for the holder to stop.
func HoldTemporary(ctx context.Context, spec Spec) (*Held, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	ready := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = serve(spec, func(err error) { ready <- err }, ctx.Done())
	}()
	finish := func() { cancel(); <-done }
	err := <-ready
	if err == nil {
		var h *Held
		h, err = Attach(ctx, spec.Socket)
		if err == nil {
			return h, finish, nil
		}
	}
	finish()
	return nil, nil, err
}

// spawnHolder runs command as a holder of its own, apart from this
// process's group and console, and reports on ready once it serves.
func spawnHolder(command []string, spec Spec, ready chan<- error) error {
	b, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	cmd := exec.Command(command[0], command[1:]...)
	cmd.SysProcAttr = detached()
	if filepath.Base(command[0]) == "systemd-run" {
		cmd.Env = []string{}
		for _, key := range []string{"XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"} {
			if value, ok := os.LookupEnv(key); ok {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
		}
	}
	// The spec goes on stdin, not in arguments, since the environment may
	// hold keys.
	cmd.Stdin = strings.NewReader(string(b))
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("hold: start: %w", err)
	}
	go func() {
		// Wait closes stdout, so read the holder's report before reaping it.
		defer func() { _ = cmd.Wait() }()
		line, err := bufio.NewReader(io.LimitReader(out, 4<<10)).ReadString('\n')
		line = strings.TrimSpace(line)
		switch {
		case line == "ok":
			ready <- nil
		case strings.HasPrefix(line, "error: "):
			ready <- fmt.Errorf("%w: %s", ErrNotStarted, strings.TrimPrefix(line, "error: "))
		default:
			ready <- fmt.Errorf("hold: the holder stopped: %v", err)
		}
	}()
	return nil
}

// HeldInfo is a read-only snapshot of a holder's state obtained without
// attaching to or disrupting any active Node connection.
type HeldInfo struct {
	Version  int             `json:"v"`
	Pid      int             `json:"pid"`
	Attached bool            `json:"attached,omitempty"`
	Exited   bool            `json:"exited,omitempty"`
	Lost     bool            `json:"lost,omitempty"`
	Input    int             `json:"in,omitempty"`
	Tag      json.RawMessage `json:"tag,omitempty"`
	InputLog []byte          `json:"-"`
}

// Inspect reads a holder's tag and attachment state via its companion read-only
// inspectSocket without disrupting any attached Node. Returns ErrNotHeld if no
// holder serves socket.
func Inspect(ctx context.Context, socket, inspectSock string) (*HeldInfo, error) {
	if _, err := os.Stat(socket); errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotHeld
	}
	if inspectSock == "" {
		return nil, errors.New("hold: holder does not support read-only inspect")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*sendTimeout)
	defer cancel()
	return reachInspect(ctx, inspectSock, func(c net.Conn) (*HeldInfo, error) {
		by := time.Now().Add(sendTimeout)
		if d, ok := ctx.Deadline(); ok && d.Before(by) {
			by = d
		}
		_ = c.SetReadDeadline(by)
		kind, b, err := readFrame(c)
		if err != nil {
			return nil, fmt.Errorf("hold: %w", err)
		}
		var info HeldInfo
		if kind != frameHello || json.Unmarshal(b, &info) != nil {
			return nil, errors.New("hold: bad inspect greeting")
		}
		if info.Version != holdVersion {
			return nil, fmt.Errorf("hold: holder speaks version %d, not %d", info.Version, holdVersion)
		}
		for len(info.InputLog) < info.Input {
			kind, b, err := readFrame(c)
			if err != nil || kind != frameInput || len(info.InputLog)+len(b) > info.Input {
				return nil, errors.New("hold: bad inspect input log")
			}
			info.InputLog = append(info.InputLog, b...)
		}
		return &info, nil
	})
}

// Attach serves as the Node of the holder on socket, which then lets go
// of any Node before.
func Attach(ctx context.Context, socket string) (*Held, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*sendTimeout)
	defer cancel()
	return reach(ctx, socket, func(c net.Conn, holder identity) (*Held, error) {
		by := time.Now().Add(sendTimeout)
		if d, ok := ctx.Deadline(); ok && d.Before(by) {
			by = d
		}
		h, err := greet(c, by)
		if err != nil {
			return nil, err
		}
		h.holder = holder
		return h, nil
	}, (*Held).Release)
}

func greet(c net.Conn, by time.Time) (*Held, error) {
	_ = c.SetReadDeadline(by)
	kind, b, err := readFrame(c)
	if err != nil {
		return nil, fmt.Errorf("hold: %w", err)
	}
	var hi hello
	if kind != frameHello || json.Unmarshal(b, &hi) != nil {
		return nil, errors.New("hold: no greeting")
	}
	if hi.Version != holdVersion {
		return nil, fmt.Errorf("hold: holder speaks version %d, not %d", hi.Version, holdVersion)
	}
	h := &Held{conn: c, Pid: hi.Pid, Tag: hi.Tag, Lost: hi.Lost, Replay: -1, parts: hi.Parts, done: make(chan struct{})}
	h.agent = identify(hi.Pid)
	if hi.Output != nil {
		h.Replay = *hi.Output
	}
	for len(h.Input) < hi.Input {
		kind, b, err := readFrame(c)
		if err != nil || kind != frameInput || len(h.Input)+len(b) > hi.Input {
			return nil, errors.New("hold: bad input log")
		}
		h.Input = append(h.Input, b...)
	}
	_ = c.SetReadDeadline(time.Time{})
	h.out = newOutBuffer()
	go h.read(h.out)
	return h, nil
}

// read passes output on until the agent's exit, or the holder's.
func (h *Held) read(w *outBuffer) {
	defer close(h.done)
	for {
		kind, b, err := readFrame(h.conn)
		if err != nil {
			h.err = fmt.Errorf("hold: lost the holder: %w", err)
			w.CloseWithError(io.EOF)
			return
		}
		switch kind {
		case frameOutput:
			if _, err := w.Write(b); errors.Is(err, errBehind) {
				h.err = err
				w.CloseWithError(io.EOF)
				letGo(h.conn)
				return
			} else if err != nil {
				// Nobody reads any more: the Node let go.
				return
			}
		case frameExit:
			_ = json.Unmarshal(b, &h.exit)
			w.CloseWithError(io.EOF)
			return
		}
	}
}

// Output is the agent's output since the mark, then as it comes; it ends
// when the agent's does.
func (h *Held) Output() io.Reader { return h.out }

// Done is closed once the agent's exit is known, or the holder has gone.
func (h *Held) Done() <-chan struct{} { return h.done }

// Exit is how the agent ended, once Done is closed; an error says the
// holder went without saying.
func (h *Held) Exit() (Exit, error) { return h.exit, h.err }

// Write passes b to the agent's input.
func (h *Held) Write(b []byte) error { return h.frame(frameWrite, b) }

// Mark starts the holder's logs again: what follows is what a Node
// attaching later catches up on.
func (h *Held) Mark() error { return h.frame(frameMark, nil) }

// Pin has the holder keep data, output the agent wrote, under key until
// Unpin: should the log outgrow its bound, it starts again from what is
// pinned. Data too large for one frame is not kept.
func (h *Held) Pin(key string, data []byte) error {
	if len(key)+1+len(data) > maxChunk {
		return nil
	}
	return h.frame(framePin, append(append([]byte(key), 0), data...))
}

// Unpin lets the holder forget what it keeps under key.
func (h *Held) Unpin(key string) error { return h.frame(frameUnpin, []byte(key)) }

// SetTag leaves b with the holder, for a Node attaching later.
func (h *Held) SetTag(b []byte) error { return h.frame(frameTag, b) }

// CloseInput closes the agent's input.
func (h *Held) CloseInput() { _ = h.frame(frameClose, nil) }

// Terminate asks the agent's tree to stop; Kill stops it.
func (h *Held) Terminate() { _ = h.frame(frameTerm, nil) }
func (h *Held) Kill()      { _ = h.frame(frameKill, nil) }

// Forget lets the holder go once the agent has ended, and waits, a while
// at most, for it to hang up, which it does once no Node can attach.
func (h *Held) Forget() {
	within(2*sendTimeout, func() {
		_ = h.frame(frameQuit, nil)
		select {
		case <-h.done:
			// Nothing else reads the connection now.
			_ = h.conn.SetReadDeadline(time.Now().Add(sendTimeout))
			_, _ = io.Copy(io.Discard, h.conn)
		default:
		}
	})
	h.Release()
}

// Release lets go of the holder. Only a temporary child ends with it.
func (h *Held) Release() {
	letGo(h.conn)
	_ = h.out.Close()
	if h.finish != nil {
		h.finish()
	}
}

// WriteContext sends browser input within the caller's deadline.
func (h *Held) WriteContext(ctx context.Context, b []byte) error {
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline := time.Now().Add(sendTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := h.conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	canceled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = h.conn.SetWriteDeadline(time.Now()); close(canceled) })
	defer func() {
		if !stop() {
			<-canceled
		}
	}()
	write := writeInput
	if !h.parts {
		write = func(w io.Writer, b []byte) error { return writeChunks(w, frameWrite, b) }
	}
	err := write(h.conn, b)
	if err != nil {
		letGo(h.conn)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (h *Held) frame(kind byte, b []byte) error {
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	_ = h.conn.SetWriteDeadline(time.Now().Add(sendTimeout))
	return writeChunks(h.conn, kind, b)
}
