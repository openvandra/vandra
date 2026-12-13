package codex

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/Bowl42/vandra/internal/app/internal/hidden"
	"github.com/Bowl42/vandra/internal/app/internal/tail"
)

// Engine threads are ephemeral and need raw events and per-thread tool
// settings. Their process must end with the Node, unlike daemon turns;
// keeping it separate leaves the user's sessions' connection and routing alone.
type engineProcess struct {
	*rpc
	models []nativeModel
}

// engineProcess starts the app-server owned by one Exit run.
func (a *Agent) engineProcess(ctx context.Context) (*engineProcess, error) {
	r, err := a.startEngine(ctx)
	if err != nil {
		return nil, err
	}
	p := &engineProcess{rpc: r}
	p.models, err = a.listModels(ctx, p.rpc)
	if err != nil {
		p.close()
		return nil, err
	}
	a.mu.Lock()
	closing := a.closing
	a.mu.Unlock()
	if closing {
		p.close()
		return nil, errors.New("codex: agent closing")
	}
	return p, nil
}

// stdioWire owns the pipes and child so closing RPC also kills and reaps it.
type stdioWire struct {
	cmd     *exec.Cmd
	in      *os.File
	out     *os.File
	lines   *bufio.Scanner
	stderr  *tail.Buffer
	done    chan struct{}
	once    sync.Once
	cleanup func()
}

func (a *Agent) startServerProcess() (*stdioWire, error) {
	return a.startStdioServer(nil, a.env(), os.TempDir(), nil)
}

// startEngineProcess keeps the Exit's native sign-in and confines writable state
// to Vandra's own directories. Bridged model requests include the authentication
// home's global AGENTS.md (or AGENTS.override.md). Codex rereads it on every
// request; no documented app-server control suppresses it while retaining auth.
//
// Codex backfills an empty state DB from every rollout in the home before it
// answers initialize, which on a long history outlasts a probe; EngineState
// keeps that DB, and the logs DB Codex always writes beside it, for every
// engine process of the plugin, so the backfill runs once. The rest is per
// process and removed when it ends.
func (a *Agent) startEngineProcess() (*stdioWire, error) {
	if a.EngineState == "" {
		return nil, errors.New("codex: no engine state directory")
	}
	if err := os.MkdirAll(a.EngineState, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(a.EngineState, "vandra-codex-engine-")
	if err != nil {
		return nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	instructions := filepath.Join(dir, "instructions.md")
	if err := os.WriteFile(instructions, []byte("Follow the caller's instructions and use only the supplied tools.\n"), 0o600); err != nil {
		cleanup()
		return nil, err
	}
	compact := filepath.Join(dir, "compact.md")
	if err := os.WriteFile(compact, []byte("Summarize the conversation so it can be continued, preserving the caller's instructions and relevant tool results.\n"), 0o600); err != nil {
		cleanup()
		return nil, err
	}
	args := []string{"-c", "project_doc_max_bytes=0",
		"-c", "project_root_markers=[]", "-c", "skills.include_instructions=false",
		"-c", "features.plugins=false", "-c", "features.apps=false", "-c", "features.hooks=false",
		"-c", "developer_instructions=\"\"", "-c", "notify=[]",
		"-c", "compact_prompt=\"\"", "-c", "experimental_compact_prompt_file=" + strconv.Quote(compact),
		"-c", "model_instructions_file=" + strconv.Quote(instructions),
		"-c", "log_dir=" + strconv.Quote(dir), "-c", "sqlite_home=" + strconv.Quote(a.EngineState),
		"-c", "history.persistence=\"none\"", "-c", "analytics.enabled=false",
		"-c", "otel.exporter=\"none\"", "-c", "otel.trace_exporter=\"none\"", "-c", "otel.metrics_exporter=\"none\""}
	w, err := a.startStdioServer(args, append(a.env(), "TMPDIR="+dir, "TEMP="+dir, "TMP="+dir, "XDG_CACHE_HOME="+dir), dir, cleanup)
	if err != nil {
		cleanup()
	}
	return w, err
}

func (a *Agent) startStdioServer(args, env []string, dir string, cleanup func()) (*stdioWire, error) {
	childStdin, parentIn, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	parentOut, childOut, err := os.Pipe()
	if err != nil {
		_ = parentIn.Close()
		_ = childStdin.Close()
		return nil, err
	}
	cmd := hidden.Command(a.Command, append([]string{"app-server"}, args...)...)
	cmd.Env, cmd.Dir = env, dir
	cmd.Stdin, cmd.Stdout = childStdin, childOut
	var stderr *tail.Buffer
	if cleanup == nil {
		stderr = tail.New(maxDaemonOutput)
		cmd.Stderr = stderr
	}
	err = cmd.Start()
	_ = childStdin.Close()
	_ = childOut.Close()
	if err != nil {
		_ = parentIn.Close()
		_ = parentOut.Close()
		return nil, err
	}
	w := &stdioWire{cmd: cmd, in: parentIn, out: parentOut, stderr: stderr, done: make(chan struct{}), cleanup: cleanup}
	w.lines = bufio.NewScanner(parentOut)
	w.lines.Buffer(nil, maxFrame+2)
	go func() {
		_ = cmd.Wait()
		if w.cleanup != nil {
			w.cleanup()
		}
		close(w.done)
	}()
	return w, nil
}

func (w *stdioWire) read(context.Context) ([]byte, error) {
	if w.lines.Scan() {
		if b := w.lines.Bytes(); len(b) <= maxFrame {
			return b, nil
		}
	}
	err := w.lines.Err()
	if err == nil {
		err = errors.New("app-server stdout ended or exceeded the frame limit")
	}
	_ = w.close()
	if w.stderr == nil {
		return nil, err
	}
	return nil, fmt.Errorf("%w: %s", err, truncate(w.stderr.LastLine(), 4096))
}

func (w *stdioWire) write(ctx context.Context, msg []byte) error {
	if len(msg) > maxFrame {
		return errors.New("codex: app-server frame exceeds limit")
	}
	// Windows' anonymous pipes take no deadline; ctx ending closes the
	// process, which ends the write, on every system.
	if deadline, ok := ctx.Deadline(); ok {
		if err := w.in.SetWriteDeadline(deadline); err != nil && !errors.Is(err, os.ErrNoDeadline) {
			return err
		}
	}
	stop := context.AfterFunc(ctx, func() { _ = w.close() })
	defer stop()
	_, err := w.in.Write(append(msg, '\n'))
	return err
}

func (w *stdioWire) close() error {
	w.once.Do(func() {
		_ = w.cmd.Process.Kill()
		_ = w.in.Close()
		_ = w.out.Close()
		<-w.done
	})
	return nil
}
