package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/agentprocess"
	"github.com/Bowl42/vandra/internal/apppb"
)

// TerminalAgent declares the installed executable that provides its native TUI.
type TerminalAgent interface{ TerminalProgram() string }

func terminalAvailable(t TerminalAgent) bool {
	return (runtime.GOOS == "linux" || runtime.GOOS == "darwin") && t != nil && filepath.IsAbs(t.TerminalProgram())
}

func (a *App) openAgentTerminal(ctx context.Context, id string, ch state.Channel) error {
	lease, err := a.gens.acquire(ctx, id)
	if err != nil {
		return err
	}
	defer lease.release()
	t, _ := as[TerminalAgent](lease.Agent)
	if !terminalAvailable(t) || a.TerminalHolds == "" || a.Scratch == "" {
		return &state.Rejection{Code: "unavailable", Message: "this agent has no native terminal"}
	}
	if _, busy := a.terminalViewers.LoadOrStore(id, true); busy {
		return &state.Rejection{Code: "busy", Message: "another device is using this terminal"}
	}
	defer a.terminalViewers.Delete(id)
	if a.gens.unreported(lease.generation) {
		return &state.Rejection{Code: "unavailable", Message: "the agent has not reported its account yet"}
	}
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		off, err := ownOff(tx, id)
		if err != nil {
			return err
		}
		if off {
			return invalid("the agent's own configuration is disabled")
		}
		return mayUse(tx, id, apppb.AgentUse_AGENT_USE_PERSON)
	}); err != nil {
		return err
	}
	if err := os.MkdirAll(a.TerminalHolds, 0o700); err != nil {
		return err
	}
	socket := filepath.Join(a.TerminalHolds, "terminal-"+id+".sock")
	program := t.TerminalProgram()
	tag, _ := json.Marshal(append([]string{program}, lease.searchPath...))
	h, err := agentprocess.Attach(ctx, socket)
	if err == nil && !bytes.Equal(h.Tag, tag) {
		h.Kill()
		h.Forget()
		err = agentprocess.ErrNotHeld
	}
	if errors.Is(err, agentprocess.ErrNotHeld) {
		dir := filepath.Join(a.Scratch, "terminals", id)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		env := os.Environ()
		if len(lease.searchPath) > 0 {
			path := strings.Join(lease.searchPath, string(os.PathListSeparator))
			if old := os.Getenv("PATH"); old != "" {
				path += string(os.PathListSeparator) + old
			}
			env = append(env, "PATH="+path)
		}
		h, err = agentprocess.Hold(ctx, a.Holder, agentprocess.Spec{Terminal: true, Tag: tag, Socket: socket, Name: program, Dir: dir, Env: append(env, "TERM=xterm-256color", "COLORTERM=truecolor")})
	}
	if err != nil {
		return err
	}
	defer h.Release()
	return followTerminal(ctx, h, ch)
}

func followTerminal(ctx context.Context, h *agentprocess.Held, ch state.Channel) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	input := make(chan error, 1)
	go func() {
		input <- receiveTerminal(ctx, ch, func(in *apppb.TerminalInput) error {
			switch act := in.Action.(type) {
			case *apppb.TerminalInput_Data:
				return h.WriteContext(ctx, act.Data)
			case *apppb.TerminalInput_Size:
				return h.Resize(int(act.Size.Cols), int(act.Size.Rows))
			case *apppb.TerminalInput_Stop:
				h.Kill()
			}
			return nil
		})
	}()
	output := make(chan error, 1)
	go func() {
		buf := make([]byte, 16<<10)
		for {
			n, err := h.Output().Read(buf)
			if n > 0 {
				if sendErr := sendScreen(ctx, ch, &apppb.TerminalScreen{Data: buf[:n], Running: true}); sendErr != nil {
					output <- sendErr
					return
				}
			}
			if err != nil {
				output <- err
				return
			}
		}
	}()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case err := <-input:
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	case err := <-output:
		if !errors.Is(err, io.EOF) {
			return err
		}
		<-h.Done()
		exit, err := h.Exit()
		if err != nil {
			return err
		}
		h.Forget()
		if exit.Status != "" {
			return errors.New(exit.Status)
		}
		return sendScreen(ctx, ch, &apppb.TerminalScreen{})
	}
}

// stopTerminals retires even detached PTYs on an explicit Node shutdown.
// A service restart leaves their holders available for reattachment.
func (a *App) stopTerminals() {
	if a.TerminalHolds == "" {
		return
	}
	entries, _ := os.ReadDir(a.TerminalHolds)
	for _, entry := range entries {
		name := entry.Name()
		id, found := strings.CutPrefix(name, "terminal-")
		if !found || !strings.HasSuffix(id, ".sock") || checkAgentID(strings.TrimSuffix(id, ".sock")) != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		h, err := agentprocess.Attach(ctx, filepath.Join(a.TerminalHolds, name))
		cancel()
		if err == nil {
			h.Kill()
			h.Forget()
		}
	}
}
