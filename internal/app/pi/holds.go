package pi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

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

// holds is the directory of the sockets pi's holders serve on,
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

// socket is where the holder of session id's pi serves: one name
// per session, so that the next Node finds it.
func (a *Agent) socket(id string) (string, error) {
	dir, err := a.holds()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(dir, hex.EncodeToString(sum[:8])), nil
}

// endLeftover ends the pi an earlier Node left on socket, which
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
			return fmt.Errorf("pi: ending the process an earlier Node left: %w", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// endHeld ends the pi h holds through its holder, or, should the
// holder not see to it, by its process id; then lets the holder go.
func endHeld(ctx context.Context, h *agentprocess.Held) {
	go func() { _, _ = io.Copy(io.Discard, h.Output()) }()
	h.CloseInput()
	h.Terminate()
	select {
	case <-h.Done():
	case <-time.After(forceAfter):
		h.Kill()
		select {
		case <-h.Done():
		case <-time.After(forceAfter):
			agentprocess.KillAgent(h.Pid)
		case <-ctx.Done():
		}
	}
	h.Forget()
}
