package node

import (
	"errors"
	"sync"
	"time"

	"github.com/openvandra/keywire/go/nodekit"
	"github.com/openvandra/vandra/internal/app"
)

// pairingAppears bounds how long an answer to a code waits for its
// pairing: the code shows on both ends as the handshake ends, a moment
// before the Node lists the pairing, so one typed at once may come first.
const pairingAppears = 2 * time.Second

// pairings wraps nodekit.Pairings to publish the devices waiting to pair as
// app.PairingInfo and to answer them.
type pairings struct {
	nk       nodekit.Pairings
	onChange func()
	// wait is how long an answer waits for its pairing; none, it answers
	// only one already listed.
	wait time.Duration

	mu      sync.Mutex
	changes chan struct{}
}

func (p *pairings) init() { p.nk.Changed = p.changed }

func (p *pairings) list() []app.PairingInfo {
	waiting := p.nk.List()
	list := make([]app.PairingInfo, len(waiting))
	for i, w := range waiting {
		list[i] = app.PairingInfo{
			ID: w.ID, Key: w.Key.String(), Code: w.Code, Kind: w.Kind, Name: w.Name,
			OS:        decodePairData(w.Data).OS,
			StartedMs: w.Started.UnixMilli(), ExpiresMs: w.Expires.UnixMilli(),
		}
	}
	return list
}

func (p *pairings) answer(id string, allow bool) bool { return p.nk.Answer(id, allow) }

func (p *pairings) answerCode(code string, allow bool) error {
	if !validPairingCode(code) {
		return errors.New("pairing code must be exactly 6 ASCII digits")
	}
	deadline := time.Now().Add(p.wait)
	for {
		// Taken before trying, so that a pairing listed between the two is
		// not missed.
		changed := p.nextChange()
		err := p.nk.AnswerCode(code, allow)
		left := time.Until(deadline)
		if !errors.Is(err, nodekit.ErrNoPairing) || left <= 0 {
			return err
		}
		select {
		case <-changed:
		case <-time.After(left):
		}
	}
}

// nextChange is closed when the pairings waiting next change.
func (p *pairings) nextChange() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.changes == nil {
		p.changes = make(chan struct{})
	}
	return p.changes
}

func (p *pairings) changed() {
	p.mu.Lock()
	if p.changes != nil {
		close(p.changes)
		p.changes = nil
	}
	p.mu.Unlock()
	if p.onChange != nil {
		p.onChange()
	}
}

func validPairingCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for i := range code {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}
