package app

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// promptRows is the collection devices read prompts from.
	promptRows = "prompts"
	// promptLedger is the Node's own record of the prompts it opened, by
	// the key each was asked under, in one row: never sent to clients.
	promptLedger = "promptKeys"
	promptIndex  = "index"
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

// promptKey is a prompt opened under key; closed and dropped say its row
// was closed and then removed, the key kept until promptKeyAge.
type promptKey struct {
	Key     string `json:"k"`
	Session string `json:"s"`
	Prompt  string `json:"p"`
	Digest  []byte `json:"d"`
	Created int64  `json:"c"`
	Expires int64  `json:"e"`
	Closed  int64  `json:"x,omitempty"`
	Dropped bool   `json:"r,omitempty"`
}

func (k *promptKey) pending() bool { return k.Closed == 0 }

type promptKeys []promptKey

func loadPromptKeys(tx state.Tx) (promptKeys, error) {
	b, ok, err := tx.Get(promptLedger, promptIndex)
	if err != nil || !ok {
		return nil, err
	}
	var keys promptKeys
	return keys, json.Unmarshal(b, &keys)
}

func (ks promptKeys) save(tx state.Tx) error {
	b, err := json.Marshal(ks)
	if err != nil {
		return err
	}
	return tx.Put(promptLedger, promptIndex, b)
}

func (ks promptKeys) byKey(key string) *promptKey {
	if i := slices.IndexFunc(ks, func(k promptKey) bool { return k.Key == key }); i >= 0 {
		return &ks[i]
	}
	return nil
}

func (ks promptKeys) byPrompt(id string) *promptKey {
	if i := slices.IndexFunc(ks, func(k promptKey) bool { return k.Prompt == id }); i >= 0 {
		return &ks[i]
	}
	return nil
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
	keys, err := loadPromptKeys(tx)
	if err != nil {
		return nil, err
	}
	p, ok, err := loadPrompt(tx, id)
	if err != nil {
		return nil, err
	}
	k := keys.byPrompt(id)
	if !ok || k == nil {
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
	k.Closed = c.GetAtMs()
	if err := keys.save(tx); err != nil {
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
// which the caller saves; it says whether it closed any.
func (a *App) withdrawPrompts(tx state.Tx, s *apppb.Session, reason apppb.PromptWithdrawal) (bool, error) {
	if s.GetPromptCount() == 0 {
		return false, nil
	}
	keys, err := loadPromptKeys(tx)
	if err != nil {
		return false, err
	}
	now := a.promptNow().UnixMilli()
	closed := false
	for _, k := range keys {
		if k.Session != s.GetId() || !k.pending() {
			continue
		}
		c := &apppb.PromptClosing{Outcome: apppb.PromptOutcome_PROMPT_OUTCOME_WITHDRAWN, Reason: reason, AtMs: now}
		if now >= k.Expires {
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
