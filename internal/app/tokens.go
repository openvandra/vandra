package app

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"math"
	"slices"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// tokens is the devices' view of the tokens; tokenHashes and
	// tokenRemoved, declared nowhere, go only to the Network's Nodes.
	tokens          = "tokens"
	tokenHashes     = "token-hashes"
	tokenRemoved    = "token-removed"
	tokenSelfQuery  = "token.self"
	maxTokens       = 1000
	maxTokenRemoved = 4096
	maxTokenAge     = 366 * 24 * time.Hour
	maxTokenName    = 100
)

// createToken keeps a token a device made: tokens.proto says what it
// checks.
func (a *App) createToken(ctx context.Context, c state.Call) error {
	var m apppb.CreateToken
	if proto.Unmarshal(c.Payload, &m) != nil {
		return invalid("malformed payload")
	}
	now := time.Now()
	switch {
	case !validTokenID(m.GetId()):
		return invalid("id is 16 lowercase hex digits")
	case len(m.GetHash()) != 32:
		return invalid("hash is a SHA-256")
	case m.GetName() == "" || len(m.GetName()) > maxTokenName:
		return invalid("a token needs a name of at most 100 bytes")
	case m.GetLevel() < apppb.TokenLevel_TOKEN_LEVEL_READ || m.GetLevel() > apppb.TokenLevel_TOKEN_LEVEL_MANAGE:
		return invalid("unknown level")
	case m.GetExpiresMs() <= now.UnixMilli() || m.GetExpiresMs() > now.Add(maxTokenAge).UnixMilli():
		return invalid("a token expires, within a year")
	case m.GetRequestInput() && m.GetLevel() != apppb.TokenLevel_TOKEN_LEVEL_READ:
		return invalid("requestInput is for a READ token alone")
	}
	if err := a.checkTokenScope(c.Tx, m.GetScope()); err != nil {
		return err
	}
	for _, col := range []string{tokens, tokenRemoved} {
		if _, ok, err := c.Tx.Get(col, m.GetId()); err != nil || ok {
			if ok {
				return invalid("a token has this id")
			}
			return err
		}
	}
	kept, err := a.pruneTokens(c.Tx, now)
	if err != nil {
		return err
	}
	if len(kept) >= maxTokens {
		return &state.Rejection{Code: "full", Message: "the Network keeps at most 1000 tokens: revoke one first"}
	}
	t := &apppb.Token{Id: m.GetId(), Name: m.GetName(), Scope: m.GetScope(), Level: m.GetLevel(),
		CreatedMs: now.UnixMilli(), ExpiresMs: m.GetExpiresMs(), CreatedBy: c.Peer.Key.String(),
		RequestInput: m.GetRequestInput()}
	if err := c.Tx.Put(tokenHashes, t.GetId(), m.GetHash()); err != nil {
		return err
	}
	if err := putMessage(c.Tx, tokens, t.GetId(), t); err != nil {
		return err
	}
	if err := saveIDs(c.Tx, tokens, append(kept, t.GetId())); err != nil {
		return err
	}
	signal(a.tokenSync.changed)
	return setCallResult(c, mustMarshal(t))
}

// pruneTokens forgets, in tx, the tokens expired by now, and answers the
// ids of those left.
func (a *App) pruneTokens(tx state.Tx, now time.Time) ([]string, error) {
	all, err := ids(tx, tokens)
	if err != nil {
		return nil, err
	}
	kept := all[:0:0]
	for _, id := range all {
		b, ok, err := tx.Get(tokens, id)
		if err != nil {
			return nil, err
		}
		t := &apppb.Token{}
		if ok && proto.Unmarshal(b, t) == nil && now.UnixMilli() < t.GetExpiresMs() {
			kept = append(kept, id)
			continue
		}
		if err := tx.Delete(tokens, id); err != nil {
			return nil, err
		}
		if err := tx.Delete(tokenHashes, id); err != nil {
			return nil, err
		}
	}
	if len(kept) < len(all) {
		if err := saveIDs(tx, tokens, kept); err != nil {
			return nil, err
		}
	}
	return kept, a.pruneTokenRemovals(tx, now)
}

// pruneTokenRemovals forgets, in tx, the removals of tokens that have expired
// since: no copy of one is taken any more.
func (a *App) pruneTokenRemovals(tx state.Tx, now time.Time) error {
	all, err := ids(tx, tokenRemoved)
	if err != nil {
		return err
	}
	kept := all[:0:0]
	for _, id := range all {
		if r, ok := loadRemovedToken(tx, id); ok && now.UnixMilli() < r.GetExpiresMs() {
			kept = append(kept, id)
			continue
		}
		if err := tx.Delete(tokenRemoved, id); err != nil {
			return err
		}
	}
	if len(kept) < len(all) {
		return saveIDs(tx, tokenRemoved, kept)
	}
	return nil
}

