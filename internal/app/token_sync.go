package app

import (
	"bytes"
	"context"
	"time"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// The Nodes of a Network share their tokens, as tokens.proto says: each
// asks the others for their stamps at start, every few minutes and when
// told of a change, and pulls what it lacks.
const (
	tokenStampsQuery  = "token.stamps"
	tokenPullQuery    = "token.pull"
	tokenChangedQuery = "token.changed"
	// maxTokenPull bounds the tokens one pull names: each is at most a
	// few KiB, so an answer stays within a query's.
	maxTokenPull = 64
)

// tokenSync wakes the loop that shares tokens: pull when another Node
// says its tokens changed, changed when this Node's did.
type tokenSync struct{ pull, changed chan struct{} }

func newTokenSync() tokenSync {
	return tokenSync{pull: make(chan struct{}, 1), changed: make(chan struct{}, 1)}
}

// tokenStamps are this Node's tokens and removals, as stamps.
func (a *App) tokenStamps(ctx context.Context) (*apppb.TokenStamps, error) {
	out := &apppb.TokenStamps{}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		held, err := ids(tx, tokens)
		if err != nil {
			return err
		}
		for _, id := range held {
			t, hash, ok := heldToken(tx, id)
			if ok {
				out.Stamps = append(out.Stamps, &apppb.TokenStamp{Id: id, Hash: hash, ExpiresMs: t.GetExpiresMs(), LastUsedMs: t.GetLastUsedMs()})
			}
		}
		removed, err := ids(tx, tokenRemoved)
		if err != nil {
			return err
		}
		for _, id := range removed {
			if r, ok := loadRemovedToken(tx, id); ok {
				out.Stamps = append(out.Stamps, &apppb.TokenStamp{Id: id, ExpiresMs: r.GetExpiresMs(), Removed: true})
			}
		}
		return nil
	})
	return out, err
}

// heldToken is token id as tx holds it, with its hash.
func heldToken(tx state.Tx, id string) (*apppb.Token, []byte, bool) {
	b, ok, err := tx.Get(tokens, id)
	if err != nil || !ok {
		return nil, nil, false
	}
	hash, ok, err := tx.Get(tokenHashes, id)
	t := &apppb.Token{}
	if err != nil || !ok || proto.Unmarshal(b, t) != nil {
		return nil, nil, false
	}
	return t, hash, true
}

type tokenStamper struct{ a *App }

func (q tokenStamper) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.ListTokenStamps{}) != nil {
		return nil, invalid("malformed query")
	}
	out, err := q.a.tokenStamps(ctx)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

type tokenPuller struct{ a *App }

func (q tokenPuller) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m := &apppb.PullTokens{}
	if proto.Unmarshal(args, m) != nil || len(m.GetIds()) > maxTokenPull {
		return nil, invalid("malformed query")
	}
	out := &apppb.SharedTokens{}
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		for _, id := range m.GetIds() {
			if t, hash, ok := heldToken(tx, id); ok {
				out.Tokens = append(out.Tokens, &apppb.SharedToken{Token: t, Hash: hash})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

type tokensTold struct{ a *App }

func (q tokensTold) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.TokensChanged{}) != nil {
		return nil, invalid("malformed query")
	}
	signal(q.a.tokenSync.pull)
	return nil, nil
}

// tokenSyncLoop takes the other Nodes' tokens at start, every few minutes
// and when one says they changed, and tells them when this Node's change.
func (a *App) tokenSyncLoop(ctx context.Context) {
	if a.Nodes == nil {
		return
	}
	tick := time.NewTicker(syncEvery)
	defer tick.Stop()
	a.pullAllTokens(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			_ = a.srv.Update(ctx, func(tx state.Tx) error {
				_, err := a.pruneTokens(tx, time.Now())
				return err
			})
			a.pullAllTokens(ctx)
		case <-a.tokenSync.pull:
			a.pullAllTokens(ctx)
		case <-a.tokenSync.changed:
			// A revocation goes at once; a pause lets the change commit.
			select {
			case <-ctx.Done():
				return
			case <-time.After(syncSettle):
			}
			a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
				_, _ = cl.Query(ctx, tokenChangedQuery, nil)
			})
		}
	}
}

func (a *App) pullAllTokens(ctx context.Context) {
	a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
		_ = a.pullTokens(ctx, cl)
	})
}

