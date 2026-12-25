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

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// leftoverTimeout bounds ending a process an earlier Node left through its
// holder: long enough for a holder slow to greet to be tried again. A
// variable for tests.
var leftoverTimeout = 30 * time.Second

// takeTimeout bounds taking on, for a turn, what an earlier Node left.
const takeTimeout = 10 * time.Second

// forceAfter is how long a holder has to end its agent once told to,
// before the Node ends it itself.
const forceAfter = 3 * time.Second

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
// no turn follows: a new one takes its place. A holder that has not let go
// by leftoverTimeout is ended itself, as is one an earlier try never came
// back from, at once: asking it again would only cost another try.
func endLeftover(ctx context.Context, socket string) error {
	within, cancel := context.WithTimeout(ctx, leftoverTimeout)
	defer cancel()
	for !stuckOn(socket) && within.Err() == nil {
		h, err := agentprocess.Attach(within, socket)
		if errors.Is(err, agentprocess.ErrNotHeld) {
			return nil
		}
		if err == nil {
			endHeld(h)
		}
		select {
		case <-within.Done():
		case <-time.After(20 * time.Millisecond):
		}
	}
	err := ctx.Err()
	if err == nil {
		err = agentprocess.ForceSocket(ctx, socket)
	}
	if err != nil {
		return fmt.Errorf("claude: ending the process an earlier Node left: %w", err)
	}
	return nil
}

// endHeld ends the Claude Code h holds, as kill does.
func endHeld(h *agentprocess.Held) {
	p := adopt(h)
	go p.read(h.Output())
	p.kill()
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
	c, cancel := context.WithTimeout(ctx, takeTimeout)
	h, err := a.attach(c, socket)
	cancel()
	if errors.Is(err, agentprocess.ErrNotHeld) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var k kept
	if json.Unmarshal(h.Tag, &k) != nil || k.Session != s.ID {
		endHeld(h)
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
