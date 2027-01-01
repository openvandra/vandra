package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// maxAsks bounds a turn's pending requests.
const maxAsks = 16

// output records one turn's live items and requests.
type output struct {
	a  *App
	id string
	t  *turn
}

// ConfirmEffortReset reports that the requested default is in force.
// Completing a prompt alone does not establish this.
func ConfirmEffortReset(out Output) {
	if o, ok := out.(interface{ EffortReset() }); ok {
		o.EffortReset()
	}
}

func (o *output) EffortReset() { o.t.effortReset.Store(true) }

// NativeTurnBinder records a turn that cannot be found by a client
// message id, as when the agent started it without a user message.
type NativeTurnBinder interface {
	BindTurn(native string) error
}

// HandoffBinder switches a session to a fresh native session while keeping
// the previous native session's transcript visible locally in Vandra, and
// rolls that switch back if starting the turn is explicitly rejected.
type HandoffBinder interface {
	BindHandoff(native string) error
	RollbackHandoff(previous string) error
}

func (o *output) BindTurn(native string) error {
	if o.t.pool != nil {
		o.Submitted()
	}
	if native == "" || len(native) > maxNative {
		return errors.New("app: invalid native turn id")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(o.t.ctx), endTimeout)
	defer cancel()
	err := o.a.srv.Update(ctx, func(tx state.Tx) error {
		r, ok, err := loadTurn(tx, o.id, o.t.record.GetId())
		if err != nil {
			return err
		}
		if !ok || !r.GetCompaction() || r.GetOutcome() != nil || r.GetNativeTurn() != "" {
			return errors.New("app: unexpected native turn id")
		}
		r.NativeTurn = native
		o.t.record.NativeTurn = native
		return saveTurn(tx, o.id, r)
	})
	if err == nil {
		o.a.releasePendingHandoff(o.t)
	}
	return err
}

func (o *output) Live(l Live) error {
	if o.t.pool != nil {
		o.Submitted()
	}
	o.Alive()
	a, id, t := o.a, o.id, o.t
	if l.Item == nil {
		if l.Replaces == "" {
			return errors.New("app: agent sent a live item with no item")
		}
		a.dropLive(t, l.Replaces)
		if a.liveLogs.drop(id, t, l.Replaces) {
			a.liveChanged(id)
		}
		return nil
	}
	t.replies.offer(l.Item, false)
	item := l.Item.GetId()
	a.dropLive(t, item)
	if l.Replaces != "" {
		a.dropLive(t, l.Replaces)
	}
	nameImages(l.Item, func(n int) string { return liveBlob(id, n, item) }, func(name string, data []byte) bool {
		return a.keepLive(t, item, name, data)
	})
	if a.liveLogs.put(id, t, l.Item, l.Replaces) {
		a.liveChanged(id)
	}
	return a.publish(t.ctx, id, t)
}

// maxNative bounds an agent's own session id.
const maxNative = 256

func (o *output) Bind(native string) error {
	if o.t.pool != nil {
		o.Submitted()
	}
	if native == "" || len(native) > maxNative {
		return errors.New("app: agent bound an invalid native id")
	}
	err := o.a.srv.Update(o.t.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, o.id)
		if err != nil {
			return err
		}
		// The agent moved on from the session it had (e.g. /clear), which is
		// free to be continued by itself again and drops any prior handoff chain.
		if s.GetNative() != "" && s.GetNative() != native {
			if err := unbindNative(tx, s); err != nil {
				return err
			}
			s.PriorNatives = nil
		}
		s.Native = native
		if err := o.a.bindNative(tx, s); err != nil {
			return err
		}
		return saveSession(tx, s)
	})
	if err == nil {
		o.a.releasePendingHandoff(o.t)
		// The transcript's file may depend on the native id.
		o.a.transcripts.forget(o.id)
	}
	return err
}

