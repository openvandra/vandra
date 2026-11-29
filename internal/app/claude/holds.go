package claude

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/agentprocess"
)

const (
	// leftoverTimeout bounds ending a process an earlier Node left: long
	// enough for a holder slow to greet to be tried again.
	leftoverTimeout = 30 * time.Second
	// forceAfter is how long a holder has to end its agent once told to,
	// before the Node ends it itself.
	forceAfter = 3 * time.Second
)

// holds is the directory of the sockets Claude Code's holders serve on,
// made on first use.
func (a *Agent) holds() (string, error) {
	a.holdsOnce.Do(func() {
		dir := a.Holds
		if dir == "" {
			// Holders then serve only this process's own life.
			dir, a.holdsErr = os.MkdirTemp("", "vandra-holds-")
		} else {
			a.holdsErr = os.MkdirAll(dir, 0o700)
		}
		a.holdsDir = dir
	})
	return a.holdsDir, a.holdsErr
}

// socket is where the holder of session id's Claude Code serves: one name
// per session, so that the next Node finds it.
func (a *Agent) socket(id string) (string, error) {
	dir, err := a.holds()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(dir, hex.EncodeToString(sum[:8])), nil
}

// errTurnRunning refuses a turn of a session whose Claude Code is still in
// a turn an earlier Node left running, which is followed and shown.
var errTurnRunning = errors.New("claude: a turn of this conversation started before the Node restarted is still running; send the message again when it finishes")

// endLeftover ends the Claude Code an earlier Node left on socket, which
// no turn follows: a new one takes its place.
func endLeftover(ctx context.Context, socket string) error {
	ctx, cancel := context.WithTimeout(ctx, leftoverTimeout)
	defer cancel()
	for {
		h, err := agentprocess.Attach(ctx, socket)
		if errors.Is(err, agentprocess.ErrNotHeld) {
			return nil
		}
		if err == nil {
			endHeld(ctx, h)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("claude: ending the process an earlier Node left: %w", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// endHeld ends the Claude Code h holds through its holder, or, should the
// holder not see to it, by its process id; then lets the holder go.
func endHeld(ctx context.Context, h *agentprocess.Held) {
	p := adopt(h)
	go p.read(h.Output())
	h.CloseInput()
	h.Terminate()
	select {
	case <-p.done:
	case <-time.After(termGrace):
		h.Kill()
	}
	select {
	case <-p.done:
	case <-time.After(forceAfter):
		agentprocess.KillAgent(h.Pid)
		select {
		case <-p.done:
		case <-time.After(forceAfter):
		case <-ctx.Done():
		}
	}
	h.Forget()
}

// takeLeftover takes on the Claude Code an earlier Node left for s,
// whatever it was started with, so that any work it carries goes on until
// the retire loop finds it done; acquire then keeps it for the turn or
// refuses one it cannot run. One left in a turn, which the Node did not
// follow again, as when following it failed, is followed as a turn begun
// on its own, and midTurn says so: the turn asking for it is refused. Only
// one that is no session's is ended. Its output is read once the caller
// starts p.read, having arranged to be told of a turn in it. It returns nil
// when there was none.
func (a *Agent) takeLeftover(ctx context.Context, socket string, s app.SessionRef) (p *process, midTurn bool, err error) {
	c, cancel := context.WithTimeout(ctx, adoptTimeout)
	h, err := agentprocess.Attach(c, socket)
	cancel()
	if errors.Is(err, agentprocess.ErrNotHeld) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var k kept
	if json.Unmarshal(h.Tag, &k) != nil || k.Session != s.ID {
		endHeld(ctx, h)
		return nil, false, endLeftover(ctx, socket)
	}
	p = adopt(h)
	p.accountReported = true
	if !k.Resting {
		// Followed again as Reattach would, with what was sent of it.
		sent := sentBefore(h.Input)
		p.recovered = &sent
	}
	return p, !k.Resting, nil
}
