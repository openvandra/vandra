package claude

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
)

// A conversation's runs are its caller's and session's alone: its key is
// its caller (a Node, or a grant's key), session, name and thread, hashed, so
// that nothing of the caller shows. The key names the folder its runs
// work in, which Claude Code names to the model, and its run's session:
// both the same across runs, restarts and Exits, so that a run started
// anew has the model read what it read before. A run of the conversation
// beside one alive, as a side request's, takes a session of its own,
// derived from the key and the history it is given, in the same folder.

// derived is a UUID derived from parts.
func derived(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	b := h.Sum(nil)[:16]
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return uuidString(hex.EncodeToString(b))
}

// runKey is the key of the conversation turn is of, for caller.
func runKey(caller app.BridgeCaller, turn *apppb.BridgeTurn) string {
	return derived("vandra engine conversation", caller.Node, caller.Session, turn.GetConversation(), bridgeconv.Thread(turn))
}

// sideSession is the session of a run of key's conversation given history
// beside one alive.
func sideSession(key, history string) string {
	return derived("vandra engine side run", key, history)
}