func (o *output) BindHandoff(native string) error {
	if o.t.pool != nil {
		o.Submitted()
	}
	if native == "" || len(native) > maxNative {
		return errors.New("app: agent bound an invalid native id")
	}
	var prev, cwd string
	if err := o.a.srv.Update(o.t.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, o.id)
		if err != nil {
			return err
		}
		prev, cwd = s.GetNative(), s.GetCwd()
		return nil
	}); err != nil {
		return err
	}
	var cutoff int64
	var hasCopied bool
	if prev != "" && prev != native {
		tr := o.t.agent.Transcript(SessionRef{ID: o.id, Cwd: cwd, Native: prev})
		if !tr.Unavailable {
			cutoff = completeLineSize(tr.Path)
			hasCopied = len(tr.Copied) > 0
		}
	}
	var prevSnapshot []*apppb.PriorNative
	var committedAgent, committedPrev string
	var reserved bool
	err := o.a.srv.Update(o.t.ctx, func(tx state.Tx) error {
		if reserved {
			o.a.releaseHandoffNative(committedAgent, committedPrev, o.id)
			reserved = false
		}
		s, err := loadSession(tx, o.id)
		if err != nil {
			return err
		}
		prevSnapshot = clonePriorNatives(s.GetPriorNatives())
		committedAgent = s.GetAgent()
		committedPrev = s.GetNative()
		// Move durable natives ownership from old -> new immediately so a hard
		// crash never leaves an orphan natives key, while holding a process-local
		// reservation on committedPrev until confirmation or rollback.
		if committedPrev != "" && committedPrev != native {
			if err := unbindNative(tx, s); err != nil {
				return err
			}
			if committedPrev == prev && (cutoff > 0 || hasCopied) {
				s.PriorNatives = appendPriorNative(s.PriorNatives, &apppb.PriorNative{Native: committedPrev, Size: cutoff}, native)
			}
		}
		s.Native = native
		if err := o.a.bindNative(tx, s); err != nil {
			return err
		}
		if err := saveSession(tx, s); err != nil {
			return err
		}
		if committedPrev != "" && committedPrev != native {
			o.a.reserveHandoffNative(committedAgent, committedPrev, o.id)
			reserved = true
		}
		return nil
	})
	if err != nil {
		if reserved {
			o.a.releaseHandoffNative(committedAgent, committedPrev, o.id)
		}
		return err
	}
	o.t.handoffMu.Lock()
	staleAgent, stalePrev, staleSession := o.t.handoffAgent, o.t.handoffPrev, o.t.handoffSession
	if reserved {
		o.t.handoffAgent = committedAgent
		o.t.handoffPrev = committedPrev
		o.t.handoffBound = native
		o.t.handoffSession = o.id
		o.t.handoffPrior = prevSnapshot
	} else {
		o.t.handoffAgent, o.t.handoffPrev, o.t.handoffBound, o.t.handoffSession, o.t.handoffPrior = "", "", "", "", nil
	}
	o.t.handoffMu.Unlock()
	if stalePrev != "" && (!reserved || staleAgent != committedAgent || stalePrev != committedPrev) {
		o.a.releaseHandoffNative(staleAgent, stalePrev, staleSession)
	}
	o.a.transcripts.forget(o.id)
	return nil
}

func (a *App) reserveHandoffNative(agent, native, sessionID string) {
	if native == "" || sessionID == "" {
		return
	}
	a.handoffMu.Lock()
	if a.handoffReserves == nil {
		a.handoffReserves = map[string]string{}
	}
	a.handoffReserves[pastID(agent, native)] = sessionID
	a.handoffMu.Unlock()
}

func (a *App) releaseHandoffNative(agent, native, sessionID string) {
	if native == "" || sessionID == "" {
		return
	}
	id := pastID(agent, native)
	a.handoffMu.Lock()
	if a.handoffReserves[id] == sessionID {
		delete(a.handoffReserves, id)
	}
	a.handoffMu.Unlock()
}

func (a *App) handoffOwner(agent, native string) string {
	if native == "" {
		return ""
	}
	a.handoffMu.Lock()
	owner := a.handoffReserves[pastID(agent, native)]
	a.handoffMu.Unlock()
	return owner
}

// releasePendingHandoff drops any in-memory reservation held by t for its
// previous native session once the handoff is confirmed, rolled back, detached,
// lost track of, or finished.
func (a *App) releasePendingHandoff(t *turn) {
	t.handoffMu.Lock()
	agent, prev, sessionID := t.handoffAgent, t.handoffPrev, t.handoffSession
	t.handoffAgent, t.handoffPrev, t.handoffBound, t.handoffSession, t.handoffPrior = "", "", "", "", nil
	t.handoffMu.Unlock()
	if prev != "" {
		a.releaseHandoffNative(agent, prev, sessionID)
	}
}

