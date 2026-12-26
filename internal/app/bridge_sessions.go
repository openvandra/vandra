package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
)

// sessionKeyPrefix starts a bridge key given to one session: the session's
// id, then a MAC of it under the bridge's own key, so that the session is
// known from the key alone and no session can show another's.
const sessionKeyPrefix = "vs-"

// sessionKeys is the folder of Secrets holding the keys given to sessions.
const sessionKeys = "sessions"

func sessionMAC(secret []byte, session string) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte("vandra bridge session\x00" + session))
	return hex.EncodeToString(m.Sum(nil))
}

// sessionBridgeKey is the file holding session's key to bridge p, written
// if it is not yet.
func (a *App) sessionBridgeKey(p *apppb.Provider, session string) (string, error) {
	a.sessionKeysMu.Lock()
	defer a.sessionKeysMu.Unlock()
	id := p.GetId()
	secret, err := os.ReadFile(a.keyFile(p))
	if err != nil {
		return "", err
	}
	dir := filepath.Join(a.Secrets, sessionKeys)
	path := filepath.Join(dir, session+"."+id)
	key := sessionKeyPrefix + session + "." + sessionMAC(secret, session)
	if b, err := os.ReadFile(path); err == nil && string(b) == key {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return path, writeFile(dir, path, []byte(key))
}

// forgetSessionKeys removes the keys session was given.
func (a *App) forgetSessionKeys(session string) {
	if a.Secrets == "" {
		return
	}
	paths, _ := filepath.Glob(filepath.Join(a.Secrets, sessionKeys, session+".*"))
	for _, p := range paths {
		_ = os.Remove(p)
	}
}

// bridgeCaller tells who shows r to bridge p: one of this Node's sessions
// by the key it was given, or, by the bridge's own key, a caller outside
// any session, session "". ok is false for neither.
func (a *App) bridgeCaller(p *apppb.Provider, r *http.Request) (session string, ok bool) {
	secret, err := os.ReadFile(a.keyFile(p))
	if err != nil || len(secret) == 0 {
		return "", false
	}
	got := r.Header.Get("x-api-key")
	if v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); got == "" && ok {
		got = v
	}
	if rest, ok := strings.CutPrefix(got, sessionKeyPrefix); ok {
		s, mac, _ := strings.Cut(rest, ".")
		if _, err := uri.ParseID(s); err != nil {
			return "", false
		}
		return s, subtle.ConstantTimeCompare([]byte(mac), []byte(sessionMAC(secret, s))) == 1
	}
	return "", subtle.ConstantTimeCompare([]byte(got), secret) == 1
}

// learnBridgeWindow keeps the context window bridge id's engine said
// model has, for the agents using the bridge with it to compact within.
func (a *App) learnBridgeWindow(id, model string, n int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.bridgeWindows == nil {
		a.bridgeWindows = map[string]int64{}
	}
	// Under the model, and as the bridge's latest, for a session that
	// picked none and so asks for whatever the agent defaults to.
	for _, k := range []string{id + "\x00" + model, id + "\x00"} {
		if _, ok := a.bridgeWindows[k]; ok || len(a.bridgeWindows) < 2*maxProviders {
			a.bridgeWindows[k] = n
		}
	}
}

// bridgeWindow is the context window bridge id's engine said model has,
// for "" the latest it said; 0 if not known.
func (a *App) bridgeWindow(id, model string) int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.bridgeWindows[id+"\x00"+model]
}