// pullTokens takes what cl's Node holds of the tokens: its removals, the
// latest use of those both hold, and the tokens this Node lacks.
func (a *App) pullTokens(ctx context.Context, cl *state.Client) error {
	b, err := cl.Query(ctx, tokenStampsQuery, nil)
	if err != nil {
		return err
	}
	theirs := &apppb.TokenStamps{}
	if err := proto.Unmarshal(b, theirs); err != nil || len(theirs.GetStamps()) > maxTokens+maxTokenRemoved {
		return invalid("malformed stamps")
	}
	var lack []string
	now := time.Now()
	err = a.srv.Update(WithoutTx(ctx), func(tx state.Tx) error {
		lack = lack[:0]
		for _, s := range theirs.GetStamps() {
			missing, err := a.takeTokenStamp(tx, s, now)
			if err != nil {
				return err
			}
			if missing {
				lack = append(lack, s.GetId())
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for len(lack) > 0 {
		n := min(len(lack), maxTokenPull)
		args, _ := proto.Marshal(&apppb.PullTokens{Ids: lack[:n]})
		lack = lack[n:]
		b, err := cl.Query(ctx, tokenPullQuery, args)
		if err != nil {
			return err
		}
		got := &apppb.SharedTokens{}
		if err := proto.Unmarshal(b, got); err != nil {
			return invalid("malformed tokens")
		}
		if err := a.srv.Update(WithoutTx(ctx), func(tx state.Tx) error {
			now := time.Now()
			kept, err := a.pruneTokens(tx, now)
			if err != nil {
				return err
			}
			before := len(kept)
			for _, st := range got.GetTokens() {
				if kept, err = a.takeToken(tx, kept, st, now); err != nil {
					return err
				}
			}
			if len(kept) == before {
				return nil
			}
			return saveIDs(tx, tokens, kept)
		}); err != nil {
			return err
		}
	}
	return nil
}

// takeTokenStamp takes, in tx, what stamp s of another Node says, and
// says whether this Node lacks the token to pull.
func (a *App) takeTokenStamp(tx state.Tx, s *apppb.TokenStamp, now time.Time) (missing bool, err error) {
	id := s.GetId()
	if !validTokenID(id) || s.GetExpiresMs() <= now.UnixMilli() {
		return false, nil
	}
	if _, removed := loadRemovedToken(tx, id); removed {
		return false, nil
	}
	t, hash, held := heldToken(tx, id)
	switch {
	case s.GetRemoved():
		if held {
			return false, a.removeToken(tx, id, now)
		}
		return false, a.keepRemoved(tx, id, min(s.GetExpiresMs(), now.Add(maxTokenAge).UnixMilli()))
	case !held:
		return true, nil
	case !bytes.Equal(hash, s.GetHash()):
		// Two tokens of one id: neither is the Network's, so both end.
		return false, a.removeToken(tx, id, now)
	case s.GetLastUsedMs() > t.GetLastUsedMs() && s.GetLastUsedMs() <= now.Add(maxRelaySkew).UnixMilli():
		t.LastUsedMs = s.GetLastUsedMs()
		return false, putMessage(tx, tokens, id, t)
	}
	return false, nil
}

// takeToken keeps, in tx, a token another Node holds, if it is one this
// Node would have kept and neither holds nor removed, and kept, the ids
// of the tokens it holds, are fewer than maxTokens; it answers them, the
// token's added, for the caller to save.
func (a *App) takeToken(tx state.Tx, kept []string, st *apppb.SharedToken, now time.Time) ([]string, error) {
	t := st.GetToken()
	if !a.validSharedToken(t, st.GetHash(), now) || len(kept) >= maxTokens {
		return kept, nil
	}
	if _, removed := loadRemovedToken(tx, t.GetId()); removed {
		return kept, nil
	}
	if _, ok, err := tx.Get(tokens, t.GetId()); err != nil || ok {
		return kept, err
	}
	if err := tx.Put(tokenHashes, t.GetId(), st.GetHash()); err != nil {
		return kept, err
	}
	if err := putMessage(tx, tokens, t.GetId(), t); err != nil {
		return kept, err
	}
	return append(kept, t.GetId()), nil
}

// validSharedToken says whether t, with hash, is a token token.create
// would have kept at its Node.
func (a *App) validSharedToken(t *apppb.Token, hash []byte, now time.Time) bool {
	switch {
	case !validTokenID(t.GetId()), len(hash) != 32, t.GetName() == "", len(t.GetName()) > maxTokenName,
		t.GetLevel() < apppb.TokenLevel_TOKEN_LEVEL_READ, t.GetLevel() > apppb.TokenLevel_TOKEN_LEVEL_MANAGE,
		t.GetExpiresMs() <= now.UnixMilli(), t.GetExpiresMs() > now.Add(maxTokenAge+maxRelaySkew).UnixMilli(),
		t.GetCreatedBy() == "", t.GetLastUsedMs() > now.Add(maxRelaySkew).UnixMilli(),
		t.GetRequestInput() && t.GetLevel() != apppb.TokenLevel_TOKEN_LEVEL_READ:
		return false
	}
	return a.validScope(t.GetScope())
}

// validScope says whether scope is one token.create keeps: a Node's,
// project's or session's names its Node. A project's directory is that
// Node's, and is checked as its system's, not this one's.
func (a *App) validScope(scope *apppb.TokenScope) bool {
	switch k := scope.GetKind().(type) {
	case *apppb.TokenScope_Network:
		return true
	case *apppb.TokenScope_Node:
		_, ok := nodeOfID(k.Node.GetNode())
		return ok
	case *apppb.TokenScope_Project:
		_, ok := nodeOfID(k.Project.GetNode())
		dir := k.Project.GetDir()
		return ok && dir != "" && len(dir) <= maxPath && utf8.ValidString(dir)
	case *apppb.TokenScope_Session:
		_, err := a.parseIn(k.Session, uri.KindSession)
		return err == nil
	}
	return false
}