func (o *output) RollbackHandoff(previous string) error {
	if previous == "" || len(previous) > maxNative {
		return errors.New("app: agent rolled back to an invalid native id")
	}
	o.t.handoffMu.Lock()
	expectedPrev, expectedBound := o.t.handoffPrev, o.t.handoffBound
	prior := clonePriorNatives(o.t.handoffPrior)
	o.t.handoffMu.Unlock()
	if expectedPrev == "" || expectedPrev != previous || expectedBound == "" {
		return errors.New("app: no matching handoff to roll back")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(o.t.ctx), endTimeout)
	defer cancel()
	err := o.a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, o.id)
		if err != nil {
			return err
		}
		if s.GetNative() != expectedBound {
			return errors.New("app: session native changed since handoff")
		}
		if err := unbindNative(tx, s); err != nil {
			return err
		}
		s.Native = previous
		s.PriorNatives = prior
		if err := o.a.bindNative(tx, s); err != nil {
			return err
		}
		return saveSession(tx, s)
	})
	if err == nil {
		o.a.releasePendingHandoff(o.t)
		o.a.transcripts.forget(o.id)
	}
	return err
}

// completeLineSize returns the byte offset ending after the last complete
// newline-terminated line in path, or 0 if path is missing or has none within
// maxLine bytes of the end (the longest record Vandra projects).
func completeLineSize(path string) int64 {
	if path == "" {
		return 0
	}
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || st.Size() <= 0 {
		return 0
	}
	const chunk = 4096
	buf := make([]byte, chunk)
	floor := max(int64(0), st.Size()-maxLine)
	for end := st.Size(); end > floor; {
		start := max(floor, end-chunk)
		n, err := f.ReadAt(buf[:end-start], start)
		if n > 0 {
			if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
				return start + int64(i) + 1
			}
		}
		if err != nil {
			return 0
		}
		end = start
	}
	return 0
}

func clonePriorNatives(in []*apppb.PriorNative) []*apppb.PriorNative {
	if len(in) == 0 {
		return nil
	}
	out := make([]*apppb.PriorNative, len(in))
	for i, p := range in {
		out[i] = proto.CloneOf(p)
	}
	return out
}

func appendPriorNative(list []*apppb.PriorNative, entry *apppb.PriorNative, nextNative string) []*apppb.PriorNative {
	out := make([]*apppb.PriorNative, 0, len(list)+1)
	found := false
	for _, p := range list {
		if p == nil || p.GetNative() == "" || p.GetNative() == nextNative {
			continue
		}
		if p.GetNative() == entry.GetNative() {
			cp := proto.CloneOf(p)
			cp.Size = max(cp.GetSize(), entry.GetSize())
			out = append(out, cp)
			found = true
			continue
		}
		out = append(out, proto.CloneOf(p))
	}
	if !found {
		out = append(out, proto.CloneOf(entry))
	}
	if len(out) > maxCopied {
		out = out[len(out)-maxCopied:]
	}
	return out
}

