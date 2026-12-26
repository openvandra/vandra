package app

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// promptRows is the collection devices read prompts from.
	promptRows = "prompts"
	// The Node's own record of the prompts it opened, never sent to
	// clients: promptKeyRows has a row for each key a prompt was asked
	// under; promptSessionRows, for each session, its keys of the day;
	// promptLedger's one row, what the Node's bounds count.
	promptKeyRows     = "promptKeys"
	promptSessionRows = "promptSessions"
	promptLedger      = "promptLedger"
	promptIndex       = "index"
	// maxPendingPrompts bounds the prompts pending on a Node at once.
	maxPendingPrompts = 64
	// promptKeysPerNode and promptKeysPerSession bound the creation keys
	// kept, each promptKeyAge, so that a request sent again within that
	// time finds its prompt and never opens a second. Keys are never
	// dropped early: when they are all in use, new prompts are refused.
	promptKeysPerNode    = 1024
	promptKeysPerSession = 64
	promptKeyAge         = 24 * time.Hour
	// closedPromptAge is how long a closed prompt's row stays as history.
	closedPromptAge = time.Hour
)

// promptKey is the prompt opened under key Op; it answers a request sent
// again under Op until promptKeyAge after Created, however long the
// prompt's row is kept.
type promptKey struct {
	Op      string `json:"o"`
	Session string `json:"s"`
	Prompt  string `json:"p"`
	Digest  []byte `json:"d"`
	Created int64  `json:"c"`
}

func (k *promptKey) young(now time.Time) bool { return k.Created > dayAgo(now) }

func dayAgo(now time.Time) int64 { return now.Add(-promptKeyAge).UnixMilli() }

// sessionPrompts are a session's keys of the day, by the prompt each
// opened and when.
type sessionPrompts struct {
	Keys []sessionKey `json:"k"`
}

type sessionKey struct {
	Prompt  string `json:"p"`
	Created int64  `json:"c"`
}

func (sp *sessionPrompts) prune(now time.Time) {
	old := dayAgo(now)
	sp.Keys = slices.DeleteFunc(sp.Keys, func(k sessionKey) bool { return k.Created <= old })
}

// nodePrompts is what the Node's bounds count: when each key of the day
// was made, and the prompts pending with their expiry.
type nodePrompts struct {
	Keys    []int64         `json:"k"`
	Pending []pendingPrompt `json:"p"`
}

type pendingPrompt struct {
	Prompt  string `json:"p"`
	Expires int64  `json:"e"`
}

func (np *nodePrompts) prune(now time.Time) {
	old := dayAgo(now)
	np.Keys = slices.DeleteFunc(np.Keys, func(c int64) bool { return c <= old })
	np.Pending = slices.DeleteFunc(np.Pending, func(p pendingPrompt) bool { return p.Expires <= now.UnixMilli() })
}

// pending counts the prompts still offered at now: one past its expiry
// is not, whether or not the sweep has closed it yet.
func (np *nodePrompts) pending(now time.Time) int {
	n := 0
	for _, p := range np.Pending {
		if p.Expires > now.UnixMilli() {
			n++
		}
	}
	return n
}

