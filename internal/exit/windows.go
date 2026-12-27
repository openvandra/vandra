package exit

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"math"
	"sync"

	"github.com/openvandra/vandra/internal/apppb"
)

// maxWindows bounds the model windows an Exit keeps.
const maxWindows = 256

// maxWindow bounds a window kept, in tokens.
const maxWindow = 1 << 40

// maxAccounts bounds the agents whose sign-in is remembered.
const maxAccounts = 64

type windowKey struct{ agent, provider, model string }

// Windows are the context windows of the models this Exit lends, as its
// engines reported them answering turns: learned from what they already
// say, never asked of the model's provider.
type Windows struct {
	mu sync.Mutex
	m  map[windowKey]int64
	// accounts are, by agent, a digest of the sign-in its windows were
	// learned under.
	accounts map[string]string
	database *Database
}

// Keep loads model windows and account digests from the Exit database.
func (w *Windows) Keep(db *Database) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.database = db
	w.m, w.accounts = map[windowKey]int64{}, map[string]string{}
	rows, err := db.db.Query(`SELECT agent, provider, model, tokens FROM model_windows LIMIT 256`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var k windowKey
		var n int64
		if err = rows.Scan(&k.agent, &k.provider, &k.model, &n); err != nil {
			break
		}
		w.m[k] = n
	}
	err = errors.Join(err, rows.Err(), rows.Close())
	if err != nil {
		return err
	}
	rows, err = db.db.Query(`SELECT agent,digest FROM accounts LIMIT 64`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var agent, digest string
		if err = rows.Scan(&agent, &digest); err != nil {
			break
		}
		w.accounts[agent] = digest
	}
	return errors.Join(err, rows.Err(), rows.Close())
}

// Learn keeps model's window, answered by agent with provider.
func (w *Windows) Learn(agent, provider, model string, n int64) {
	if w == nil {
		return
	}
	w.mu.Lock()
	saved := !w.learnLocked(agent, provider, model, n) || w.save()
	w.mu.Unlock()
	reportWindowSave(saved)
}

// learnLocked only changes memory. The caller holds w.mu through save.
func (w *Windows) learnLocked(agent, provider, model string, n int64) bool {
	if n <= 0 || n > maxWindow || len(agent) > 512 || len(provider) > 512 || len(model) > 512 {
		return false
	}
	if w.m == nil {
		w.m = map[windowKey]int64{}
	}
	k := windowKey{agent, provider, model}
	old, ok := w.m[k]
	if old == n || !ok && len(w.m) >= maxWindows {
		return false
	}
	w.m[k] = n
	return true
}

// AccountDigest binds local observations to the native sign-in and plan
// without putting an email or credential in the lending policy.
func AccountDigest(account *apppb.AgentAccount) string {
	if account.GetEmail() == "" && account.GetLabel() == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(account.GetLabel() + "\x00" + account.GetEmail()))
	return hex.EncodeToString(sum[:])
}

// SignedIn binds windows to the same local digest used for bridge reports.
// A changed login must invalidate its old plan before accepting new reports.
func (w *Windows) SignedIn(agent, digest string) bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	saved := true
	defer func() {
		w.mu.Unlock()
		reportWindowSave(saved)
	}()
	if w.accounts == nil {
		w.accounts = map[string]string{}
	}
	old, ok := w.accounts[agent]
	if old == digest {
		return true
	}
	if !ok && len(w.accounts) >= maxAccounts {
		return false
	}
	w.accounts[agent] = digest
	if ok {
		for k := range w.m {
			if k.agent == agent {
				delete(w.m, k)
			}
		}
	}
	saved = w.save()
	if saved {
		return true
	}
	// Retry the change on the next probe.
	if ok {
		w.accounts[agent] = old
	} else {
		delete(w.accounts, agent)
	}
	return false
}

// save is called with w.mu held.
func (w *Windows) save() bool {
	return w.database == nil || w.database.saveWindows(w.m, w.accounts) == nil
}

var windowSaveLog struct {
	sync.Mutex
	writing bool
	pending uint64
}

// Callers may hold an account lock needed for shutdown. Keep one writer
// across all windows and never hold the counter lock while logging.
func reportWindowSave(saved bool) {
	if saved {
		return
	}
	l := &windowSaveLog
	l.Lock()
	if l.writing {
		if l.pending < math.MaxUint64 {
			l.pending++
		}
		l.Unlock()
		return
	}
	l.writing = true
	l.Unlock()
	go func() {
		for count := uint64(1); count != 0; {
			slog.Error("Exit model windows not kept", "count", count)
			l.Lock()
			count, l.pending = l.pending, 0
			l.writing = count != 0
			l.Unlock()
		}
	}()
}

// of are agent's windows.
func (w *Windows) of(agent string) []*apppb.EngineWindow {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []*apppb.EngineWindow
	for k, n := range w.m {
		if k.agent == agent {
			out = append(out, &apppb.EngineWindow{Provider: k.provider, Model: k.model, Window: n})
		}
	}
	return out
}
