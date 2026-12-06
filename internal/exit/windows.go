package exit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/Bowl42/vandra/internal/apppb"
)

// maxWindows bounds the model windows an Exit keeps.
const maxWindows = 256

// maxWindow bounds a window kept, in tokens.
const maxWindow = 1 << 40

// maxWindowsFile bounds the file the windows are kept in.
const maxWindowsFile = 1 << 20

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
	// path, when set, is the file they are kept in across restarts.
	path string
}

type windowRecord struct {
	Agent    string `json:"agent"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model"`
	Window   int64  `json:"window"`
}
type windowsFile struct {
	Windows  []windowRecord    `json:"windows"`
	Accounts map[string]string `json:"accounts,omitempty"`
}

// Keep keeps w in the file at path from now on, starting from what it
// holds. A file that cannot be read is ignored: the windows are learned
// again as the engines answer.
func (w *Windows) Keep(path string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.path = path
	w.m, w.accounts = map[windowKey]int64{}, map[string]string{}
	f, err := readWindows(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("Exit model windows not read; learning them again", "err", err)
		}
		return
	}
	for _, r := range f.Windows {
		if r.Agent == "" || r.Window <= 0 || r.Window > maxWindow || len(w.m) >= maxWindows {
			continue
		}
		w.m[windowKey{r.Agent, r.Provider, r.Model}] = r.Window
	}
	for agent, digest := range f.Accounts {
		if len(w.accounts) < maxAccounts {
			w.accounts[agent] = digest
		}
	}
}

func readWindows(path string) (windowsFile, error) {
	var f windowsFile
	file, err := os.Open(path)
	if err != nil {
		return f, err
	}
	defer func() { _ = file.Close() }()
	b, err := io.ReadAll(io.LimitReader(file, maxWindowsFile+1))
	if err != nil {
		return f, err
	}
	if len(b) > maxWindowsFile {
		return f, errors.New("exit model windows file is too large")
	}
	return f, json.Unmarshal(b, &f)
}

// Learn keeps model's window, answered by agent with provider.
func (w *Windows) Learn(agent, provider, model string, n int64) {
	if w == nil || n <= 0 || n > maxWindow {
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

// SignedIn notes the account agent is signed in with on this Exit: when
// it differs from the one its windows were learned under, they are
// dropped and learned again under the new plan.
func (w *Windows) SignedIn(agent string, account *apppb.AgentAccount) {
	if w == nil {
		return
	}
	sum := sha256.Sum256([]byte(account.GetLabel() + "\x00" + account.GetEmail()))
	digest := hex.EncodeToString(sum[:])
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

// save writes w to its file, if it has one; called with w.mu held.
func (w *Windows) save() {
	if w.path == "" {
		return
	}
	f := windowsFile{Windows: make([]windowRecord, 0, len(w.m)), Accounts: w.accounts}
	for k, n := range w.m {
		f.Windows = append(f.Windows, windowRecord{Agent: k.agent, Provider: k.provider, Model: k.model, Window: n})
	}
	if err := writeAtomic(w.path, f); err != nil {
		slog.Warn("Exit model windows not kept", "err", err)
	}
}

func writeAtomic(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".windows-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	defer func() { _ = file.Close() }()
	if _, err = file.Write(b); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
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
