package codex

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Bowl42/vandra/internal/app"
)

// Reattach follows the turn an earlier Node left app-server running for s.
// Items finished meanwhile are in the thread's rollout; the requests still
// waiting app-server sends again on resuming the thread.
func (a *Agent) Reattach(ctx context.Context, s app.SessionRef, out app.Output) error {
	if s.Native == "" || s.Turn == "" {
		return app.ErrNoTurn
	}
	r, err := a.connect(ctx)
	if err != nil {
		return err
	}
	// Before resuming, so that the requests sent again find a subscriber.
	provider := ""
	if s.Provider != nil {
		provider = s.Provider.ID
	}
	msgs, stop := r.subscribe(s.Native, provider)
	defer stop()
	held := &accountLater{Output: out}
	th, err := a.openThread(ctx, r, s, held, true)
	if errors.Is(err, errBusy) && s.Receipt != "" {
		// It runs a turn nothing says is this one.
		return unconfirmed(s)
	}
	if err != nil {
		return err
	}
	thread := th.id
	last, err := latestFollowed(ctx, r, thread)
	if errors.Is(err, errBusy) {
		a.forgetLoaded(r, thread)
		return unconfirmed(s)
	}
	if err != nil {
		return err
	}
	if last.ID != "" && !th.found.admits(last) {
		a.forgetLoaded(r, thread)
		return unconfirmed(s)
	}
	// The thread's latest turn is another when the earlier Node stopped
	// before starting this one.
	if !last.started(s) {
		return app.ErrNoTurn
	}
	active, _ := r.activeTurn(thread)
	if err := confirm(s, out, thread, last.ID, active); err != nil {
		a.forgetLoaded(r, thread)
		return err
	}
	if err := held.told(out); err != nil {
		return err
	}
	a.keepLoaded(r, thread, th.provider, th.path)
	t := &turn{ctx: ctx, r: r, out: out, thread: thread, id: last.ID, cwd: s.Cwd, spawned: a.noteChild,
		text: map[string]*partial{}, changes: map[string]json.RawMessage{}, asks: map[string]context.CancelFunc{}}
	defer t.stopAsks()
	if last.Status == "inProgress" {
		return t.follow(msgs)
	}
	// It ended meanwhile, as its record says.
	params, err := json.Marshal(map[string]json.RawMessage{"turn": last.raw})
	if err != nil {
		return err
	}
	_, err = t.completed(params)
	return err
}

// latestFollowed is the turn app-server lists last for thread, zero if none,
// once what notifications say agrees: a turn they say is running is listed,
// as running or as over. Listed otherwise, or not at all, it may be running
// on, and the list is asked for again, then given up on with errUnnamed.
func latestFollowed(ctx context.Context, r *rpc, thread string) (*listedTurn, error) {
	w := r.watch(thread)
	defer r.unwatch(w)
	for try := 1; ; try++ {
		last, err := latest(ctx, r, w)
		if err != nil {
			return nil, err
		}
		turn, _ := r.activeTurn(thread)
		if turn == "" || last.ID == turn && (last.Status == "inProgress" || last.over()) {
			return last, nil
		}
		if try == activeTries {
			return nil, errUnnamed
		}
		if err := pause(ctx, r); err != nil {
			return nil, err
		}
	}
}

// followed is what resuming a thread to follow its turn again found:
// whether it was at systemError, and the turn it listed then, if any.
type followed struct {
	errored bool
	turn    string
}

// admits says whether last, the thread's latest turn, may be the one
// followed. Completing leaves a thread at systemError as well as failing,
// but nothing tells that from another turn running on, not listed yet.
func (f followed) admits(last *listedTurn) bool {
	return !f.errored || (f.turn == "" || last.ID == f.turn) && (last.Status == "failed" || last.Status == "inProgress")
}

// listedTurn is a turn as thread/turns/list summarises it.
type listedTurn struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	// CompletedAt is set once the turn ended, if it was seen to.
	CompletedAt *int64 `json:"completedAt"`
	Items       []struct {
		Type     string `json:"type"`
		ClientID string `json:"clientId"`
	} `json:"items"`
	raw json.RawMessage
}

// over says whether the turn is known not to be running, whatever its
// thread's status; there may be none. One running on past an error is listed
// as interrupted too, but without the time it completed at.
func (t *listedTurn) over() bool {
	return t.ID == "" && t.Status == "" || t.Status == "completed" || t.Status == "failed" ||
		t.Status == "interrupted" && t.CompletedAt != nil
}

// maybeOver says whether the turn is listed as one that ended, as one
// running on past an error is too.
func (t *listedTurn) maybeOver() bool { return t.over() || t.Status == "interrupted" }

// Compaction has no user message. Only the bound native id identifies it.
func (t *listedTurn) started(s app.SessionRef) bool {
	if s.NativeTurn != "" {
		return t.ID == s.NativeTurn
	}
	for _, it := range t.Items {
		if it.Type == "userMessage" && it.ClientID == s.Turn {
			return true
		}
	}
	return false
}

// ownedBy reports whether t's client user message id belongs to Vandra session
// sessionID ("<sessionID>/<turnID>").
func (t *listedTurn) ownedBy(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	prefix := sessionID + "/"
	for _, it := range t.Items {
		if it.Type == "userMessage" && strings.HasPrefix(it.ClientID, prefix) {
			return true
		}
	}
	return false
}

// lastTurn is thread's latest turn as app-server records it, or nil.
func lastTurn(ctx context.Context, r *rpc, thread string) (*listedTurn, error) {
	var page struct {
		Data []json.RawMessage `json:"data"`
	}
	err := r.call(ctx, "thread/turns/list", map[string]any{
		"threadId": thread, "limit": 1, "sortDirection": "desc", "itemsView": "summary",
	}, &page)
	if err != nil || len(page.Data) == 0 {
		return nil, err
	}
	t := &listedTurn{raw: page.Data[0]}
	if err := json.Unmarshal(t.raw, t); err != nil {
		return nil, err
	}
	return t, nil
}
