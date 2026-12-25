package pi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/app/internal/hidden"
)

const (
	// maxRecord bounds one record pi writes, as a message with pictures.
	maxRecord = 64 << 20
	// maxEvents bounds the records read ahead of the turn taking them;
	// pi waits while they are full.
	maxEvents = 256
	// maxStderr bounds what pi said on stderr that a failure quotes.
	maxStderr = 4 << 10
	// stopWait is how long pi has to end once its stdin closes.
	stopWait = 10 * time.Second
)

// process is one pi in RPC mode: commands go to its stdin, responses and
// events come from its stdout, one JSON object a line.
type process struct {
	h      *agentprocess.Held
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stderr *tail
	// events are the records other than responses, in order.
	events chan record
	// done is closed once stdout ends; err then says why.
	done chan struct{}
	err  error

	wmu sync.Mutex
	mu  sync.Mutex
	// waiting are the commands sent and not answered, by id.
	waiting map[string]chan record
	next    int
}

// record is a line pi writes: a response to a command, an event, or a
// request of an extension's.
type record struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	Command string          `json:"command"`
	Success bool            `json:"success"`
	Error   string          `json:"error"`
	Data    json.RawMessage `json:"data"`
	raw     []byte
}

// start runs pi in RPC mode in dir with args, its environment extended
// by env.
func (a *Agent) start(dir string, args, env []string) (*process, error) {
	cmd := hidden.Command(a.Command, append([]string{"--mode", "rpc"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	p := &process{cmd: cmd, stdin: stdin, stderr: &tail{}, events: make(chan record, maxEvents), done: make(chan struct{}), waiting: map[string]chan record{}}
	cmd.Stderr = p.stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("pi: %w", err)
	}
	go p.read(stdout)
	return p, nil
}

// read takes stdout's records until it ends. Records split only on LF,
// as JSON strings may hold other line separators.
func (p *process) read(stdout io.Reader) {
	r := bufio.NewReaderSize(stdout, 64<<10)
	var err error
	for {
		var line []byte
		line, err = readRecord(r)
		if err != nil {
			break
		}
		if line == nil {
			continue
		}
		var rec record
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		rec.raw = line
		if rec.Type == "response" {
			p.mu.Lock()
			w := p.waiting[rec.ID]
			delete(p.waiting, rec.ID)
			p.mu.Unlock()
			if w != nil {
				w <- rec
			} else if rec.Command == "compact" || rec.Command == "prompt" && handledPrompt(rec) {
				p.events <- rec
			}
			continue
		}
		p.events <- rec
	}
	if p.h != nil {
		<-p.h.Done()
		exit, heldErr := p.h.Exit()
		if heldErr != nil {
			err = heldErr
		} else if exit.Status != "" || exit.Stderr != "" {
			err = fmt.Errorf("pi: %s %s", exit.Status, exit.Stderr)
		}
	}

	if errors.Is(err, io.EOF) {
		err = errors.New("pi ended")
	}
	if said := p.stderr.String(); said != "" {
		err = fmt.Errorf("%w: %s", err, said)
	}
	p.err = errors.Join(app.ErrTransient, err)
	close(p.done)
}

// readRecord reads one LF-terminated line, nil for one past maxRecord.
func readRecord(r *bufio.Reader) ([]byte, error) {
	var line []byte
	n := 0
	for {
		chunk, err := r.ReadSlice('\n')
		n += len(chunk)
		if n <= maxRecord {
			line = append(line, chunk...)
		}
		switch {
		case err == nil && n > maxRecord:
			return nil, nil
		case err == nil:
			return bytes.TrimSuffix(line[:len(line)-1], []byte("\r")), nil
		case !errors.Is(err, bufio.ErrBufferFull):
			return nil, err
		}
	}
}

// send writes one record to pi.
func (p *process) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	p.wmu.Lock()
	defer p.wmu.Unlock()
	if p.h != nil {
		return p.h.Write(append(b, '\n'))
	}
	_, err = p.stdin.Write(append(b, '\n'))
	return err
}

// call sends command typ with fields and returns its response's data.
func (p *process) call(ctx context.Context, typ string, fields map[string]any) (json.RawMessage, error) {
	p.mu.Lock()
	p.next++
	id := "v" + strconv.Itoa(p.next)
	w := make(chan record, 1)
	p.waiting[id] = w
	p.mu.Unlock()
	cmd := map[string]any{"id": id, "type": typ}
	for k, v := range fields {
		cmd[k] = v
	}
	if err := p.send(cmd); err != nil {
		return nil, p.failed(err)
	}
	select {
	case r := <-w:
		if !r.Success {
			return nil, fmt.Errorf("pi: %s: %s", typ, r.Error)
		}
		return r.Data, nil
	case <-p.done:
		return nil, p.err
	case <-ctx.Done():
		p.mu.Lock()
		delete(p.waiting, id)
		p.mu.Unlock()
		return nil, ctx.Err()
	}
}

// failed prefers why pi ended to a write's failure.
func (p *process) failed(err error) error {
	select {
	case <-p.done:
		return p.err
	case <-time.After(time.Second):
		return err
	}
}

// stop closes pi's stdin, which asks it to finish what it does and end,
// and kills it if it has not within stopWait. Records left are dropped.
func (p *process) stop() {
	if p.h != nil {
		p.h.CloseInput()
	} else {
		_ = p.stdin.Close()
	}
	go func() {
		for {
			select {
			case <-p.events:
			case <-p.done:
				return
			}
		}
	}()
	select {
	case <-p.done:
	case <-time.After(stopWait):
		if p.h != nil {
			p.h.Kill()
		} else {
			_ = p.cmd.Process.Kill()
		}
		<-p.done
	}
	if p.h != nil {
		p.h.Forget()
	} else {
		_ = p.cmd.Wait()
	}
}

// tail keeps the end of what pi writes to stderr.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if len(t.buf) > maxStderr {
		t.buf = t.buf[len(t.buf)-maxStderr:]
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}

// probeArgs run a pi that only says what it offers and how it signs in:
// without extensions, whose MCP servers can hold its start for a minute.
var probeArgs = []string{"--no-session", "--offline", "--no-extensions"}

// askArgs run a pi that also lists its extensions' commands and models.
var askArgs = []string{"--no-session", "--offline"}

// oneShot runs a pi without a session in dir, started with args, for what
// f asks of it.
func (a *Agent) oneShot(ctx context.Context, dir string, args []string, f func(*process) error) error {
	p, err := a.start(dir, args, nil)
	if err != nil {
		return err
	}
	defer p.stop()
	go func() {
		for {
			select {
			case r := <-p.events:
				// No dialog of an extension's waits on this process.
				if r.Type == "extension_ui_request" {
					var q uiRequest
					if json.Unmarshal(r.raw, &q) == nil && q.dialog() {
						_ = p.send(map[string]any{"type": "extension_ui_response", "id": q.ID, "cancelled": true})
					}
				}
			case <-p.done:
				return
			}
		}
	}()
	return f(p)
}

// handledPrompt identifies prompts that finish without an agent run.
func handledPrompt(r record) bool {
	var data struct {
		Disposition string `json:"disposition"`
	}
	_ = json.Unmarshal(r.Data, &data)
	return !r.Success || data.Disposition == "handled"
}
