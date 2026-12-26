package claude

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
)

// goOn asks Claude Code on from results it took as recorded.
const goOn = "Continue from the tool results above."

type launchFunc func(*keptRun, *sideFork) (*run, bridgeconv.Input, error)

// Learn the private environment before claiming or replacing a checkpoint.
// Even a fallback to rebuilding history uses the same opening.
func (a *Agent) prepareLaunch(ctx context.Context, p *app.Provider, turn *apppb.BridgeTurn, model, key, settings string) (launchFunc, error) {
	if err := bridgeconv.Fits(bridgeconv.EstimateItems(turn.GetItems()), a.windows.Of(model)); err != nil {
		return nil, err
	}
	root, err := engineRoot(a.Engine)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.sweepEngine(root)
	a.mu.Unlock()
	o, err := a.openingFor(ctx, p, turn, model, root)
	if err != nil {
		return nil, err
	}
	return func(kept *keptRun, fork *sideFork) (*run, bridgeconv.Input, error) {
		return a.launchRun(ctx, p, turn, model, key, settings, root, o, kept, fork)
	}, nil
}

func (a *Agent) launchRun(ctx context.Context, p *app.Provider, turn *apppb.BridgeTurn, model, key, settings, root string, o *opening, kept *keptRun, fork *sideFork) (*run, bridgeconv.Input, error) {
	r := &run{model: model, windows: &a.windows, settings: settings, kept: kept}
	if kept != nil && kept.data != nil {
		defer clear(kept.data)
	}
	if a.EngineOnly {
		// An Exit's runs leave no process records: removed as each ends.
		r.sessions = a.Sessions
	}
	r.retryOwner = a
	if fork != nil {
		r.forkKeptID = fork.keptID
		defer fork.clear()
		r.cleanup = func() { a.releaseKeptRef(fork.keptID) }
	} else {
		r.retryKey = derived("claude retry replay", key, providerKey(p), baseSettings(turn))
	}
	fail := func(err error) (*run, bridgeconv.Input, error) {
		r.close()
		return nil, bridgeconv.Input{}, err
	}
	history, input, ok := r.conv.Resume(turn)
	if !ok {
		return fail(&bridgeconv.Refusal{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID, Msg: "the conversation does not end on a message or on the results of its last calls"})
	}
	a.mu.Lock()
	workRoot := filepath.Join(root, "work")
	err := os.MkdirAll(workRoot, 0700)
	if err == nil && kept == nil {
		// The run's own: its system prompt.
		r.dir, err = os.MkdirTemp(root, "vandra-bridge-")
	}
	a.mu.Unlock()
	if err != nil {
		return fail(err)
	}
	r.work = filepath.Join(workRoot, key)
	r.project = filepath.Join(a.Projects, projectFolder(r.work))
	var holdErr error
	switch {
	case fork != nil:
		a.holdFork(r, fork)
	case kept != nil:
		holdErr = a.holdKept(r)
	default:
		holdErr = a.holdWork(r, root, key, bridgeconv.Digest(history))
	}
	if holdErr != nil {
		return fail(holdErr)
	}
	var data []byte
	r.origin = "new"
	if len(history) != 0 {
		r.origin = "history"
	}
	if kept != nil && kept.Ready {
		prefix := turn.GetNative().GetData()
		if kept.data != nil {
			prefix = kept.data
			kept.data = nil
		}
		// Rebuild older checkpoints with a visible host environment
		// from the request instead of rewriting the signed transcript.
		data = o.resumeEnvironment(prefix, r.claude, r.work)
		if len(data) > len(prefix) {
			defer clear(data) // Our copy, never the requester's prefix.
		}
	}
	native := fork != nil || data != nil
	var seed string
	if fork != nil {
		r.origin = "forked"
		r.conv = bridgeconv.Restore(fork.state)
		input, ok = r.conv.Follows(turn)
		if !ok || input.Answers != nil {
			return fail(errors.New("claude: cannot fork at this stop"))
		}
		// Let Claude Code fork an unmodified, verified prefix. Keep the seed
		// under the retained project so startup removes it after a crash.
		seed = r.forkSeed()
		err = os.WriteFile(seed, fork.data, 0o600)
		fork.clear()
		if err != nil {
			return fail(err)
		}
	} else if native {
		r.origin = "checkpoint"
		if kept.origin != "" {
			r.origin = kept.origin
		}
		r.conv = bridgeconv.Restore(kept.State)
		input, ok = r.conv.Follows(turn)
		if !ok {
			return fail(errors.New("claude: retained conversation changed"))
		}
		if len(data) <= maxNative {
			r.points = []point{{state: kept.State, settings: kept.Settings, size: len(data), digest: sha256.Sum256(data)}}
		}
		if input.Answers != nil {
			// Waiting on calls a process now ended made: their results
			// recorded after them, as a live run would have, before Claude
			// Code resumes and takes the calls for interrupted.
			foldToolResultExtras(&input, r.conv.Pending())
			data = appendResults(data, r.claude, r.work, r.conv.Pending(), input.Answers)
			defer clear(data)
			if len(input.Message) == 0 {
				input = bridgeconv.Input{Message: []bridgeconv.Part{{Text: goOn}}}
			} else {
				input.Answers = nil
			}
		}
		if err := os.WriteFile(filepath.Join(r.project, r.claude+".jsonl"), data, 0o600); err != nil {
			return fail(err)
		}
	}
	if input.Answers != nil && !native {
		// Results of calls this run did not make: Claude Code takes them
		// only as recorded, and is asked on from there by a message.
		foldToolResultExtras(&input, r.conv.Pending())
		for _, id := range r.conv.Pending() {
			ans := input.Answers[id]
			history = append(history, &apppb.BridgeItem{Kind: &apppb.BridgeItem_Result{Result: &apppb.BridgeToolResult{CallId: id, Text: ans.Text, Images: ans.Images, Error: ans.Failed}}})
		}
		if len(input.Message) == 0 {
			input = bridgeconv.Input{Message: []bridgeconv.Part{{Text: goOn}}}
		} else {
			input.Answers = nil
		}
	}
	if !native {
		transcriptModel := turn.GetModel()
		if o.model != "" {
			transcriptModel = o.model
		}
		data := transcript(transcriptOf{history: history, session: r.claude, work: r.work, opening: o, retries: a.retryPoints(r.retryKey),
			name: engineToolName, model: transcriptModel, day: today()})
		defer clear(data)
		if err := os.WriteFile(filepath.Join(r.project, r.claude+".jsonl"), data, 0o600); err != nil {
			return fail(err)
		}
	}
	body, appended := engineSystem(turn.GetSystem())
	system := filepath.Join(r.dir, ".system")
	if err := os.WriteFile(system, []byte(body), 0o600); err != nil {
		return fail(err)
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	socket, err := a.socket("bridge/" + hex.EncodeToString(b))
	if err != nil {
		return fail(err)
	}
	r.offers(turn)
	env, err := providerEnv(settingsEnv(os.Environ()), p)
	if err != nil {
		return fail(err)
	}
	// No bound of the requester's on the answer: its Claude Code assumes
	// one for a model it knows only by name, as "opus", where this Claude
	// Code knows the model's own, as a session of its own would use.
	env = engineEnv(env, r.work)
	args := engineArgs(p, turn, model, system, appended, r.claude, true, seed, nil)
	if kept == nil {
		args = append(args, "--no-session-persistence")
	}
	proc, err := start(ctx, nil, socket, a.Command, args, env, r.work, r.offered, true)
	if err != nil {
		return fail(err)
	}
	r.p = proc
	r.frames, _, _, r.stopListening = proc.listen()
	runCtx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	r.stopServing = proc.serve(runCtx, &engineOutput{r: r}, nil)
	return r, input, nil
}

// holdWork holds for r the key's folder, made anew for the first run in
// it, with its project folder among the user's, and a session: the key's,
// or beside a run alive in it, one of the history given, digested.
func (a *Agent) holdWork(r *run, root, key, history string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.engineFolders == nil {
		a.engineFolders, a.engineSessions = map[string]int{}, map[string]bool{}
	}
	project := filepath.Base(r.project)
	if a.engineFolders[project] == 0 {
		if err := removeProjectLink(r.project, root); err != nil {
			return err
		}
		if _, err := engineWork(filepath.Dir(r.work), key); err != nil {
			return err
		}
		physical := filepath.Join(root, "projects", project)
		linked := false
		defer func() {
			if !linked {
				_ = os.RemoveAll(r.work)
				_ = os.RemoveAll(physical)
			}
		}()
		if err := os.MkdirAll(physical, 0o700); err != nil {
			return err
		}
		if err := os.MkdirAll(a.Projects, 0o700); err != nil {
			return err
		}
		if err := os.Symlink(physical, r.project); err != nil {
			return err
		}
		linked = true
	}
	session := key
	if a.engineSessions[session] {
		session = sideSession(key, history)
	}
	if a.engineSessions[session] {
		session = newID()
	}
	a.engineFolders[project]++
	a.engineSessions[session] = true
	r.claude = session
	r.cleanup = func() { a.releaseWork(r, root) }
	return nil
}

// releaseWork lets go of what holdWork held for r, removing what r left in
// the key's folder and project folder, and both with the last run in them.
func (a *Agent) releaseWork(r *run, root string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	project := filepath.Base(r.project)
	delete(a.engineSessions, r.claude)
	if a.engineFolders[project]--; a.engineFolders[project] > 0 {
		_ = os.Remove(filepath.Join(r.project, r.claude+".jsonl"))
		_ = os.RemoveAll(filepath.Join(r.project, r.claude))
		if tmp, err := filepath.Glob(filepath.Join(r.work, "claude-*", "*", r.claude)); err == nil {
			for _, dir := range tmp {
				_ = os.RemoveAll(dir)
			}
		}
	} else {
		delete(a.engineFolders, project)
		_ = os.RemoveAll(filepath.Join(root, "projects", project))
		_ = os.Remove(filepath.Join(root, "projects"))
		_ = os.RemoveAll(r.project)
		_ = os.RemoveAll(r.work)
	}
	_ = os.Remove(root) // Only once empty.
}

// sweepEngine removes, once, what a process that ended without closing
// its runs left: their own folders, and their project folders among the
// user's, which hold the conversations they were given.
func (a *Agent) sweepEngine(root string) {
	if a.engineSwept {
		return
	}
	a.engineSwept = true
	for _, name := range []string{"projects", "retry-replay", "work"} {
		_ = os.RemoveAll(filepath.Join(root, name))
	}
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "vandra-bridge-") || strings.HasPrefix(e.Name(), "vandra-prime-") || strings.HasPrefix(e.Name(), probePrefix) {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
	entries, _ = os.ReadDir(a.Projects)
	for _, e := range entries {
		if e.Type()&fs.ModeSymlink != 0 {
			link := filepath.Join(a.Projects, e.Name())
			// Earlier runs could leave dangling targets under the original spelling.
			if errors.Is(removeProjectLink(link, root), fs.ErrExist) && filepath.IsAbs(a.Engine) && a.Engine != root {
				_ = removeProjectLink(link, filepath.Clean(a.Engine))
			}
		}
	}
}

func removeProjectLink(path, root string) error {
	target, err := os.Readlink(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !strings.HasPrefix(filepath.Clean(target), root+string(filepath.Separator)) {
		return fs.ErrExist
	}
	return os.Remove(path)
}