func loadRemovedToken(tx state.Tx, id string) (*apppb.TokenRemoved, bool) {
	b, ok, err := tx.Get(tokenRemoved, id)
	r := &apppb.TokenRemoved{}
	if err != nil || !ok || proto.Unmarshal(b, r) != nil {
		return nil, false
	}
	return r, true
}

// removeToken ends token id in tx, at once and for good: its row and hash
// go, and its removal is kept until it would have expired, so no copy
// another Node still holds brings it back. Its calls under way end.
// The removal of one this Node does not hold is kept for as long as any
// token may last. Past maxTokenRemoved, the removal that ends soonest
// goes.
func (a *App) removeToken(tx state.Tx, id string, now time.Time) error {
	expires := now.Add(maxTokenAge).UnixMilli()
	if b, ok, err := tx.Get(tokens, id); err != nil {
		return err
	} else if ok {
		t := &apppb.Token{}
		if proto.Unmarshal(b, t) == nil && t.GetExpiresMs() > 0 {
			expires = t.GetExpiresMs()
		}
	}
	if err := tx.Delete(tokenHashes, id); err != nil {
		return err
	}
	if err := tx.Delete(tokens, id); err != nil {
		return err
	}
	kept, err := ids(tx, tokens)
	if err != nil {
		return err
	}
	if n := slices.Index(kept, id); n >= 0 {
		if err := saveIDs(tx, tokens, slices.Delete(kept, n, n+1)); err != nil {
			return err
		}
	}
	a.tokenCalls.end(id)
	return a.keepRemoved(tx, id, expires)
}

// keepRemoved keeps, in tx, the removal of token id until expires.
func (a *App) keepRemoved(tx state.Tx, id string, expires int64) error {
	removed, err := ids(tx, tokenRemoved)
	if err != nil {
		return err
	}
	if !slices.Contains(removed, id) {
		for len(removed) >= maxTokenRemoved {
			soonest, at := 0, int64(math.MaxInt64)
			for i, other := range removed {
				if r, ok := loadRemovedToken(tx, other); !ok || r.GetExpiresMs() < at {
					soonest, at = i, r.GetExpiresMs()
				}
			}
			if err := tx.Delete(tokenRemoved, removed[soonest]); err != nil {
				return err
			}
			removed = slices.Delete(removed, soonest, soonest+1)
		}
		removed = append(removed, id)
		if err := saveIDs(tx, tokenRemoved, removed); err != nil {
			return err
		}
	}
	return putMessage(tx, tokenRemoved, id, &apppb.TokenRemoved{Id: id, ExpiresMs: expires})
}

// checkTokenScope refuses a scope that is not one of tokens.proto's, or
// names another Node, a session this Node does not have or a directory
// not absolute; it fills in this Node, and a session's URI.
func (a *App) checkTokenScope(tx state.Tx, s *apppb.TokenScope) error {
	here := func(node *string) error {
		if *node == "" {
			*node = a.selfID()
		}
		if *node != a.selfID() {
			return invalid("a token of a Node or a project is made at that Node")
		}
		return nil
	}
	switch k := s.GetKind().(type) {
	case *apppb.TokenScope_Network:
		return nil
	case *apppb.TokenScope_Node:
		if k.Node == nil {
			k.Node = &apppb.TokenNode{}
		}
		return here(&k.Node.Node)
	case *apppb.TokenScope_Project:
		if k.Project == nil || !cleanAbs(k.Project.GetDir()) {
			return invalid("a project is an absolute, clean directory")
		}
		// Sessions keep their directories with links resolved.
		k.Project.Dir = realDir(k.Project.GetDir())
		return here(&k.Project.Node)
	case *apppb.TokenScope_Session:
		id := k.Session
		if strings.HasPrefix(id, "vandra:") {
			p, local, err := a.sessionOn(id)
			if err != nil || !local {
				return invalid("a session's token is made at its Node")
			}
			id = p.Session.String()
		}
		if !validID(id) {
			return invalid("invalid session id")
		}
		if _, ok, err := tx.Get(sessions, id); err != nil || !ok {
			if err == nil {
				return &state.Rejection{Code: "not_found", Message: "no such session on this Node"}
			}
			return err
		}
		k.Session = a.sessionURI(id)
		return nil
	}
	return invalid("a token needs a scope")
}

