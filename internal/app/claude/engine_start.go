package claude

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
	"github.com/Bowl42/vandra/internal/apppb"
)

// goOn asks Claude Code on from results it took as recorded.
const goOn = "Continue from the tool results above."

// startRun starts a Claude Code for turn's conversation, of key: anew for
// its first message, else resuming a transcript written from the
// conversation so far, in the key's folder, as the key's session or, beside
// a run alive in it, a session of its own.
func (a *Agent) startRun(ctx context.Context, p *app.Provider, turn *apppb.BridgeTurn, model, key, settings string) (*run, bridgeconv.Input, error) {
	return a.launchRun(ctx, p, turn, model, key, settings, nil)
}

func (a *Agent) launchRun(ctx context.Context, p *app.Provider, turn *apppb.BridgeTurn, model, key, settings string, kept *keptRun) (*run, bridgeconv.Input, error) {
	r := &run{model: model, windows: &a.windows, settings: settings, kept: kept}
	r.retryOwner = a
	r.retryKey = derived("claude retry replay", key, providerKey(p), baseSettings(turn))
	fail := func(err error) (*run, bridgeconv.Input, error) {
		r.close()
		return nil, bridgeconv.Input{}, err
	}
	history, input, ok := r.conv.Resume(turn)
	if !ok {
		return nil, input, &bridgeconv.Refusal{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID, Msg: "the conversation does not end on a message or on the results of its last calls"}
	}
	if err := bridgeconv.Fits(bridgeconv.EstimateItems(turn.GetItems()), a.windows.Of(model)); err != nil {
		return nil, input, err
	}
	root, err := engineWorkRoot()
	if err != nil {
		return nil, input, err
	}
	a.mu.Lock()
	a.sweepEngine(root)
	if a.Engine != "" {
		err = os.MkdirAll(a.Engine, 0o700)
	}
	if err == nil && kept == nil {
		// The run's own: its system prompt.
		r.dir, err = os.MkdirTemp(a.Engine, "vandra-bridge-")
	}
	a.mu.Unlock()
	if err != nil {
		return fail(err)
	}
	r.work = filepath.Join(root, key)
	r.project = filepath.Join(a.Projects, projectFolder(r.work))
	var holdErr error
	if kept != nil {
		holdErr = a.holdKept(r)
	} else {
		holdErr = a.holdWork(r, key, bridgeconv.Digest(history))
	}
	if holdErr != nil {
		return fail(holdErr)
	}
	resumed := len(history) != 0
	native := kept != nil && kept.Ready
	r.origin = "new"
	if resumed {
		r.origin = "history"
	}
	if native {
		r.origin = "checkpoint"
		if kept.data != nil {
			r.origin = "taken_back"
		}
		r.conv = bridgeconv.Restore(kept.State)
		input, ok = r.conv.Follows(turn)
		if !ok {
			return fail(errors.New("claude: retained conversation changed"))
		}
		data := turn.GetNative().GetData()
		if kept.data != nil {
			data = kept.data
		}
		if input.Answers != nil {
			// Waiting on calls a process now ended made: their results
			// recorded after them, as a live run would have, before Claude
			// Code resumes and takes the calls for interrupted.
			foldToolResultExtras(&input, r.conv.Pending())
			data = appendResults(data, r.claude, r.work, r.conv.Pending(), input.Answers)
			if len(input.Message) == 0 {
				input = bridgeconv.Input{Message: []bridgeconv.Part{{Text: goOn}}}
			} else {
				input.Answers = nil
			}
		}
		if err := os.WriteFile(filepath.Join(r.project, r.claude+".jsonl"), data, 0o600); err != nil {
			return fail(err)
		}
		resumed = true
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
	if resumed && !native {
		o, err := a.openingFor(ctx, p, turn, model, root)
		if err != nil {
			slog.Warn("bridge opening not learned", "agent", "claude", "error", err)
		}
		transcriptModel := turn.GetModel()
		if o != nil && o.model != "" {
			transcriptModel = o.model
		}
		data := transcript(transcriptOf{history: history, session: r.claude, work: r.work, opening: o, retries: a.retryPoints(r.retryKey),
			name: engineToolName, model: transcriptModel, day: today()})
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
	env, err := providerEnv(os.Environ(), p)
	if err != nil {
		return fail(err)
	}
	// No bound of the requester's on the answer: its Claude Code assumes
	// one for a model it knows only by name, as "opus", where this Claude
	// Code knows the model's own, as a session of its own would use.
	env = append(settingsEnv(env), engineVars...)
	// Its own temporary files, the images it is given among them, which it
	// names to the model by their paths, in the key's folder: named alike
	// for each run of the key's session, and removed with its runs.
	env = append(env, "CLAUDE_CODE_TMPDIR="+r.work)
	// Reconstructed runs use the caller's history. Native runs keep their own
	// session and image-source notes, so subsequent resumes preserve them.
	args := engineArgs(p, turn, model, system, appended, r.claude, resumed, nil)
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
func (a *Agent) holdWork(r *run, key, history string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.engineFolders == nil {
		a.engineFolders, a.engineSessions = map[string]int{}, map[string]bool{}
	}
	project := filepath.Base(r.project)
	if a.engineFolders[project] == 0 {
		for _, dir := range []string{r.work, r.project} {
			// Nothing a process that ended without closing its runs left.
			if err := os.RemoveAll(dir); err != nil {
				return err
			}
		}
		if _, err := engineWork(filepath.Dir(r.work), key); err != nil {
			return err
		}
		if a.Engine != "" {
			physical := filepath.Join(a.Engine, "projects", project)
			if err := os.MkdirAll(physical, 0o700); err != nil {
				return err
			}
			if err := os.MkdirAll(a.Projects, 0o700); err != nil {
				return err
			}
			if err := os.Symlink(physical, r.project); err != nil {
				return err
			}
		} else if err := os.MkdirAll(r.project, 0o700); err != nil {
			return err
		}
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
	r.cleanup = func() { a.releaseWork(r) }
	return nil
}

// releaseWork lets go of what holdWork held for r, removing what r left in
// the key's folder and project folder, and both with the last run in them.
func (a *Agent) releaseWork(r *run) {
	a.mu.Lock()
	defer a.mu.Unlock()
	project := filepath.Base(r.project)
	_ = os.Remove(filepath.Join(a.Engine, "retry-replay", r.retryKey+".json"))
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
		if a.Engine != "" {
			_ = os.RemoveAll(filepath.Join(a.Engine, "projects", project))
			_ = os.Remove(filepath.Join(a.Engine, "projects"))
		}
		_ = os.RemoveAll(r.project)
		_ = os.RemoveAll(r.work)
	}
	if a.Engine != "" {
		_ = os.Remove(a.Engine) // Only once empty.
	}
}

// sweepEngine removes, once, what a process that ended without closing
// its runs left: their own folders, and their project folders among the
// user's, which hold the conversations they were given.
func (a *Agent) sweepEngine(root string) {
	if a.engineSwept {
		return
	}
	a.engineSwept = true
	if a.Engine != "" {
		_ = os.RemoveAll(filepath.Join(a.Engine, "projects"))
		_ = os.RemoveAll(filepath.Join(a.Engine, "retry-replay"))
	}
	if a.Engine != "" {
		if left, err := filepath.Glob(filepath.Join(a.Engine, "vandra-bridge-*")); err == nil {
			for _, dir := range left {
				_ = os.RemoveAll(dir)
			}
		}
	}
	prefix := projectFolder(root) + "-"
	if entries, err := os.ReadDir(a.Projects); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), prefix) || e.Type()&fs.ModeSymlink != 0 && (strings.HasPrefix(e.Name(), projectFolder(a.Engine)) || a.keptRoot != "" && strings.HasPrefix(e.Name(), projectFolder(a.keptRoot))) {
				_ = os.RemoveAll(filepath.Join(a.Projects, e.Name()))
			}
		}
	}
}
