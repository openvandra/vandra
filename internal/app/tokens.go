package app

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"slices"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// tokens is the devices' view of the tokens; tokenHashes, declared
	// nowhere, is the Node's alone.
	tokens       = "tokens"
	tokenHashes  = "token-hashes"
	maxTokens    = 1000
	maxTokenAge  = 366 * 24 * time.Hour
	maxTokenName = 100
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
	}
	if err := a.checkTokenScope(c.Tx, m.GetScope()); err != nil {
		return err
	}
	if _, ok, err := c.Tx.Get(tokens, m.GetId()); err != nil || ok {
		if ok {
			return invalid("a token has this id")
		}
		return err
	}
	kept, err := a.pruneTokens(c.Tx, now)
	if err != nil {
		return err
	}
	if len(kept) >= maxTokens {
		return &state.Rejection{Code: "full", Message: "this Node keeps at most 1000 tokens: revoke one first"}
	}
	t := &apppb.Token{Id: m.GetId(), Name: m.GetName(), Scope: m.GetScope(), Level: m.GetLevel(),
		CreatedMs: now.UnixMilli(), ExpiresMs: m.GetExpiresMs(), CreatedBy: c.Peer.Key.String()}
	if err := c.Tx.Put(tokenHashes, t.GetId(), m.GetHash()); err != nil {
		return err
	}
	if err := putMessage(c.Tx, tokens, t.GetId(), t); err != nil {
		return err
	}
	if err := saveIDs(c.Tx, tokens, append(kept, t.GetId())); err != nil {
		return err
	}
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
		return kept, saveIDs(tx, tokens, kept)
	}
	return kept, nil
}

// checkTokenScope refuses a scope that is not one of tokens.proto's, or
// names a session this Node does not have or a directory not absolute.
func (a *App) checkTokenScope(tx state.Tx, s *apppb.TokenScope) error {
	switch k := s.GetKind().(type) {
	case *apppb.TokenScope_Network, *apppb.TokenScope_Node:
		return nil
	case *apppb.TokenScope_Project:
		if !cleanAbs(k.Project) {
			return invalid("a project is an absolute, clean directory")
		}
		// Sessions keep their directories with links resolved.
		k.Project = realDir(k.Project)
		return nil
	case *apppb.TokenScope_Session:
		if !validID(k.Session) {
			return invalid("invalid session id")
		}
		if _, ok, err := tx.Get(sessions, k.Session); err != nil || !ok {
			if err == nil {
				return &state.Rejection{Code: "not_found", Message: "no such session on this Node"}
			}
			return err
		}
		return nil
	}
	return invalid("a token needs a scope")
}

// revokeToken ends a token at once: its hash goes, so no call proves it
// again, and the calls and streams it has open end.
func (a *App) revokeToken(ctx context.Context, c state.Call) error {
	var m apppb.RevokeToken
	if proto.Unmarshal(c.Payload, &m) != nil || !validTokenID(m.GetId()) {
		return invalid("malformed payload")
	}
	if err := c.Tx.Delete(tokenHashes, m.GetId()); err != nil {
		return err
	}
	if err := c.Tx.Delete(tokens, m.GetId()); err != nil {
		return err
	}
	kept, err := ids(c.Tx, tokens)
	if err != nil {
		return err
	}
	if err := saveIDs(c.Tx, tokens, slices.DeleteFunc(kept, func(id string) bool { return id == m.GetId() })); err != nil {
		return err
	}
	a.tokenCalls.end(m.GetId())
	return nil
}

// liveToken is the token presented as token, if it is one this Node keeps,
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

// keptToken is token id as kept now, if it is kept, unexpired, and the
// device that made it is still the Network's: a token ends with its
// device, asked of the roster each time, so a Node that was down when
// the device went ends it too.
func (a *App) keptToken(ctx context.Context, id string) (*apppb.Token, bool) {
	row, ok, err := a.srv.Get(ctx, tokens, id)
	if err != nil || !ok {
		return nil, false
	}
	t := &apppb.Token{}
	if proto.Unmarshal(row.Data, t) != nil || time.Now().UnixMilli() >= t.GetExpiresMs() {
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
// has left the Network.
func (a *App) revokeTokensOf(tx state.Tx, key string) error {
	kept, err := ids(tx, tokens)
	if err != nil {
		return err
	}
	left := kept[:0:0]
	for _, id := range kept {
		b, ok, err := tx.Get(tokens, id)
		if err != nil {
			return err
		}
		t := &apppb.Token{}
		if !ok || proto.Unmarshal(b, t) != nil || t.GetCreatedBy() != key {
			left = append(left, id)
			continue
		}
		if err := tx.Delete(tokens, id); err != nil {
			return err
		}
		if err := tx.Delete(tokenHashes, id); err != nil {
			return err
		}
		a.tokenCalls.end(id)
	}
	if len(left) == len(kept) {
		return nil
	}
	return saveIDs(tx, tokens, left)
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