// revokeToken ends a token at once, here and, as soon as they hear of
// it, at the Network's other Nodes: the calls and streams it has open end.
func (a *App) revokeToken(ctx context.Context, c state.Call) error {
	var m apppb.RevokeToken
	if proto.Unmarshal(c.Payload, &m) != nil || !validTokenID(m.GetId()) {
		return invalid("malformed payload")
	}
	if err := a.removeToken(c.Tx, m.GetId(), time.Now()); err != nil {
		return err
	}
	signal(a.tokenSync.changed)
	return nil
}

// liveToken is the token presented as token, if it is one this Node holds,
// unexpired, and its hash matches.
func (a *App) liveToken(ctx context.Context, token string) (*apppb.Token, bool) {
	id, ok := parseToken(token)
	if !ok {
		return nil, false
	}
	h, ok, err := a.srv.Get(ctx, tokenHashes, id)
	want := tokenHash(token)
	if err != nil || !ok || subtle.ConstantTimeCompare(h.Data, want[:]) != 1 {
		return nil, false
	}
	return a.keptToken(ctx, id)
}

// keptToken is token id as kept now, if it is kept, unexpired, of a scope
// as token.create keeps it, and the
// device that made it is still the Network's: a token ends with its
// device, asked of the roster each time, so a Node that was down when
// the device went ends it too.
func (a *App) keptToken(ctx context.Context, id string) (*apppb.Token, bool) {
	row, ok, err := a.srv.Get(ctx, tokens, id)
	if err != nil || !ok {
		return nil, false
	}
	return a.checkKeptToken(row.Data)
}

func (a *App) checkKeptToken(data []byte) (*apppb.Token, bool) {
	t := &apppb.Token{}
	if proto.Unmarshal(data, t) != nil || time.Now().UnixMilli() >= t.GetExpiresMs() {
		return nil, false
	}
	// A scope that does not name its Node, as a token kept before scopes
	// did, reaches nothing: the token ends rather than reach more.
	if !a.validScope(t.GetScope()) {
		return nil, false
	}
	if a.Devices != nil {
		if member, _ := a.Devices.Standing(t.GetCreatedBy()); !member {
			return nil, false
		}
	}
	return t, true
}

// revokeTokensOf ends, in tx, the tokens the device with key made: it
// has left the Network. Every Node ends them by itself (keptToken).
func (a *App) revokeTokensOf(tx state.Tx, key string) error {
	kept, err := ids(tx, tokens)
	if err != nil {
		return err
	}
	now := time.Now()
	for _, id := range kept {
		b, ok, err := tx.Get(tokens, id)
		if err != nil {
			return err
		}
		t := &apppb.Token{}
		if !ok || proto.Unmarshal(b, t) != nil || t.GetCreatedBy() != key {
			continue
		}
		if err := a.removeToken(tx, id, now); err != nil {
			return err
		}
	}
	return nil
}

// tokenSelf answers "token.self" with the calling token's own metadata,
// leaving out the creating device's key.
type tokenSelf struct{}

func (tokenSelf) Query(ctx context.Context, peer keywire.Peer, _ []byte) ([]byte, error) {
	t, ok := tokenFrom(ctx, peer)
	if !ok {
		return nil, forbidden()
	}
	return proto.Marshal(&apppb.TokenSelf{
		Id:           t.GetId(),
		Name:         t.GetName(),
		Scope:        t.GetScope(),
		Level:        t.GetLevel(),
		CreatedMs:    t.GetCreatedMs(),
		ExpiresMs:    t.GetExpiresMs(),
		LastUsedMs:   t.GetLastUsedMs(),
		RequestInput: t.GetRequestInput(),
	})
}

// tokenPeerKey is the key a token's calls go to the State as: the
// commands it sends are kept by it. A Noise key of this form would need
// its private half; a token is known from the call's context, never from
// the key (tokenFrom).
func tokenPeerKey(id string) keywire.Key {
	var k keywire.Key
	copy(k[:], tokenKeyPrefix)
	raw, _ := hex.DecodeString(id)
	copy(k[len(tokenKeyPrefix):], raw)
	return k
}

const tokenKeyPrefix = "vandra-token\x00\x00\x00\x00"

// tokenOfKey is the id of the token whose calls go as key, if they do.
func tokenOfKey(k keywire.Key) (string, bool) {
	if string(k[:len(tokenKeyPrefix)]) != tokenKeyPrefix {
		return "", false
	}
	return hex.EncodeToString(k[len(tokenKeyPrefix) : len(tokenKeyPrefix)+tokenIDBytes]), true
}
