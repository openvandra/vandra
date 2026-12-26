package exit

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

// KeepAnswersFor is how long an answer no requester follows is kept: one
// finished, for its requester to come back for, or one still running,
// before it is stopped.
var KeepAnswersFor = 30 * time.Minute

const (
	// maxAnswerBytes bounds one answer kept; an answer longer fails.
	maxAnswerBytes = 32 << 20
	// maxAnswersBytes and maxAnswers bound all the answers kept.
	maxAnswersBytes = 128 << 20
	maxAnswers      = 256
)

var (
	errAnswerGone     = &state.Rejection{Code: "gone", Message: "the Exit no longer keeps this answer"}
	errAnswerTooLarge = errors.New("the answer is longer than the Exit keeps")
)

// Answers keeps the answers this Exit gives while they are given, and for
// KeepAnswersFor once no requester follows them, so that an answer whose
// requester's link dropped is finished anyway and sent to it again, whole
// or from where it was cut, without asking the model again. The zero value
// is ready.
type Answers struct {
	mu    sync.Mutex
	byKey map[[32]byte]*answer
	bytes int
}

// answer is one answer's events, as its requester is sent them. All its
// fields but key are guarded by Answers.mu.
type answer struct {
	attest   *apppb.ExitAttestation
	key      [32]byte
	cancel   context.CancelFunc
	events   [][]byte
	terminal int // one-based position of the event ending the client read
	size     int
	done     bool
	// err is what the turn ended with, as its requester is told it.
	err error
	// whole says the answer ended with a stop: it answers the same turn
	// asked again. One that failed is asked anew.
	whole     bool
	more      chan struct{}
	following int
	idle      *time.Timer
	idled     time.Time
	gone      bool
}

// AnswerKey names the answer to turn, as peer opened it: the same turn
// asked again by the same requester is the same answer.
func AnswerKey(peer keywire.Key, open *apppb.EngineOpen, turn []byte) ([32]byte, error) {
	open = proto.CloneOf(open)
	// Connection policy is checked against the original level in join.
	// Including it in the key would turn a policy change into a cache miss.
	open.ResumeFrom = 0
	open.RequireProtection = 0
	open.AttestVersion = 0
	head, err := proto.MarshalOptions{Deterministic: true}.Marshal(open)
	if err != nil {
		return [32]byte{}, err
	}
	h := sha256.New()
	h.Write(peer[:])
	h.Write([]byte{byte(len(head)), byte(len(head) >> 8), byte(len(head) >> 16), byte(len(head) >> 24)})
	h.Write(head)
	h.Write(turn)
	return [32]byte(h.Sum(nil)), nil
}

// join follows the answer key names from its event from on, and says
// whether the caller is to start it: none was kept, or the one kept
// failed and is not resumed. Resuming one not kept, past its start, is
// errAnswerGone.
func (s *Answers) join(key [32]byte, from int, resume bool, attest *apppb.ExitAttestation, want apppb.ProtectionRequirement) (a *answer, start bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a = s.byKey[key]; a != nil && a.done && !a.whole && !resume {
		s.remove(a)
		a = nil
	}
	if a != nil {
		if !bridge.AllowsProtection(want, a.attest.GetLevel()) {
			return nil, false, protectionChanged
		}
		// More than it has is another answer's events.
		if from > len(a.events) {
			return nil, false, errAnswerGone
		}
		a.following++
		if a.idle != nil {
			a.idle.Stop()
			a.idle = nil
		}
		return a, false, nil
	}
	if resume && from > 0 {
		return nil, false, errAnswerGone
	}
	if len(s.byKey) >= maxAnswers && !s.evict(nil) {
		return nil, false, keywire.ErrBusy
	}
	if s.byKey == nil {
		s.byKey = map[[32]byte]*answer{}
	}
	if want == apppb.ProtectionRequirement_PROTECTION_REQUIREMENT_UNSPECIFIED {
		// Run without asking for protection, it holds none, whatever the
		// engine could have declared: a protected request may not join it.
		attest = &apppb.ExitAttestation{Version: 1, Level: apppb.EngineProtection_ENGINE_PROTECTION_STANDARD}
	}
	a = &answer{attest: attest, key: key, cancel: func() {}, more: make(chan struct{}), following: 1}
	s.byKey[key] = a
	return a, true, nil
}

// add appends an event to a.
func (s *Answers) add(a *answer, b []byte, terminal bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.size+len(b) > maxAnswerBytes {
		return errAnswerTooLarge
	}
	for s.bytes+len(b) > maxAnswersBytes {
		if !s.evict(a) {
			return errAnswerTooLarge
		}
	}
	a.events = append(a.events, b)
	if terminal {
		a.terminal = len(a.events)
	}
	a.size += len(b)
	if !a.gone {
		s.bytes += len(b)
	}
	close(a.more)
	a.more = make(chan struct{})
	return nil
}

// end ends a with err; whole says it ended with a stop.
func (s *Answers) end(a *answer, err error, whole bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a.done, a.err, a.whole = true, err, whole
	close(a.more)
	a.more = make(chan struct{})
	if a.following == 0 {
		s.wait(a)
	}
}

// next is a's events from from on, whether it ended and with what, and
// what closes once that changes.
func (s *Answers) next(a *answer, from int) (events [][]byte, terminal int, done bool, more <-chan struct{}, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if from < len(a.events) {
		events = a.events[from:]
	}
	return events, a.terminal, a.done, a.more, a.err
}

// leave stops following a: stop ends it, as its requester asked;
// given forgets it, its requester having it all; else it is kept, for
// KeepAnswersFor once no one follows it.
func (s *Answers) leave(a *answer, stop, given bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a.following--
	switch {
	case stop:
		a.cancel()
		s.remove(a)
	case given:
		s.remove(a)
	case a.following == 0:
		s.wait(a)
	}
}

// wait keeps a, followed by no one, for KeepAnswersFor; then it ends.
func (s *Answers) wait(a *answer) {
	if a.gone || a.idle != nil {
		return
	}
	a.idled = time.Now()
	a.idle = time.AfterFunc(KeepAnswersFor, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if a.following == 0 {
			a.cancel()
			s.remove(a)
		}
	})
}

// evict forgets the oldest answer that ended and no one follows, but not
// keep; ok says one was.
func (s *Answers) evict(keep *answer) bool {
	var oldest *answer
	for _, a := range s.byKey {
		if a != keep && a.done && a.following == 0 && (oldest == nil || a.idled.Before(oldest.idled)) {
			oldest = a
		}
	}
	if oldest != nil {
		s.remove(oldest)
	}
	return oldest != nil
}

func (s *Answers) remove(a *answer) {
	if a.gone {
		return
	}
	a.gone = true
	if a.idle != nil {
		a.idle.Stop()
		a.idle = nil
	}
	if s.byKey[a.key] == a {
		delete(s.byKey, a.key)
	}
	s.bytes -= a.size
}
