package app

import (
	"encoding/hex"
	"slices"
	"strconv"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
)

// maxCursorNodes bounds the Nodes one events cursor holds a place for.
const maxCursorNodes = 64

// eventCursor is a reader's place in each Node's events feed, as the API
// gives it:
//
//	<node id>:<feed epoch>.<seq>,<node id>:<feed epoch>.<seq>,…
//
// A Node it holds no place for is read from its feed's start.
type eventCursor map[keywire.NodeID]state.FeedCursor

func (c eventCursor) of(node keywire.NodeID) *state.FeedCursor {
	if at, ok := c[node]; ok {
		return &at
	}
	return nil
}

func (c eventCursor) set(node keywire.NodeID, at state.FeedCursor) { c[node] = at }

func (c eventCursor) clone() eventCursor {
	out := make(eventCursor, len(c))
	for n, at := range c {
		out[n] = at
	}
	return out
}

func (c eventCursor) String() string {
	parts := make([]string, 0, len(c))
	for n, at := range c {
		parts = append(parts, uri.ID(n).String()+":"+hex.EncodeToString(at.Epoch[:])+"."+strconv.FormatUint(at.Seq, 10))
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}

// parseEventCursor is the cursor s, empty for none.
func parseEventCursor(s string) (eventCursor, bool) {
	c := eventCursor{}
	if s == "" {
		return c, true
	}
	parts := strings.Split(s, ",")
	if len(parts) > maxCursorNodes {
		return nil, false
	}
	for _, p := range parts {
		node, place, ok := strings.Cut(p, ":")
		epoch, seq, ok2 := strings.Cut(place, ".")
		n, err := uri.ParseID(node)
		e, err2 := hex.DecodeString(epoch)
		q, err3 := strconv.ParseUint(seq, 10, 64)
		if !ok || !ok2 || err != nil || err2 != nil || err3 != nil || len(e) != 16 {
			return nil, false
		}
		c[keywire.NodeID(n)] = state.FeedCursor{Epoch: [16]byte(e), Seq: q}
	}
	return c, true
}