// Ask publishes r and waits for an answer via the Node's event log. The
// answer is taken in a transaction of its own, so an answer whose command
// failed to commit is never delivered.
func (o *output) Ask(ctx context.Context, r *apppb.Request) (Answer, error) {
	if o.t.pool != nil {
		o.Submitted()
	}
	a := o.a
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(o.t.ctx, cancel)()

	r = proto.CloneOf(r)
	r.Guest = proto.CloneOf(o.t.record.GetGuest())
	r.Id, r.SessionId, r.CreatedMs, r.Answer = requestID(o.id, r.GetId()), o.id, time.Now().UnixMilli(), nil
	a.mu.Lock()
	if o.t.asks >= maxAsks {
		a.mu.Unlock()
		return Answer{}, errors.New("app: too many pending requests")
	}
	o.t.asks++
	// Known before it is stored, so a session put at Dangerous meanwhile
	// either finds it or is found by it.
	if o.t.waiting == nil {
		o.t.waiting = map[string]struct{}{}
	}
	o.t.waiting[r.GetId()] = struct{}{}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		o.t.asks--
		delete(o.t.waiting, r.GetId())
		a.mu.Unlock()
		// Silence is measured from when the user stopped being waited on.
		o.Alive()
	}()

	b, err := proto.Marshal(r)
	if err != nil {
		return Answer{}, err
	}
	// What the agent wrote before asking, such as the prompt, is shown with
	// the request; if it cannot be read now, the next refresh shows it. Its
	// live rows are left to the turn's end: Ask may run beside Live, which
	// owns them.
	if landed, err := a.transcripts.refresh(ctx, o.id); err == nil && len(landed) > 0 {
		a.transcriptChanged(o.id)
	}
	var at state.FeedCursor
	var got *apppb.Answer
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		got = nil
		cur, open, err := loadRequest(tx, r.GetId())
		if err != nil {
			return err
		}
		if open && cur.GetAnswer() != nil {
			got = cur.GetAnswer()
			return tx.Delete(requests, r.GetId())
		}
		if got, err = o.approveItself(tx, r, open); err != nil || got != nil {
			return err
		}
		if err := tx.Put(requests, r.GetId(), b); err != nil {
			return err
		}
		if !open {
			s, err := loadSession(tx, o.id)
			if err != nil && !isNotFound(err) {
				return err
			}
			if s != nil {
				if err := requestOpened(tx, s, r, false); err != nil {
					return err
				}
			}
		}
		at, err = tx.FeedHead(eventsFeed)
		return err
	}); err != nil {
		return Answer{}, err
	}
	if got != nil {
		return answerOf(got), nil
	}
	sub, err := a.srv.SubscribeFeed(ctx, eventsFeed, &at)
	if err != nil {
		a.withdraw(r.GetId())
		return Answer{}, err
	}
	defer func() { _ = sub.Close() }()
	for {
		batch, err := sub.Next(ctx)
		if err != nil {
			a.withdraw(r.GetId())
			return Answer{}, err
		}
		if !requestClosedIn(batch, r.GetId()) {
			continue
		}
		err = a.srv.Update(ctx, func(tx state.Tx) error {
			got = nil
			cur, ok, err := loadRequest(tx, r.GetId())
			if err != nil || !ok || cur.GetAnswer() == nil {
				return err
			}
			got = cur.GetAnswer()
			return tx.Delete(requests, r.GetId())
		})
		if err == nil && got == nil {
			continue
		}
		if err != nil {
			a.withdraw(r.GetId())
			return Answer{}, err
		}
		return answerOf(got), nil
	}
}

func answerOf(a *apppb.Answer) Answer {
	return Answer{Option: a.GetOptionId(), Message: a.GetMessage(), Answers: a.GetAnswers(), Start: a.GetStart(), Remember: a.GetRemember()}
}

// requestClosedIn says whether b may hold news that request id closed: a
// matching request.closed event, or a reset or loss that leaves that unknown.
func requestClosedIn(b state.FeedBatch, id string) bool {
	if b.Reset || b.Missed > 0 {
		return true
	}
	for _, entry := range b.Entries {
		e, err := eventOf(entry)
		if err != nil {
			return true
		}
		if c := e.GetRequestClosed(); c != nil && c.GetRequest() == id {
			return true
		}
	}
	return false
}

// withdraw removes a request nobody will wait for any more, reporting it
// withdrawn unless it was already answered.
func (a *App) withdraw(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), endTimeout)
	defer cancel()
	_ = a.srv.Update(ctx, func(tx state.Tx) error {
		r, ok, err := loadRequest(tx, id)
		if err != nil || !ok {
			return err
		}
		if err := tx.Delete(requests, id); err != nil {
			return err
		}
		if r.GetAnswer() != nil {
			return nil
		}
		s, err := loadSession(tx, r.GetSessionId())
		if err != nil && !isNotFound(err) {
			return err
		}
		return requestClosed(tx, s, r, apppb.RequestOutcome_REQUEST_OUTCOME_WITHDRAWN, false)
	})
}

func loadRequest(tx state.Tx, id string) (*apppb.Request, bool, error) {
	b, ok, err := tx.Get(requests, id)
	if err != nil || !ok {
		return nil, false, err
	}
	r := &apppb.Request{}
	return r, true, proto.Unmarshal(b, r)
}

// requestID names a request of session's. One the agent names itself is
// named the same each time it is asked, as again after the Node restarts,
// so that an answer sent meanwhile still finds it.
func requestID(session, agent string) string {
	if agent == "" {
		return newRequestID()
	}
	sum := sha256.Sum256([]byte(session + "\x00" + agent))
	return hex.EncodeToString(sum[:16])
}

func newRequestID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (o *output) Submitted() { o.t.submitted.Store(true) }
