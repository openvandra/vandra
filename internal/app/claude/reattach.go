package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
)

// Reattach follows the turn an earlier Node left Claude Code running for s,
// from the turn's first frame, which its holder kept.
func (a *Agent) Reattach(ctx context.Context, s app.SessionRef, out app.Output) error {
	socket, err := a.socket(s.ID)
	if err != nil {
		return err
	}
	// Only the execution the turn was acknowledged with is the turn's; a
	// process at rest or in another execution is left alone.
	if err := held(socket, s); err != nil {
		return err
	}
	a.mu.Lock()
	cur := a.procs[s.ID]
	if a.closing || cur != nil && (cur.busy || cur.proc == nil || cur.proc.alive()) {
		a.mu.Unlock()
		return app.ErrNoTurn
	}
	// One this Node lost touch with is followed afresh.
	delete(a.procs, s.ID)
	if a.procs == nil {
		a.procs = map[string]*session{}
	}
	// Started by an earlier Node: once the turn ends, it carries what the
	// turn left running until the retire loop finds that done.
	slot := &session{busy: true, retire: true}
	a.procs[s.ID] = slot
	a.mu.Unlock()
	defer a.release(s)

	h, err := a.attach(ctx, socket)
	if err != nil {
		defer a.drop(s.ID, slot)
		if errors.Is(err, agentprocess.ErrNotHeld) {
			return app.ErrNoTurn
		}
		// With its slot still held, so that nothing else has connected.
		a.markStray(s.ID, socket)
		return err
	}
	p := adopt(h)
	sent := sentBefore(h.Input)
	if s.Receipt != "" {
		if p.resting || p.woken {
			// At rest, or in a turn of its own: not the execution
			// acknowledged, and answering for none.
			_ = a.forget(s)
			h.Release()
			a.drop(s.ID, slot)
			return app.ErrReceiptMismatch
		}
		// In the turn it was given: it answers for it before anything else.
		if sent.inputID != "" || h.Lost {
			if err := vouch(s, out); err != nil {
				h.Release()
				a.drop(s.ID, slot)
				return err
			}
		}
	}
	frames, commands, _, stop := p.listen()
	defer stop()
	// Node tools it calls as the logs replay wait for followAgain to
	// serve them.
	go p.read(h.Output())
	// With the logs lost, the turn is followed from here on.
	if sent.inputID == "" && !h.Lost && !p.woken {
		// Stopped between starting the turn and giving the prompt.
		_ = a.forget(s)
		p.kill()
		a.drop(s.ID, slot)
		return app.ErrNoTurn
	}
	a.mu.Lock()
	slot.proc = p
	a.mu.Unlock()
	a.watchWoken(s, p)
	return a.followAgain(ctx, s, out, p, frames, commands, sent)
}

// followAgain follows the turn an earlier Node left p running, from its
// first frame, which the holder kept, with what that Node sent of it: the
// requests it answered stay answered, a stop it asked for stands, and the
// frames before are not the turn's to check against how it started.
func (a *Agent) followAgain(ctx context.Context, s app.SessionRef, out app.Output, p *process, frames <-chan frame, commands []*apppb.Command, sent sent) error {
	stopServing := p.serve(ctx, out, sent.answered)
	defer stopServing()
	if commands != nil {
		if err := out.Commands(commands); err != nil {
			return err
		}
	}
	p.accountReported = true
	t := newTurn(ctx, p, out, p.mode, s.Native)
	t.caughtUp, t.answered = true, sent.answered
	if !p.woken {
		t.inputID = sent.inputID
	}
	t.stopped.Store(sent.stop)
	err := a.follow(t, s, frames)
	a.ended(ctx, s, err)
	p.rest(err)
	return err
}

// drop forgets slot, if it is still session id's.
func (a *Agent) drop(id string, slot *session) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.procs[id] == slot {
		delete(a.procs, id)
	}
}

// sent is what the earlier Node gave Claude Code in the turn.
type sent struct {
	// The first user frame is the turn's prompt. Later ones steer it.
	inputID string
	// answered holds the requests answered, and stop says an answer asked
	// to stop the turn.
	answered map[string]bool
	stop     bool
}

func sentBefore(input []byte) sent {
	s := sent{answered: map[string]bool{}}
	r := bufio.NewScanner(bytes.NewReader(input))
	r.Buffer(nil, maxFrame)
	for r.Scan() {
		var f struct {
			Type     string `json:"type"`
			UUID     string `json:"uuid"`
			Response struct {
				RequestID string `json:"request_id"`
				Response  struct {
					Interrupt bool `json:"interrupt"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(r.Bytes(), &f) != nil {
			continue
		}
		switch f.Type {
		case "user":
			if s.inputID == "" {
				s.inputID = f.UUID
			}
		case "control_response":
			s.answered[f.Response.RequestID] = true
			s.stop = s.stop || f.Response.Response.Interrupt
		}
	}
	return s
}
