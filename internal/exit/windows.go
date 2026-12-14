package exit

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"sync"

	"github.com/Bowl42/vandra/internal/apppb"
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
	if w == nil || n <= 0 || n > maxWindow || len(agent) > 512 || len(provider) > 512 || len(model) > 512 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.m == nil {
		w.m = map[windowKey]int64{}
	}
	k := windowKey{agent, provider, model}
	old, ok := w.m[k]
	if old == n || !ok && len(w.m) >= maxWindows {
		return
	}
	w.m[k] = n
	w.save()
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

// SignedIn notes the account agent is signed in with on this Exit: when
// it differs from the one its windows were learned under, they are
// dropped and learned again under the new plan.
func (w *Windows) SignedIn(agent string, account *apppb.AgentAccount) {
	if w == nil {
		return
	}
	digest := AccountDigest(account)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.accounts == nil {
		w.accounts = map[string]string{}
	}
	old, ok := w.accounts[agent]
	if old == digest || !ok && len(w.accounts) >= maxAccounts {
		return
	}
	w.accounts[agent] = digest
	if ok {
		for k := range w.m {
			if k.agent == agent {
				delete(w.m, k)
			}
		}
	}
	w.save()
}

// save is called with w.mu held.
func (w *Windows) save() {
	if w.database == nil {
		return
	}
	if err := w.database.saveWindows(w.m, w.accounts); err != nil {
		slog.Error("Exit model windows not kept", "err", err)
	}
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