func loadLedgerRow(tx state.Tx, collection, id string, v any) (bool, error) {
	b, ok, err := tx.Get(collection, id)
	if err != nil || !ok {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

func saveLedgerRow(tx state.Tx, collection, id string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return tx.Put(collection, id, b)
}

func loadPrompt(tx state.Tx, id string) (*apppb.Prompt, bool, error) {
	b, ok, err := tx.Get(promptRows, id)
	if err != nil || !ok {
		return nil, ok, err
	}
	p := &apppb.Prompt{}
	return p, true, proto.Unmarshal(b, p)
}

func putPrompt(tx state.Tx, p *apppb.Prompt) error {
	b, err := proto.Marshal(p)
	if err != nil {
		return err
	}
	return tx.Put(promptRows, p.GetId(), b)
}

func promptKind(p *apppb.Prompt) string {
	if p.GetLink() != nil {
		return "link"
	}
	return ""
}

// closePrompt ends prompt id as c says, the one way every prompt ends: only
// while it is pending, and, but for its expiry, only before it. s is its
// session, when the caller holds it and saves it after; else it is loaded
// and saved here. It answers the closed prompt, or a rejection saying why
// it could not close it.
func (a *App) closePrompt(tx state.Tx, s *apppb.Session, id string, c *apppb.PromptClosing) (*apppb.Prompt, error) {
	p, ok, err := loadPrompt(tx, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &state.Rejection{Code: "not_found", Message: "no prompt " + id + " on this Node"}
	}
	if p.GetClosed() != nil {
		return p, &state.Rejection{Code: "closed", Message: "the prompt was already " + closedWord(p.GetClosed())}
	}
	expired := c.GetAtMs() >= p.GetExpiresMs()
	switch {
	case c.GetOutcome() == apppb.PromptOutcome_PROMPT_OUTCOME_EXPIRED && !expired:
		return p, &state.Rejection{Code: "pending", Message: "the prompt has not expired"}
	case c.GetOutcome() != apppb.PromptOutcome_PROMPT_OUTCOME_EXPIRED && expired:
		return p, &state.Rejection{Code: "expired", Message: "the prompt expired"}
	}
	p.Closed = c
	if err := putPrompt(tx, p); err != nil {
		return nil, err
	}
	var np nodePrompts
	if _, err := loadLedgerRow(tx, promptLedger, promptIndex, &np); err != nil {
		return nil, err
	}
	np.Pending = slices.DeleteFunc(np.Pending, func(q pendingPrompt) bool { return q.Prompt == id })
	if err := saveLedgerRow(tx, promptLedger, promptIndex, &np); err != nil {
		return nil, err
	}
	own := s == nil
	if own {
		if s, err = loadSession(tx, p.GetSessionId()); err != nil {
			return nil, err
		}
	}
	if s.PromptCount > 0 {
		s.PromptCount--
	}
	if own {
		if err := saveSession(tx, s); err != nil {
			return nil, err
		}
	}
	return p, promptClosed(tx, s, p)
}

// asRead is p as it is read at now: one past its expiry is closed as
// expired then, whether or not the sweep has closed it yet.
func asRead(p *apppb.Prompt, now time.Time) {
	if p.GetClosed() == nil && p.GetExpiresMs() <= now.UnixMilli() {
		p.Closed = &apppb.PromptClosing{Outcome: apppb.PromptOutcome_PROMPT_OUTCOME_EXPIRED, AtMs: p.GetExpiresMs()}
	}
}

func closedWord(c *apppb.PromptClosing) string {
	switch c.GetOutcome() {
	case apppb.PromptOutcome_PROMPT_OUTCOME_ANSWERED:
		return "answered"
	case apppb.PromptOutcome_PROMPT_OUTCOME_EXPIRED:
		return "expired"
	}
	return "withdrawn"
}

// withdrawPrompts withdraws s's pending prompts for reason, changing s,
// which the caller saves; it says whether it closed any. One already past
// its expiry closes as expired.
func (a *App) withdrawPrompts(tx state.Tx, s *apppb.Session, reason apppb.PromptWithdrawal) (bool, error) {
	var sp sessionPrompts
	if ok, err := loadLedgerRow(tx, promptSessionRows, s.GetId(), &sp); err != nil || !ok {
		return false, err
	}
	now := a.promptNow().UnixMilli()
	closed := false
	for _, k := range sp.Keys {
		p, ok, err := loadPrompt(tx, k.Prompt)
		if err != nil {
			return closed, err
		}
		if !ok || p.GetClosed() != nil {
			continue
		}
		c := &apppb.PromptClosing{Outcome: apppb.PromptOutcome_PROMPT_OUTCOME_WITHDRAWN, Reason: reason, AtMs: now}
		if now >= p.GetExpiresMs() {
			c = &apppb.PromptClosing{Outcome: apppb.PromptOutcome_PROMPT_OUTCOME_EXPIRED, AtMs: now}
		}
		if _, err := a.closePrompt(tx, s, k.Prompt, c); err != nil {
			return closed, err
		}
		closed = true
	}
	return closed, nil
}

func (a *App) promptNow() time.Time {
	if a.prompts.now != nil {
		return a.prompts.now()
	}
	return time.Now()
}

func (a *App) pokePrompts() {
	select {
	case a.prompts.poke <- struct{}{}:
	default:
	}
}

func promptOpened(tx state.Tx, s *apppb.Session, p *apppb.Prompt) error {
	e := sessionEvent(s)
	e.Payload = &apppb.Event_PromptOpened{PromptOpened: &apppb.PromptOpened{Prompt: p.GetId(), Kind: promptKind(p)}}
	_, err := emit(tx, e)
	return err
}

func promptClosed(tx state.Tx, s *apppb.Session, p *apppb.Prompt) error {
	c := p.GetClosed()
	e := sessionEvent(s)
	e.Payload = &apppb.Event_PromptClosed{PromptClosed: &apppb.PromptClosed{
		Prompt: p.GetId(), Kind: promptKind(p), Outcome: c.GetOutcome(), Action: c.GetAction(), Reason: c.GetReason()}}
	_, err := emit(tx, e)
	return err
}
