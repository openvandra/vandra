package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// Codex may keep a loaded thread's provider through any resume; the session
// then hands off to a fresh thread on the requested provider instead of
// forking, so prior conversation history and old credentials stay isolated.
func TestAThreadHeldWithAnotherProviderHandsOffToAFreshThread(t *testing.T) {
	a, s := newServer(t)
	s.held = "vandra-gone"
	bound := session
	bound.Native = "thr-old"
	r := &recorder{}
	if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.threadMethods, "thread/fork") {
		t.Fatalf("unexpected thread/fork on provider switch: %v", s.threadMethods)
	}
	lastMethod := s.threadMethods[len(s.threadMethods)-1]
	lastParams := s.threads[len(s.threads)-1]
	if lastMethod != "thread/start" {
		t.Fatalf("expected thread/start, got %q", lastMethod)
	}
	if _, hasThreadID := lastParams["threadId"]; hasThreadID {
		t.Fatalf("fresh handoff thread/start must not reference previous threadId: %v", lastParams)
	}
	if !slices.Equal(r.handoffs, []string{"thr-1"}) || !slices.Equal(r.bound, []string{"thr-1"}) {
		t.Fatalf("handoffs %v, bound %v", r.handoffs, r.bound)
	}
	if got := s.turns[0]["threadId"]; got != "thr-1" {
		t.Fatalf("turn ran on %v", got)
	}
}

// An active thread on a provider from Codex's settings may belong to
// another client, even when this session requests a Vandra provider.
func TestActiveThreadOnAnotherClientsProviderIsNotInterrupted(t *testing.T) {
	a, s := newServer(t)
	s.held = "openai"
	s.active = "turn-owned-elsewhere"
	bound := session
	bound.Native = "thr-old"
	bound.Provider = &app.Provider{ID: "test", BaseURL: "https://example.invalid", SecretFile: "/synthetic/key"}
	err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{})
	if err == nil || !strings.Contains(err.Error(), "another client may have it open") {
		t.Fatalf("got %v", err)
	}
	for _, method := range methodsAfter(s, 0) {
		if method == "turn/interrupt" || method == "thread/fork" || method == "thread/start" || method == "turn/start" {
			t.Fatalf("sent %s to another client's thread", method)
		}
	}
}

// A turn left running in a thread, active or past an error, is ended before
// the session goes on, in that thread or in a fresh one of another provider,
// if it is the session's; another client's is neither interrupted nor left
// running behind the session. At systemError a turn interrupted is known to
// be over only by the time it completed at.
func TestATurnLeftRunningIsEndedOnlyIfTheSessionsOwn(t *testing.T) {
	poll := pollInterval
	pollInterval = 10 * time.Millisecond
	t.Cleanup(func() { pollInterval = poll })
	for name, tc := range map[string]struct {
		errored, masked bool
		// active is running, last the status of one that is not, timed
		// that it has the time it completed at; own has it be the session's.
		active bool
		last   string
		timed  bool
		own    bool
		// asks is how many times app-server is asked to end it, goes on
		// whether the session then does.
		asks   int
		goesOn bool
	}{
		"active, own":                                    {active: true, own: true, asks: 1, goesOn: true},
		"active, another's":                              {active: true},
		"at an error, own listed in progress":            {errored: true, active: true, own: true, asks: 2, goesOn: true},
		"at an error, own listed interrupted":            {errored: true, masked: true, active: true, own: true, asks: 2, goesOn: true},
		"at an error, another's listed in progress":      {errored: true, active: true},
		"at an error, another's listed interrupted":      {errored: true, masked: true, active: true},
		"at an error, another's of an unknown status":    {errored: true, last: "synthetic"},
		"at an error, another's failed":                  {errored: true, last: "failed", goesOn: true},
		"at an error, another's completed":               {errored: true, last: "completed", goesOn: true},
		"at an error, no turn":                           {errored: true, goesOn: true},
		"at an error, own interrupted and since at rest": {errored: true, last: "interrupted", own: true, asks: 1, goesOn: true},
		"at an error, another's interrupted, no time":    {errored: true, last: "interrupted"},
		"at an error, another's interrupted at a time":   {errored: true, last: "interrupted", timed: true, goesOn: true},
		"at an error, own interrupted at a time":         {errored: true, last: "interrupted", timed: true, own: true, goesOn: true},
	} {
		for _, switches := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, switching provider %v", name, switches), func(t *testing.T) {
				a, s := newServer(t)
				// The turn ends without a word: a thread not resumed on this
				// connection tells it of none.
				s.errored, s.masked, s.ends = tc.errored, tc.masked, tc.asks
				if tc.active {
					s.active = "turn-old"
				} else if tc.last != "" {
					s.last = map[string]any{"id": "turn-old", "status": tc.last}
					if tc.timed {
						s.last["completedAt"] = 1
					}
				}
				if tc.own {
					s.clients = map[string]any{"turn-old": "s/1"}
				}
				bound := session
				bound.Native, bound.Turn = "thr-old", "s/2"
				if switches {
					bound.Provider = &app.Provider{ID: "test", BaseURL: "https://example.invalid", SecretFile: "/synthetic/key"}
				}
				r := &recorder{}
				err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r)
				sent := methodsAfter(s, 0)
				s.mu.Lock()
				asked := len(s.interrupts)
				s.mu.Unlock()
				if asked != tc.asks {
					t.Fatalf("asked %d times to end it, sent %v", asked, sent)
				}
				if !tc.goesOn {
					if !errors.Is(err, errBusy) || slices.Contains(sent, "thread/start") || slices.Contains(sent, "turn/start") || slices.Contains(sent, "thread/unsubscribe") {
						t.Fatalf("ended %v, sent %v", err, sent)
					}
					return
				}
				if err != nil || slices.Contains(sent, "thread/fork") || slices.Contains(sent, "thread/start") != switches || (len(r.handoffs) == 1) != switches {
					t.Fatalf("ended %v, sent %v, handed off %v", err, sent, r.handoffs)
				}
				next := "turn/start"
				if switches {
					next = "thread/start"
				}
				if ended := slices.Index(sent, "turn/interrupt"); ended > slices.Index(sent, next) {
					t.Fatalf("went on before the turn was ended: %v", sent)
				}
			})
		}
	}
}

// A thread's provider names the Vandra provider it went through, so that
// what it used is priced as that provider is; one of Codex's own names
// none.
func TestAThreadsProviderNamesTheVandraProvider(t *testing.T) {
	id := providerID(&app.Provider{ID: "p1", BaseURL: "https://relay.example/v1", SecretFile: "/k"})
	for provider, want := range map[string]string{id: "p1", "openai": "", "my-relay": "", "vandra-p1": "", "vandra-p1-xyz": ""} {
		if got := throughOf(provider); got != want {
			t.Errorf("throughOf(%q) = %q, want %q", provider, got, want)
		}
	}
}

// Switching across openai <-> custom A <-> custom B hands off to a fresh
// thread/start on every provider change without leaking prior thread ids,
// conversation history, or credentials, while preserving dynamicTools and
// keeping same-provider turns on the current thread.
func TestProviderSwitchHandoffAllDirectionsAndPrivacy(t *testing.T) {
	a, s := newServer(t)
	provA := &app.Provider{ID: "provA", Name: "Relay A", BaseURL: "https://a.example.invalid/v1", SecretFile: "/synthetic/secret-a"}
	provB := &app.Provider{ID: "provB", Name: "Relay B", BaseURL: "https://b.example.invalid/v1", SecretFile: "/synthetic/secret-b"}
	idA, idB := providerID(provA), providerID(provB)

	// Track which provider owns each thread on the fake Codex app-server.
	owners := map[string]string{}
	s.onResume = func(p map[string]any) *rpcError {
		tid, _ := p["threadId"].(string)
		req, _ := p["modelProvider"].(string)
		owner := owners[tid]
		if owner == "" || owner == req {
			return nil
		}
		if strings.HasPrefix(owner, providerPrefix) {
			return &rpcError{
				Code:    -32600,
				Message: "provider not configured",
				Data:    []byte(`{"type":"modelProviderNotConfigured","modelProvider":"` + owner + `"}`),
			}
		}
		return &rpcError{
			Code:    -32600,
			Message: "failed to load configuration: Cannot change this thread's model provider from `" + owner + "` to `" + req + "` on resume.",
		}
	}

	cur := session
	cur.Tools = []app.Tool{{Name: "echo", Description: "synthetic tool", Schema: json.RawMessage(`{"type":"object"}`)}}

	// 1. Initial turn on Codex's own provider (openai).
	r0 := &recorder{}
	if err := a.Turn(ctx(t), cur, app.Prompt{Text: "hi"}, r0); err != nil {
		t.Fatal(err)
	}
	if len(r0.bound) != 1 || len(r0.handoffs) != 0 {
		t.Fatalf("initial bind: bound=%v handoffs=%v", r0.bound, r0.handoffs)
	}
	cur.Native = r0.bound[0]
	owners[cur.Native] = "openai"

	// 2. Same-provider follow-up stays on the same thread without handoff.
	rSame := &recorder{}
	if err := a.Turn(ctx(t), cur, app.Prompt{Text: "hi"}, rSame); err != nil {
		t.Fatal(err)
	}
	if len(rSame.bound) != 0 || len(rSame.handoffs) != 0 {
		t.Fatalf("same-provider turn unexpectedly rebound: bound=%v handoffs=%v", rSame.bound, rSame.handoffs)
	}

	steps := []struct {
		name          string
		provider      *app.Provider
		wantOwner     string
		forbidSubstrs []string
	}{
		{
			name:          "openai-to-customA",
			provider:      provA,
			wantOwner:     idA,
			forbidSubstrs: []string{cur.Native, "secret-b", "b.example.invalid"},
		},
		{
			name:          "customA-to-customB",
			provider:      provB,
			wantOwner:     idB,
			forbidSubstrs: []string{idA, "secret-a", "a.example.invalid"},
		},
		{
			name:          "customB-to-openai",
			provider:      nil,
			wantOwner:     "openai",
			forbidSubstrs: []string{idB, "secret-b", "b.example.invalid", idA, "secret-a"},
		},
		{
			name:          "openai-back-to-customA",
			provider:      provA,
			wantOwner:     idA,
			forbidSubstrs: []string{idB, "secret-b", "b.example.invalid"},
		},
	}

	for _, st := range steps {
		t.Run(st.name, func(t *testing.T) {
			prev := cur.Native
			cur.Provider = st.provider
			turnsBefore := len(s.turns)
			r := &recorder{}
			if err := a.Turn(ctx(t), cur, app.Prompt{Text: "hi"}, r); err != nil {
				t.Fatalf("switch %s failed: %v", st.name, err)
			}
			if len(r.handoffs) != 1 || r.handoffs[0] == prev {
				t.Fatalf("expected fresh handoff from %q, got handoffs=%v", prev, r.handoffs)
			}
			if len(s.turns) != turnsBefore+1 {
				t.Fatalf("expected exactly one turn/start, got %d", len(s.turns)-turnsBefore)
			}
			if got := s.turns[len(s.turns)-1]["threadId"]; got != r.handoffs[0] {
				t.Fatalf("turn ran on %v, want %v", got, r.handoffs[0])
			}
			if slices.Contains(s.threadMethods, "thread/fork") {
				t.Fatalf("provider switch must never call thread/fork: %v", s.threadMethods)
			}
			startParams := s.threads[len(s.threads)-1]
			if s.threadMethods[len(s.threadMethods)-1] != "thread/start" {
				t.Fatalf("last thread RPC was %q, want thread/start", s.threadMethods[len(s.threadMethods)-1])
			}
			if _, ok := startParams["threadId"]; ok {
				t.Fatalf("thread/start carried previous threadId: %v", startParams)
			}
			if _, ok := startParams["dynamicTools"]; !ok {
				t.Fatalf("fresh thread/start dropped dynamicTools: %v", startParams)
			}
			raw := jsonOf(startParams)
			for _, bad := range append([]string{prev}, st.forbidSubstrs...) {
				if strings.Contains(raw, bad) {
					t.Fatalf("fresh thread/start leaked %q in params: %s", bad, raw)
				}
			}
			cur.Native = r.handoffs[0]
			owners[cur.Native] = st.wantOwner
		})
	}

	// 3. Reconnected switch when local metadata matches or is stale, exercising
	// the exact thread/resume -32600 provider-mismatch fallback path for both
	// "Cannot change this thread's model provider" and "modelProviderNotConfigured".
	a.Close()
	cur.Provider = provB
	// Point thread/read at idB so openThread attempts thread/resume, while the
	// server rejects with modelProviderNotConfigured for idA.
	s.mu.Lock()
	s.threadProviders[cur.Native] = idB
	s.mu.Unlock()
	rReconn1 := &recorder{}
	if err := a.Turn(ctx(t), cur, app.Prompt{Text: "hi"}, rReconn1); err != nil {
		t.Fatalf("reconnected customA->customB failed: %v", err)
	}
	if len(rReconn1.handoffs) != 1 || rReconn1.handoffs[0] == cur.Native {
		t.Fatalf("reconnected customA->customB handoffs=%v", rReconn1.handoffs)
	}
	cur.Native = rReconn1.handoffs[0]
	owners[cur.Native] = "openai"
	a.Close()
	cur.Provider = provA
	s.mu.Lock()
	s.threadProviders[cur.Native] = idA
	s.mu.Unlock()
	rReconn2 := &recorder{}
	if err := a.Turn(ctx(t), cur, app.Prompt{Text: "hi"}, rReconn2); err != nil {
		t.Fatalf("reconnected openai->customA -32600 failed: %v", err)
	}
	if len(rReconn2.handoffs) != 1 || rReconn2.handoffs[0] == cur.Native {
		t.Fatalf("reconnected openai->customA handoffs=%v", rReconn2.handoffs)
	}

	// 4. Reconnected switch when rollout session_meta records the prior provider:
	// proactively starts a fresh thread without ever calling thread/resume on the
	// old thread with the new provider.
	rolloutDir := filepath.Join(a.Home, "sessions", "2026", "01", "02")
	if err := os.MkdirAll(rolloutDir, 0o700); err != nil {
		t.Fatal(err)
	}
	savedID := "thr-saved-openai"
	metaBytes, err := json.Marshal(map[string]any{
		"timestamp": "2026-01-02T00:00:00Z",
		"type":      "session_meta",
		"payload": map[string]any{
			"id":             savedID,
			"model_provider": "openai",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rolloutDir, "rollout-2026-01-02T00-00-00-"+savedID+".jsonl"), append(metaBytes, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	a.Close()
	methodsBefore := len(s.threadMethods)
	rSaved := &recorder{}
	savedRef := session
	savedRef.Native = savedID
	savedRef.Provider = provB
	if err := a.Turn(ctx(t), savedRef, app.Prompt{Text: "hi"}, rSaved); err != nil {
		t.Fatalf("rollout-detected switch failed: %v", err)
	}
	if len(rSaved.handoffs) != 1 || rSaved.handoffs[0] == savedID {
		t.Fatalf("rollout-detected handoffs=%v", rSaved.handoffs)
	}
	if slices.Contains(s.threadMethods[methodsBefore:], "thread/resume") {
		t.Fatalf("rollout-detected provider switch must not call thread/resume: %v", s.threadMethods[methodsBefore:])
	}
}

// Only exact provider-change -32600 errors trigger a fresh handoff; unrelated
// -32600 errors, non-Vandra unconfigured providers, same-provider errors, and
// other error codes must surface unchanged without starting a new thread.
func TestResumeDoesNotSwallowUnrelatedErrors(t *testing.T) {
	prov := &app.Provider{ID: "provA", Name: "Relay A", BaseURL: "https://a.example.invalid/v1", SecretFile: "/synthetic/secret-a"}
	idA := providerID(prov)

	cases := []struct {
		name     string
		provider *app.Provider
		err      *rpcError
	}{
		{
			name:     "non-vandra-unconfigured-provider",
			provider: nil,
			err:      &rpcError{Code: -32600, Data: []byte(`{"type":"modelProviderNotConfigured","modelProvider":"personal"}`)},
		},
		{
			name:     "requested-vandra-provider-itself-unconfigured",
			provider: prov,
			err:      &rpcError{Code: -32600, Data: []byte(`{"type":"modelProviderNotConfigured","modelProvider":"` + idA + `"}`)},
		},
		{
			name:     "different-structured-error-type",
			provider: nil,
			err:      &rpcError{Code: -32600, Data: []byte(`{"type":"modelProviderPolicyConflict","modelProvider":"vandra-old-12345678"}`)},
		},
		{
			name:     "unrelated-32600-message",
			provider: prov,
			err:      &rpcError{Code: -32600, Message: "invalid thread id"},
		},
		{
			name:     "same-provider-cannot-change-message",
			provider: prov,
			err:      &rpcError{Code: -32600, Message: "failed to load configuration: Cannot change this thread's model provider from `" + idA + "` to `" + idA + "` on resume."},
		},
		{
			name:     "mismatched-target-provider-message",
			provider: prov,
			err:      &rpcError{Code: -32600, Message: "failed to load configuration: Cannot change this thread's model provider from `openai` to `other-provider` on resume."},
		},
		{
			name:     "wrong-jsonrpc-code",
			provider: prov,
			err:      &rpcError{Code: -32602, Message: "failed to load configuration: Cannot change this thread's model provider from `openai` to `" + idA + "` on resume."},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, s := newServer(t)
			target := "openai"
			if tc.provider != nil {
				target = providerID(tc.provider)
			}
			s.threadProviders = map[string]string{"thr-old": target}
			s.resumeError = tc.err
			bound := session
			bound.Native = "thr-old"
			bound.Provider = tc.provider
			r := &recorder{}
			err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r)
			if err == nil {
				t.Fatalf("expected error, got nil (bound=%v)", r.bound)
			}
			if len(r.bound) != 0 || len(r.handoffs) != 0 || len(s.turns) != 0 {
				t.Fatalf("unexpected recovery: bound=%v handoffs=%v turns=%v", r.bound, r.handoffs, s.turns)
			}
			if slices.Contains(s.threadMethods, "thread/start") || slices.Contains(s.threadMethods, "thread/fork") {
				t.Fatalf("unexpected thread creation after unrelated error: %v", s.threadMethods)
			}
		})
	}
}

func TestProviderHandoffFailureAndRollback(t *testing.T) {
	prov := &app.Provider{ID: "provA", Name: "Relay A", BaseURL: "https://a.example.invalid/v1", SecretFile: "/synthetic/secret-a"}
	idA := providerID(prov)
	mismatch := &rpcError{
		Code:    -32600,
		Message: "failed to load configuration: Cannot change this thread's model provider from `openai` to `" + idA + "` on resume.",
	}

	t.Run("thread-start-fails-leaves-old-binding-untouched", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": idA}
		s.resumeError = mismatch
		s.startError = &rpcError{Code: -32603, Message: "failed to start fresh thread"}
		bound := session
		bound.Native = "thr-old"
		bound.Provider = prov
		r := &recorder{}
		if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r); err == nil {
			t.Fatal("expected thread/start failure")
		}
		if len(r.bound) != 0 || len(r.handoffs) != 0 || len(r.rollbacks) != 0 || len(s.turns) != 0 {
			t.Fatalf("state mutated on start failure: bound=%v handoffs=%v rollbacks=%v turns=%v", r.bound, r.handoffs, r.rollbacks, s.turns)
		}
	})

	t.Run("pre-bind-commands-failure-unloads-fresh-thread-without-binding", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": idA}
		s.resumeError = mismatch
		bound := session
		bound.Native = "thr-old"
		bound.Provider = prov
		r := &recorder{failCommands: errors.New("commands rejected")}
		if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r); err == nil {
			t.Fatal("expected commands failure")
		}
		if len(r.bound) != 0 || len(r.handoffs) != 0 || len(r.rollbacks) != 0 || len(s.turns) != 0 {
			t.Fatalf("unexpected bind/turn: bound=%v handoffs=%v rollbacks=%v turns=%v", r.bound, r.handoffs, r.rollbacks, s.turns)
		}
		if !slices.Contains(s.unsubscribed, "thr-1") {
			t.Fatalf("fresh unused thread was not unloaded: unsubscribed=%v", s.unsubscribed)
		}
	})

	t.Run("turn-start-rpc-rejection-rolls-back-handoff-and-unloads-fresh-thread", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": idA}
		s.resumeError = mismatch
		s.turnStartError = &rpcError{Code: -32602, Message: "invalid model"}
		bound := session
		bound.Native = "thr-old"
		bound.Provider = prov
		r := &recorder{}
		if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r); err == nil {
			t.Fatal("expected turn/start rejection")
		}
		if !slices.Equal(r.handoffs, []string{"thr-1"}) || !slices.Equal(r.rollbacks, []string{"thr-old"}) {
			t.Fatalf("handoffs=%v rollbacks=%v", r.handoffs, r.rollbacks)
		}
		if len(s.turns) != 1 {
			t.Fatalf("expected exactly one turn/start attempt, got %d", len(s.turns))
		}
		if !slices.Contains(s.unsubscribed, "thr-1") {
			t.Fatalf("rejected fresh thread was not unloaded: unsubscribed=%v", s.unsubscribed)
		}
	})

	t.Run("turn-start-rpc-rejection-propagates-rollback-error", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": idA}
		s.resumeError = mismatch
		s.turnStartError = &rpcError{Code: -32602, Message: "invalid model"}
		bound := session
		bound.Native = "thr-old"
		bound.Provider = prov
		r := &recorder{failRollback: errors.New("store conflict")}
		err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r)
		if err == nil || !strings.Contains(err.Error(), "invalid model") || !strings.Contains(err.Error(), "store conflict") {
			t.Fatalf("expected joined turn/start + rollback error, got %v", err)
		}
		if !slices.Contains(s.unsubscribed, "thr-1") {
			t.Fatalf("rejected fresh thread was not unloaded: unsubscribed=%v", s.unsubscribed)
		}
	})

	t.Run("turn-start-transport-drop-does-not-rollback-or-resend", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": idA}
		s.resumeError = mismatch
		s.turnStartDrop = true
		bound := session
		bound.Native = "thr-old"
		bound.Provider = prov
		r := &recorder{}
		if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r); err == nil {
			t.Fatal("expected transport error")
		}
		if !slices.Equal(r.handoffs, []string{"thr-1"}) {
			t.Fatalf("expected handoff to commit before submit, got %v", r.handoffs)
		}
		if len(r.rollbacks) != 0 {
			t.Fatalf("ambiguous transport failure must not roll back binding: %v", r.rollbacks)
		}
		if len(s.turns) != 1 {
			t.Fatalf("expected exactly one turn/start attempt, got %d", len(s.turns))
		}
	})
}

// Switching one session across providers must not interrupt or disturb another
// concurrent active thread sharing the same Codex app-server connection.
func TestProviderSwitchDoesNotAffectOtherConcurrentThreads(t *testing.T) {
	a, s := newServer(t)
	provA := &app.Provider{ID: "provA", Name: "Relay A", BaseURL: "https://a.example.invalid/v1", SecretFile: "/synthetic/secret-a"}
	provB := &app.Provider{ID: "provB", Name: "Relay B", BaseURL: "https://b.example.invalid/v1", SecretFile: "/synthetic/secret-b"}
	idB := providerID(provB)

	s.onResume = func(p map[string]any) *rpcError {
		tid, _ := p["threadId"].(string)
		req, _ := p["modelProvider"].(string)
		if tid == "thr-switching" && req == idB {
			return &rpcError{
				Code:    -32600,
				Message: "failed to load configuration: Cannot change this thread's model provider from `openai` to `" + idB + "` on resume.",
			}
		}
		return nil
	}

	// Start session 1 with a long-running turn on provider A.
	s1 := app.SessionRef{ID: "s1", Cwd: "/w", Provider: provA}
	r1 := &recorder{}
	err1 := make(chan error, 1)
	go func() {
		err1 <- a.Turn(ctx(t), s1, app.Prompt{Text: "stubborn"}, r1)
	}()
	waitFor(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.turns) == 1
	})
	s.mu.Lock()
	thread1 := s.turns[0]["threadId"].(string)
	s.mu.Unlock()

	// While session 1 is active, session 2 switches from openai -> provider B.
	s2 := app.SessionRef{ID: "s2", Cwd: "/w", Native: "thr-switching", Provider: provB}
	r2 := &recorder{}
	if err := a.Turn(ctx(t), s2, app.Prompt{Text: "hi"}, r2); err != nil {
		t.Fatalf("concurrent provider switch failed: %v", err)
	}
	if len(r2.handoffs) != 1 || r2.handoffs[0] == thread1 {
		t.Fatalf("unexpected handoff %v (active thread1=%q)", r2.handoffs, thread1)
	}
	s.mu.Lock()
	interrupts := len(s.interrupts)
	s.mu.Unlock()
	if interrupts != 0 {
		t.Fatalf("concurrent switch interrupted another thread: %d interrupts", interrupts)
	}

	// Complete session 1's turn cleanly.
	s.doneOn(thread1, "turn-1", "completed", "")
	if err := <-err1; err != nil {
		t.Fatalf("other active thread failed: %v", err)
	}
}

// Regression tests for fail-closed privacy guarantees:
//  1. Never unload + retry thread/resume when the first resume returns a
//     different provider (older Codex would silently switch in-place).
//  2. When original provider metadata is unknown after reconnect (missing/oversized
//     rollout and empty thread/read modelProvider), fail closed via fresh
//     thread/start without ever calling thread/resume.
//  3. Different non-Vandra own providers (e.g. openai vs custom-own in config)
//     are never treated as the same provider.
func TestFailClosedNoSecondResumeUnknownMetadataAndOwnProviderChange(t *testing.T) {
	provB := &app.Provider{ID: "provB", Name: "Relay B", BaseURL: "https://b.example.invalid/v1", SecretFile: "/synthetic/secret-b"}
	idB := providerID(provB)

	t.Run("no-unload-and-second-resume-when-older-codex-would-silently-switch", func(t *testing.T) {
		a, s := newServer(t)
		// Stale metadata says idB so openThread attempts one thread/resume;
		// daemon actually holds the thread on "vandra-old-12345678", and would
		// silently accept idB if unloaded and resumed a second time.
		s.readProvider = &idB
		s.held = "vandra-old-12345678"
		s.silentSwitchAfterUnload = true

		bound := session
		bound.Native = "thr-stale"
		bound.Provider = provB
		r := &recorder{}
		if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r); err != nil {
			t.Fatal(err)
		}
		resumes := 0
		for _, m := range s.threadMethods {
			if m == "thread/resume" {
				resumes++
			}
		}
		if resumes != 1 {
			t.Fatalf("expected at most 1 thread/resume (never retry after unload), got %d: %v", resumes, s.threadMethods)
		}
		if s.threadMethods[len(s.threadMethods)-1] != "thread/start" {
			t.Fatalf("expected handoff to thread/start, got %v", s.threadMethods)
		}
		if !slices.Equal(r.handoffs, []string{"thr-1"}) {
			t.Fatalf("handoffs=%v", r.handoffs)
		}
	})

	t.Run("post-resume-mismatch-on-active-non-vandra-refuses-without-unload-or-interrupt", func(t *testing.T) {
		a, s := newServer(t)
		s.readProvider = &idB
		s.held = "openai"
		s.active = "turn-external"
		s.silentSwitchAfterUnload = true

		bound := session
		bound.Native = "thr-ext"
		bound.Provider = provB
		err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{})
		if err == nil || !strings.Contains(err.Error(), "another client may have it open") {
			t.Fatalf("got %v", err)
		}
		for _, m := range methodsAfter(s, 0) {
			if m == "turn/interrupt" || m == "thread/unsubscribe" || m == "thread/start" || m == "turn/start" {
				t.Fatalf("sent %s to active non-Vandra thread: %v", m, methodsAfter(s, 0))
			}
		}
	})

	t.Run("reconnect-with-unknown-metadata-never-resumes-silently", func(t *testing.T) {
		a, s := newServer(t)
		// Write a rollout whose session_meta lacks model_provider, and have
		// thread/read also return empty modelProvider. If openThread tried
		// thread/resume, the fake server would silently accept provB.
		rolloutDir := filepath.Join(a.Home, "sessions", "2026", "01", "02")
		if err := os.MkdirAll(rolloutDir, 0o700); err != nil {
			t.Fatal(err)
		}
		unknownID := "thr-unknown-meta"
		meta, _ := json.Marshal(map[string]any{
			"timestamp": "2026-01-02T00:00:00Z",
			"type":      "session_meta",
			"payload":   map[string]any{"id": unknownID},
		})
		if err := os.WriteFile(filepath.Join(rolloutDir, "rollout-2026-01-02T00-00-00-"+unknownID+".jsonl"), append(meta, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		empty := ""
		s.readProvider = &empty

		bound := session
		bound.Native = unknownID
		bound.Provider = provB
		r := &recorder{}
		if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r); err != nil {
			t.Fatal(err)
		}
		if slices.Contains(s.threadMethods, "thread/resume") || slices.Contains(s.threadMethods, "thread/fork") {
			t.Fatalf("unknown original provider must never call thread/resume or thread/fork: %v", s.threadMethods)
		}
		if !slices.Equal(r.handoffs, []string{"thr-1"}) {
			t.Fatalf("expected fresh handoff thread/start, got handoffs=%v", r.handoffs)
		}
	})

	t.Run("different-own-providers-are-not-treated-as-same", func(t *testing.T) {
		a, s := newServer(t)
		s.configProvider = "openai"
		r1 := &recorder{}
		if err := a.Turn(ctx(t), session, app.Prompt{Text: "hi"}, r1); err != nil {
			t.Fatal(err)
		}
		cur := session
		cur.Native = r1.bound[0]

		// Switch Codex's own config provider from "openai" to "own-relay" (both non-vandra-*).
		s.mu.Lock()
		s.configProvider = "own-relay"
		s.mu.Unlock()
		r2 := &recorder{}
		if err := a.Turn(ctx(t), cur, app.Prompt{Text: "hi"}, r2); err != nil {
			t.Fatal(err)
		}
		if len(r2.handoffs) != 1 || r2.handoffs[0] == cur.Native {
			t.Fatalf("expected fresh handoff when own provider changed openai->own-relay, got handoffs=%v", r2.handoffs)
		}
		if slices.Contains(s.threadMethods, "thread/resume") {
			t.Fatalf("own provider switch unexpectedly called thread/resume: %v", s.threadMethods)
		}
	})
}

// Hitting -32600 provider mismatch on thread/resume must run prepareHandoff:
// active non-Vandra threads are refused untouched, while active Vandra threads
// are settled before starting a fresh thread.
func TestProviderMismatch32600RespectsActiveThreads(t *testing.T) {
	provB := &app.Provider{ID: "provB", Name: "Relay B", BaseURL: "https://b.example.invalid/v1", SecretFile: "/synthetic/secret-b"}
	idB := providerID(provB)

	t.Run("active-non-vandra-refused-without-interrupt-or-start", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-ext": idB}
		s.activeByThread = map[string]string{"thr-ext": "turn-other-client"}
		s.resumeError = &rpcError{
			Code:    -32600,
			Message: "failed to load configuration: Cannot change this thread's model provider from `openai` to `" + idB + "` on resume.",
		}
		bound := session
		bound.Native = "thr-ext"
		bound.Provider = provB
		err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{})
		if err == nil || !strings.Contains(err.Error(), "another client may have it open") {
			t.Fatalf("got %v", err)
		}
		for _, m := range methodsAfter(s, 0) {
			if m == "turn/interrupt" || m == "thread/start" || m == "turn/start" {
				t.Fatalf("sent %s on -32600 for active non-Vandra thread: %v", m, methodsAfter(s, 0))
			}
		}
	})

	t.Run("active-vandra-settled-before-fresh-start", func(t *testing.T) {
		a, s := newServer(t)
		prevVandra := "vandra-old-12345678"
		// Stale rollout reports idB so openThread attempts thread/resume, while
		// live thread/read reports the thread's real active Vandra provider.
		rolloutDir := filepath.Join(a.Home, "sessions", "2026", "01", "02")
		if err := os.MkdirAll(rolloutDir, 0o700); err != nil {
			t.Fatal(err)
		}
		meta, _ := json.Marshal(map[string]any{
			"timestamp": "2026-01-02T00:00:00Z",
			"type":      "session_meta",
			"payload":   map[string]any{"id": "thr-vandra", "model_provider": idB},
		})
		if err := os.WriteFile(filepath.Join(rolloutDir, "rollout-2026-01-02T00-00-00-thr-vandra.jsonl"), append(meta, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		s.threadProviders = map[string]string{"thr-vandra": prevVandra}
		s.activeByThread = map[string]string{"thr-vandra": "turn-vandra-1"}
		s.resumeError = &rpcError{
			Code:    -32600,
			Message: "provider not configured",
			Data:    []byte(`{"type":"modelProviderNotConfigured","modelProvider":"` + prevVandra + `"}`),
		}
		// Complete the old Vandra turn once turn/interrupt arrives.
		go func() {
			<-s.inter
			s.doneOn("thr-vandra", "turn-vandra-1", "interrupted", "")
		}()
		bound := session
		bound.Native = "thr-vandra"
		bound.Provider = provB
		r := &recorder{}
		if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r); err != nil {
			t.Fatal(err)
		}
		methods := methodsAfter(s, 0)
		idxInt := slices.Index(methods, "turn/interrupt")
		idxStart := slices.Index(methods, "thread/start")
		if idxInt < 0 || idxStart < 0 || idxInt > idxStart {
			t.Fatalf("expected turn/interrupt before thread/start, got %v", methods)
		}
		if !slices.Equal(r.handoffs, []string{"thr-1"}) {
			t.Fatalf("handoffs=%v", r.handoffs)
		}
	})
}

// Forking (explicit copy or rewind) across providers or when the source
// thread's provider cannot be verified must fail closed without calling
// thread/fork so prior history is never sent to another provider.
func TestForkRefusesCrossProviderAndUnknownSourceProvider(t *testing.T) {
	provA := &app.Provider{ID: "provA", Name: "Relay A", BaseURL: "https://a.example.invalid/v1", SecretFile: "/synthetic/secret-a"}
	provB := &app.Provider{ID: "provB", Name: "Relay B", BaseURL: "https://b.example.invalid/v1", SecretFile: "/synthetic/secret-b"}
	idA := providerID(provA)

	t.Run("cross-provider-explicit-copy", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-a": idA}
		fork := session
		fork.ForkFrom = "thr-a"
		fork.Provider = provB
		err := a.Turn(ctx(t), fork, app.Prompt{Text: "hi"}, &recorder{})
		if err == nil || !strings.Contains(err.Error(), "cannot fork thread") {
			t.Fatalf("expected cross-provider fork refusal, got %v", err)
		}
		if slices.Contains(s.threadMethods, "thread/fork") || len(s.turns) != 0 {
			t.Fatalf("cross-provider copy called thread/fork or turn/start: methods=%v turns=%d", s.threadMethods, len(s.turns))
		}
	})

	t.Run("cross-provider-rewind-with-fork-at", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-a": idA}
		rewind := session
		rewind.ForkFrom = "thr-a"
		rewind.ForkAt = "item-1"
		rewind.Provider = provB
		err := a.Turn(ctx(t), rewind, app.Prompt{Text: "hi"}, &recorder{})
		if err == nil || !strings.Contains(err.Error(), "cannot fork thread") {
			t.Fatalf("expected cross-provider rewind refusal, got %v", err)
		}
		if slices.Contains(s.threadMethods, "thread/fork") || len(s.turns) != 0 {
			t.Fatalf("cross-provider rewind called thread/fork or turn/start: methods=%v turns=%d", s.threadMethods, len(s.turns))
		}
	})

	t.Run("unknown-source-provider-fails-closed", func(t *testing.T) {
		a, s := newServer(t)
		empty := ""
		s.readProvider = &empty
		fork := session
		fork.ForkFrom = "thr-unknown"
		fork.Provider = provB
		err := a.Turn(ctx(t), fork, app.Prompt{Text: "hi"}, &recorder{})
		if err == nil || !strings.Contains(err.Error(), "cannot verify model provider") {
			t.Fatalf("expected unknown-provider fork refusal, got %v", err)
		}
		if slices.Contains(s.threadMethods, "thread/fork") || len(s.turns) != 0 {
			t.Fatalf("unknown-provider fork called thread/fork or turn/start: methods=%v turns=%d", s.threadMethods, len(s.turns))
		}
	})
}

// Even when thread/resume returns a matching non-Vandra provider, an active
// turn that cannot be confirmed as belonging to this session must be refused
// without sending turn/interrupt.
func TestSameProviderExternalActiveTurnIsNotInterrupted(t *testing.T) {
	t.Run("external-active-turn-on-same-provider-refused", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-shared": "openai"}
		s.activeByThread = map[string]string{"thr-shared": "turn-cli-1"}
		bound := session
		bound.Native = "thr-shared"
		err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{})
		if !errors.Is(err, errBusy) || !strings.Contains(err.Error(), "another client may have it open") {
			t.Fatalf("expected busy refusal, got %v", err)
		}
		for _, m := range methodsAfter(s, 0) {
			if m == "turn/interrupt" || m == "turn/start" {
				t.Fatalf("sent %s to external active turn: %v", m, methodsAfter(s, 0))
			}
		}
	})

	t.Run("own-turn-tagged-with-session-client-id-after-restart-is-settled", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-mine": "openai"}
		s.activeByThread = map[string]string{"thr-mine": "turn-prev-1"}
		s.clients = map[string]any{"turn-prev-1": "s/0000000000000001"}
		go func() {
			<-s.inter
			s.doneOn("thr-mine", "turn-prev-1", "interrupted", "")
		}()
		bound := session
		bound.Native = "thr-mine"
		bound.Turn = "s/0000000000000002"
		if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{}); err != nil {
			t.Fatalf("expected own stale turn to be settled after restart, got %v", err)
		}
		if !slices.Contains(methodsAfter(s, 0), "turn/interrupt") {
			t.Fatalf("expected turn/interrupt for own stale turn: %v", methodsAfter(s, 0))
		}
	})
}

// Rollout session_meta and thread/read must verify that the returned thread id
// matches the requested thread id; missing or mismatched ids fail closed and
// never poison cached paths, allow thread/fork, or allow silent thread/resume.
func TestSourceIdentityVerificationFailClosed(t *testing.T) {
	provA := &app.Provider{ID: "provA", Name: "Relay A", BaseURL: "https://a.example.invalid/v1", SecretFile: "/synthetic/secret-a"}
	provB := &app.Provider{ID: "provB", Name: "Relay B", BaseURL: "https://b.example.invalid/v1", SecretFile: "/synthetic/secret-b"}
	idA, idB := providerID(provA), providerID(provB)

	writeMeta := func(t *testing.T, home, fileThread string, payload map[string]any) {
		t.Helper()
		dir := filepath.Join(home, "sessions", "2026", "01", "02")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(map[string]any{"timestamp": "2026-01-02T00:00:00Z", "type": "session_meta", "payload": payload})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "rollout-2026-01-02T00-00-00-"+fileThread+".jsonl"), append(b, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		name    string
		payload map[string]any
	}{
		{"wrong-session-meta-id", map[string]any{"id": "thr-other", "model_provider": idB}},
		{"missing-session-meta-id", map[string]any{"model_provider": idB}},
	} {
		t.Run(tc.name+"-refuses-fork-and-blocks-silent-resume", func(t *testing.T) {
			a, s := newServer(t)
			writeMeta(t, a.Home, "thr-spoof", tc.payload)
			// Live thread/read exposes the true provider idA; savedProvider must
			// ignore the spoofed rollout file instead of trusting idB.
			s.threadProviders = map[string]string{"thr-spoof": idA}

			fork := session
			fork.ForkFrom = "thr-spoof"
			fork.Provider = provB
			if err := a.Turn(ctx(t), fork, app.Prompt{Text: "hi"}, &recorder{}); err == nil || !strings.Contains(err.Error(), "cannot fork thread") {
				t.Fatalf("expected fork refusal, got %v", err)
			}
			if slices.Contains(s.threadMethods, "thread/fork") || len(s.turns) != 0 {
				t.Fatalf("spoofed session_meta allowed fork: methods=%v turns=%d", s.threadMethods, len(s.turns))
			}

			bound := session
			bound.Native = "thr-spoof"
			bound.Provider = provB
			r := &recorder{}
			if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r); err != nil {
				t.Fatalf("expected fresh handoff, got %v", err)
			}
			if slices.Contains(s.threadMethods, "thread/resume") {
				t.Fatalf("spoofed session_meta allowed thread/resume: %v", s.threadMethods)
			}
			if !slices.Equal(r.handoffs, []string{"thr-1"}) {
				t.Fatalf("handoffs=%v", r.handoffs)
			}
		})
	}

	for _, tc := range []struct {
		name string
		got  string
	}{
		{"mismatched-thread-read-id", "thr-wrong"},
		{"empty-thread-read-id", ""},
	} {
		t.Run(tc.name+"-refuses-fork-and-resume-without-caching-path", func(t *testing.T) {
			a, s := newServer(t)
			badID := tc.got
			s.readID = &badID
			s.readPath = "/synthetic/poison-rollout.jsonl"
			s.readProvider = &idB

			fork := session
			fork.ForkFrom = "thr-target"
			fork.Provider = provB
			if err := a.Turn(ctx(t), fork, app.Prompt{Text: "hi"}, &recorder{}); err == nil || !strings.Contains(err.Error(), "thread/read returned thread") {
				t.Fatalf("expected thread/read id mismatch refusal on fork, got %v", err)
			}
			if slices.Contains(s.threadMethods, "thread/fork") || len(s.turns) != 0 {
				t.Fatalf("mismatched thread/read allowed fork: methods=%v turns=%d", s.threadMethods, len(s.turns))
			}

			bound := session
			bound.Native = "thr-target"
			bound.Provider = provB
			if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{}); err == nil || !strings.Contains(err.Error(), "thread/read returned thread") {
				t.Fatalf("expected thread/read id mismatch refusal on resume, got %v", err)
			}
			if slices.Contains(s.threadMethods, "thread/resume") || slices.Contains(s.threadMethods, "thread/start") || len(s.turns) != 0 {
				t.Fatalf("mismatched thread/read allowed resume/start: methods=%v turns=%d", s.threadMethods, len(s.turns))
			}

			a.mu.Lock()
			cached := a.paths["thr-target"]
			a.mu.Unlock()
			if cached != "" {
				t.Fatalf("mismatched thread/read cached path %q", cached)
			}
		})
	}
}

// prepareHandoff trusts live thread/read over stale hints and never swallows
// unrelated JSON-RPC errors (such as -32602 or unrelated -32600).
func TestPrepareHandoffLiveProviderAndRPCErrors(t *testing.T) {
	provA := &app.Provider{ID: "provA", Name: "Relay A", BaseURL: "https://a.example.invalid/v1", SecretFile: "/synthetic/secret-a"}
	provB := &app.Provider{ID: "provB", Name: "Relay B", BaseURL: "https://b.example.invalid/v1", SecretFile: "/synthetic/secret-b"}
	idA := providerID(provA)

	writeVandraRollout := func(t *testing.T, home, threadID string) {
		t.Helper()
		dir := filepath.Join(home, "sessions", "2026", "01", "02")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		meta, _ := json.Marshal(map[string]any{
			"timestamp": "2026-01-02T00:00:00Z",
			"type":      "session_meta",
			"payload":   map[string]any{"id": threadID, "model_provider": idA},
		})
		if err := os.WriteFile(filepath.Join(dir, "rollout-2026-01-02T00-00-00-"+threadID+".jsonl"), append(meta, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("stale-vandra-hint-does-not-override-live-active-openai", func(t *testing.T) {
		a, s := newServer(t)
		writeVandraRollout(t, a.Home, "thr-hint")
		openai := "openai"
		s.readProvider = &openai
		s.activeByThread = map[string]string{"thr-hint": "turn-external-1"}

		bound := session
		bound.Native = "thr-hint"
		bound.Provider = provB
		err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{})
		if err == nil || !strings.Contains(err.Error(), "another client may have it open") {
			t.Fatalf("expected refusal on live active openai, got %v", err)
		}
		for _, m := range methodsAfter(s, 0) {
			if m == "turn/interrupt" || m == "thread/unsubscribe" || m == "thread/start" || m == "turn/start" {
				t.Fatalf("sent %s despite live active openai: %v", m, methodsAfter(s, 0))
			}
		}
	})

	for _, tc := range []struct {
		name string
		err  *rpcError
	}{
		{"unrelated-32602", &rpcError{Code: -32602, Message: "invalid params"}},
		{"unrelated-32600", &rpcError{Code: -32600, Message: "thread store temporarily locked"}},
		{"parent-thread-not-found-other", &rpcError{Code: -32600, Message: "parent thread not found: other"}},
		{"parent-thread-not-found-target", &rpcError{Code: -32600, Message: "parent thread not found: thr-err"}},
		{"thread-not-found-wrong-id", &rpcError{Code: -32600, Message: "thread not found: thr-other"}},
		{"no-rollout-wrong-id", &rpcError{Code: -32600, Message: "no rollout found for thread id thr-other"}},
	} {
		t.Run("thread-read-"+tc.name+"-refuses-handoff", func(t *testing.T) {
			a, s := newServer(t)
			writeVandraRollout(t, a.Home, "thr-err")
			s.readError = tc.err

			bound := session
			bound.Native = "thr-err"
			bound.Provider = provB
			err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{})
			if err == nil || !strings.Contains(err.Error(), tc.err.Message) {
				t.Fatalf("expected %q error, got %v", tc.err.Message, err)
			}
			for _, m := range methodsAfter(s, 0) {
				if m == "turn/interrupt" || m == "thread/unsubscribe" || m == "thread/start" || m == "turn/start" {
					t.Fatalf("swallowed thread/read error and sent %s: %v", m, methodsAfter(s, 0))
				}
			}
		})
	}

	t.Run("thread-read-unknown-status-fails-closed", func(t *testing.T) {
		a, s := newServer(t)
		writeVandraRollout(t, a.Home, "thr-nostatus")
		emptyStatus := ""
		s.readStatus = &emptyStatus

		bound := session
		bound.Native = "thr-nostatus"
		bound.Provider = provB
		err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{})
		if err == nil || !strings.Contains(err.Error(), "cannot confirm status") {
			t.Fatalf("expected fail-closed status error, got %v", err)
		}
		if slices.Contains(s.threadMethods, "thread/start") || len(s.turns) != 0 {
			t.Fatalf("proceeded despite unknown status: methods=%v turns=%d", s.threadMethods, len(s.turns))
		}
	})

	for _, tc := range []struct {
		name string
		msg  string
	}{
		{"thread-not-found-exact", "thread not found: thr-gone"},
		{"no-rollout-exact", "no rollout found for thread id thr-gone"},
	} {
		t.Run("thread-read-"+tc.name+"-allows-handoff", func(t *testing.T) {
			a, s := newServer(t)
			writeVandraRollout(t, a.Home, "thr-gone")
			s.readError = &rpcError{Code: -32600, Message: tc.msg}

			bound := session
			bound.Native = "thr-gone"
			bound.Provider = provB
			r := &recorder{}
			if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r); err != nil {
				t.Fatalf("expected handoff when old thread is gone (%s), got %v", tc.msg, err)
			}
			if !slices.Equal(r.handoffs, []string{"thr-1"}) {
				t.Fatalf("handoffs=%v", r.handoffs)
			}
		})
	}
}

// settleTurn binds turn/interrupt strictly to the verified turn id T1 and fails
// closed with errBusy if an external turn T2 starts meanwhile, or when resume
// reports active but thread/turns/list contradicts it.
func TestSettleBindsVerifiedTurnIDAndFailsClosedOnContradiction(t *testing.T) {
	t.Run("external-T2-turn-started-after-verifying-T1-never-interrupts-T2", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-race": "openai"}
		s.activeByThread = map[string]string{"thr-race": "turn-T1"}
		s.clients = map[string]any{"turn-T1": "s/0000000000000001"}

		// When turn/interrupt arrives for verified T1, have an external client's
		// turn/started for T2 supersede T1 on the thread before T1 clears.
		go func() {
			<-s.inter
			s.mu.Lock()
			s.activeByThread["thr-race"] = "turn-T2-external"
			s.mu.Unlock()
			s.notifyThread("thr-race", "turn/started", map[string]any{
				"turn": map[string]any{"id": "turn-T2-external", "status": "inProgress"},
			})
		}()

		bound := session
		bound.Native = "thr-race"
		bound.Turn = "s/0000000000000002"
		err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{})
		if !errors.Is(err, errBusy) {
			t.Fatalf("expected errBusy when external T2 arrived during settle, got %v", err)
		}
		s.mu.Lock()
		interrupts := slices.Clone(s.interrupts)
		turns := len(s.turns)
		s.mu.Unlock()
		for _, in := range interrupts {
			if in["turnId"] != "turn-T1" {
				t.Fatalf("interrupted unverified turn %v (want only turn-T1)", in)
			}
		}
		if turns != 0 {
			t.Fatalf("started turn despite external T2: %d", turns)
		}
	})

	t.Run("external-T2-arriving-before-settle-never-interrupts-T2", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-race2": "openai"}
		s.activeByThread = map[string]string{"thr-race2": "turn-T1"}
		s.onTurnsList = func(map[string]any) []any {
			// Emit external T2 turn/started before the verified T1 list reply.
			s.notifyThread("thr-race2", "turn/started", map[string]any{
				"turn": map[string]any{"id": "turn-T2-external", "status": "inProgress"},
			})
			return []any{map[string]any{
				"id":     "turn-T1",
				"status": "inProgress",
				"items":  []any{map[string]any{"type": "userMessage", "clientId": "s/0000000000000001"}},
			}}
		}

		bound := session
		bound.Native = "thr-race2"
		bound.Turn = "s/0000000000000002"
		err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{})
		if !errors.Is(err, errBusy) {
			t.Fatalf("expected errBusy when T2 raced T1 verification, got %v", err)
		}
		s.mu.Lock()
		interrupts := slices.Clone(s.interrupts)
		turns := len(s.turns)
		s.mu.Unlock()
		for _, in := range interrupts {
			if in["turnId"] == "turn-T2-external" {
				t.Fatalf("interrupted external T2: %v", interrupts)
			}
		}
		if turns != 0 {
			t.Fatalf("started turn despite external T2: %d", turns)
		}
	})

	for _, tc := range []struct {
		name string
		data []any
	}{
		{"empty-turns-list", []any{}},
		{"latest-turn-not-in-progress", []any{map[string]any{
			"id": "turn-old", "status": "completed",
			"items": []any{map[string]any{"type": "userMessage", "clientId": "s/0000000000000001"}},
		}}},
	} {
		t.Run("resume-active-contradicted-by-"+tc.name, func(t *testing.T) {
			a, s := newServer(t)
			s.threadProviders = map[string]string{"thr-contra": "openai"}
			s.activeByThread = map[string]string{"thr-contra": "turn-ghost"}
			s.onTurnsList = func(map[string]any) []any { return tc.data }

			bound := session
			bound.Native = "thr-contra"
			err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{})
			if !errors.Is(err, errBusy) {
				t.Fatalf("expected errBusy on contradictory active evidence, got %v", err)
			}
			for _, m := range methodsAfter(s, 0) {
				if m == "turn/interrupt" || m == "turn/start" {
					t.Fatalf("sent %s despite contradictory active evidence: %v", m, methodsAfter(s, 0))
				}
			}
		})
	}
}

// Terminal status whitelist and Thread.ID verification fail closed across
// isIdle polling, rpc.track status notifications, and same-provider resume.
func TestTerminalStatusWhitelistAndIDChecks(t *testing.T) {
	t.Run("isIdle-rejects-wrong-id-idle-and-empty-object", func(t *testing.T) {
		grace, poll := interruptGrace, pollInterval
		interruptGrace, pollInterval = 120*time.Millisecond, 15*time.Millisecond
		t.Cleanup(func() { interruptGrace, pollInterval = grace, poll })

		for _, tc := range []struct {
			name      string
			wrongID   bool
			readEmpty bool
		}{
			{"wrong-thread-id-idle", true, false},
			{"empty-json-object", false, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				a, s := newServer(t)
				r, err := a.connect(ctx(t))
				if err != nil {
					t.Fatal(err)
				}
				r.setActive("thr-target", "turn-T1")
				idle := "idle"
				s.readStatus = &idle
				if tc.wrongID {
					other := "thr-other"
					s.readID = &other
				}
				s.readEmpty = tc.readEmpty

				if err := settleTurn(ctx(t), r, "thr-target", "turn-T1"); !errors.Is(err, errBusy) {
					t.Fatalf("expected errBusy when isIdle saw %s, got %v", tc.name, err)
				}
				if active, _ := r.activeTurn("thr-target"); active != "turn-T1" {
					t.Fatalf("active turn cleared by %s: active=%q", tc.name, active)
				}
			})
		}
	})

	t.Run("unknown-thread-status-changed-does-not-clear-active-turn", func(t *testing.T) {
		a, s := newServer(t)
		r, err := a.connect(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		r.setActive("thr-status", "turn-T1")
		for _, status := range []string{"", "waiting", "active"} {
			s.notifyThread("thr-status", "thread/status/changed", map[string]any{
				"status": map[string]any{"type": status},
			})
		}
		// Send an unrelated RPC so readLoop has processed all prior notifications.
		if _, err := readConfig(ctx(t), r, "/w"); err != nil {
			t.Fatal(err)
		}
		if active, _ := r.activeTurn("thr-status"); active != "turn-T1" {
			t.Fatalf("unknown thread/status/changed cleared active turn: active=%q", active)
		}
		// Explicit terminal whitelist status ("idle") clears it.
		s.notifyThread("thr-status", "thread/status/changed", map[string]any{
			"status": map[string]any{"type": "idle"},
		})
		waitFor(t, func() bool {
			active, _ := r.activeTurn("thr-status")
			return active == ""
		})
	})

	for _, tc := range []struct {
		name   string
		status string
	}{
		{"empty-status", ""},
		{"unknown-status", "waiting"},
	} {
		t.Run("same-provider-resume-"+tc.name+"-returns-errBusy", func(t *testing.T) {
			a, s := newServer(t)
			s.threadProviders = map[string]string{"thr-same": "openai"}
			st := tc.status
			s.resumeStatus = &st

			bound := session
			bound.Native = "thr-same"
			err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{})
			if !errors.Is(err, errBusy) {
				t.Fatalf("expected errBusy for resume status %q, got %v", tc.status, err)
			}
			if len(s.turns) != 0 {
				t.Fatalf("started turn despite unconfirmed resume status %q", tc.status)
			}
		})
	}
}

// After settle returns idle, an external turn/started(T2) arriving during
// skills/list bumps the thread's active generation so turn/start is refused
// with errBusy (even if T2 finishes before turn/start).
func TestPostSettleSkillsListExternalTurnRefusesTurnStart(t *testing.T) {
	for _, completeBeforeReply := range []bool{false, true} {
		name := "T2-still-active"
		if completeBeforeReply {
			name = "T2-started-and-completed"
		}
		t.Run(name, func(t *testing.T) {
			a, s := newServer(t)
			s.threadProviders = map[string]string{"thr-shared": "openai"}
			s.activeByThread = map[string]string{"thr-shared": "turn-T1"}
			s.clients = map[string]any{"turn-T1": "s/0000000000000001"}
			go func() {
				<-s.inter
				s.doneOn("thr-shared", "turn-T1", "interrupted", "")
			}()
			s.onSkillsList = func() {
				s.notifyThread("thr-shared", "turn/started", map[string]any{
					"turn": map[string]any{"id": "turn-T2-external", "status": "inProgress"},
				})
				if completeBeforeReply {
					s.doneOn("thr-shared", "turn-T2-external", "completed", "")
				}
			}

			bound := session
			bound.Native = "thr-shared"
			bound.Turn = "s/0000000000000002"
			err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{})
			if !errors.Is(err, errBusy) {
				t.Fatalf("expected errBusy when external T2 arrived during skills/list, got %v", err)
			}
			s.mu.Lock()
			turns := len(s.turns)
			interrupts := slices.Clone(s.interrupts)
			s.mu.Unlock()
			if turns != 0 {
				t.Fatalf("sent turn/start despite external T2 during skills/list: %d", turns)
			}
			for _, in := range interrupts {
				if in["turnId"] == "turn-T2-external" {
					t.Fatalf("interrupted external T2: %v", interrupts)
				}
			}
		})
	}
}

// Holding writeMu right before callIfIdle("turn/start") and injecting an
// external T2 turn/started must cause turn/start to write zero bytes, roll
// back the fresh handoff, unload the thread, and return errBusy.
func TestWriteMuGateRefusesTurnStartWhenExternalTurnArrives(t *testing.T) {
	provB := &app.Provider{ID: "provB", Name: "Relay B", BaseURL: "https://b.example.invalid/v1", SecretFile: "/synthetic/secret-b"}
	a, s := newServer(t)
	s.threadProviders = map[string]string{"thr-old": "openai"}

	locked := make(chan string, 1)
	r := &recorder{}
	r.onBind = func(boundID string) {
		conn, err := a.connect(ctx(t))
		if err != nil {
			t.Errorf("connect: %v", err)
			return
		}
		conn.writeMu.Lock()
		locked <- boundID
	}

	bound := session
	bound.Native = "thr-old"
	bound.Provider = provB
	errc := make(chan error, 1)
	go func() { errc <- a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r) }()

	boundID := <-locked
	conn, err := a.connect(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		conn.mu.Lock()
		defer conn.mu.Unlock()
		return len(conn.calls) == 1
	})
	s.notifyThread(boundID, "turn/started", map[string]any{
		"turn": map[string]any{"id": "turn-T2-external", "status": "inProgress"},
	})
	waitFor(t, func() bool {
		cur, gen, ok := conn.activeState(boundID)
		return ok && cur == "turn-T2-external" && gen > 0
	})
	conn.writeMu.Unlock()

	err = <-errc
	if !errors.Is(err, errBusy) || !errors.Is(err, errBusyBeforeSend) {
		t.Fatalf("expected errBusyBeforeSend under writeMu gate, got %v", err)
	}
	if len(s.turns) != 0 || slices.Contains(methodsAfter(s, 0), "turn/start") {
		t.Fatalf("turn/start was written despite external T2: turns=%d methods=%v", len(s.turns), methodsAfter(s, 0))
	}
	if !slices.Equal(r.rollbacks, []string{"thr-old"}) {
		t.Fatalf("handoff not rolled back: rollbacks=%v", r.rollbacks)
	}
	if !slices.Contains(s.unsubscribed, boundID) {
		t.Fatalf("fresh thread not unloaded: unsubscribed=%v", s.unsubscribed)
	}
	if a.ownsTurn(bound.ID, boundID, "turn-T2-external") {
		t.Fatal("external T2 was marked as owned")
	}
	s.mu.Lock()
	interrupts := slices.Clone(s.interrupts)
	s.mu.Unlock()
	if len(interrupts) != 0 {
		t.Fatalf("unexpected turn/interrupt: %v", interrupts)
	}
}

// Turn terminal status whitelist and following=true resume status whitelist
// both fail closed on empty or unknown statuses.
func TestTurnTerminalStatusAndFollowingResumeWhitelist(t *testing.T) {
	for _, st := range []string{"", "paused", "queued"} {
		t.Run("turns-list-status-"+st+"-does-not-clear-active", func(t *testing.T) {
			a, s := newServer(t)
			r, err := a.connect(ctx(t))
			if err != nil {
				t.Fatal(err)
			}
			r.setActive("thr-stale", "turn-T1")
			status := st
			s.onTurnsList = func(map[string]any) []any {
				return []any{map[string]any{"id": "turn-T1", "status": status}}
			}
			err = a.settleForSession(ctx(t), r, session, "thr-stale", "openai", "")
			if !errors.Is(err, errBusy) {
				t.Fatalf("expected errBusy for non-terminal status %q, got %v", status, err)
			}
			if active, _ := r.activeTurn("thr-stale"); active != "turn-T1" {
				t.Fatalf("active turn cleared on non-terminal status %q: active=%q", status, active)
			}
		})
	}

	for _, st := range []string{"", "waiting"} {
		t.Run("following-resume-status-"+st+"-does-not-cache-loaded", func(t *testing.T) {
			a, s := newServer(t)
			r, err := a.connect(ctx(t))
			if err != nil {
				t.Fatal(err)
			}
			status := st
			s.resumeStatus = &status
			bound := session
			bound.Native = "thr-follow"
			if _, err := a.openThread(ctx(t), r, bound, &recorder{}, true); !errors.Is(err, errBusy) {
				t.Fatalf("expected errBusy for following resume status %q, got %v", status, err)
			}
			a.mu.Lock()
			_, loaded := a.loaded["thr-follow"]
			a.mu.Unlock()
			if loaded {
				t.Fatalf("following resume with unconfirmed status %q cached thread in a.loaded", status)
			}
		})
	}
}

// Filling r.active to maxActive (1024) and receiving turn/started on a 1025th
// loaded thread latches activeOverflow so active tracking fails closed rather
// than silently dropping the thread and sending turn/start.
func TestMaxActiveOverflowFailsClosed(t *testing.T) {
	a, s := newServer(t)
	r0 := &recorder{}
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "hi"}, r0); err != nil {
		t.Fatal(err)
	}
	loadedID := r0.bound[0]
	conn, err := a.connect(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	// Fill r.active to maxActive with distinct threads.
	for i := range maxActive {
		conn.setActive(fmt.Sprintf("fill-%d", i), "turn-fill")
	}
	// Inject external T2 on the 1025th (loaded) thread.
	s.notifyThread(loadedID, "turn/started", map[string]any{
		"turn": map[string]any{"id": "turn-T2-overflow", "status": "inProgress"},
	})
	// Sync with readLoop via an unrelated RPC.
	if _, err := readConfig(ctx(t), conn, "/w"); err != nil {
		t.Fatal(err)
	}
	w := conn.watch(loadedID)
	defer conn.unwatch(w)
	if conn.setListed(w, "turn-T2-overflow", "") {
		t.Fatal("setListed returned true after maxActive overflow")
	}
	if _, _, ok := conn.activeState(loadedID); ok {
		t.Fatal("activeState returned ok=true after maxActive overflow")
	}

	turnsBefore := len(s.turns)
	bound := session
	bound.Native = loadedID
	if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{}); !errors.Is(err, errBusy) {
		t.Fatalf("expected errBusy after maxActive overflow, got %v", err)
	}
	if len(s.turns) != turnsBefore {
		t.Fatalf("sent turn/start despite maxActive overflow: turns=%d -> %d", turnsBefore, len(s.turns))
	}
}

// When following=true thread/resume reports status "active" but
// thread/turns/list returns empty, missing status, or unknown status, Reattach
// must fail closed with errBusy without caching a.loaded or a.paths, so an
// immediate same-provider Turn cannot hit a stale loaded cache and send
// turn/start while an external turn may still be running.
func TestReattachActiveContradictionDoesNotCacheLoadedForNextTurn(t *testing.T) {
	cases := []struct {
		name string
		data []any
	}{
		{"empty-turns-list", []any{}},
		{"missing-status", []any{map[string]any{"id": "turn-T2"}}},
		{"unknown-status", []any{map[string]any{"id": "turn-T2", "status": "paused"}}},
		{"interrupted", []any{map[string]any{"id": "turn-T2", "status": "interrupted"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, s := newServer(t)
			s.threadProviders = map[string]string{"thr-ext": "openai"}
			s.activeByThread = map[string]string{"thr-ext": "turn-T2"}
			s.onTurnsList = func(map[string]any) []any { return tc.data }

			bound := session
			bound.Native = "thr-ext"
			bound.Turn = "s/1"

			if err := a.Reattach(ctx(t), bound, &recorder{}); !errors.Is(err, errBusy) {
				t.Fatalf("expected Reattach errBusy for %s, got %v", tc.name, err)
			}
			// Held to a receipt, the turn is not the one the thread runs.
			receipted := bound
			receipted.Receipt = receipt("thr-ext", "turn-T2")
			if err := a.Reattach(ctx(t), receipted, &receipting{recorder: &recorder{}}); !errors.Is(err, app.ErrReceiptMismatch) {
				t.Fatalf("expected Reattach ErrReceiptMismatch for %s, got %v", tc.name, err)
			}
			a.mu.Lock()
			_, loaded := a.loaded["thr-ext"]
			cachedPath := a.paths["thr-ext"]
			a.mu.Unlock()
			if loaded || cachedPath != "" {
				t.Fatalf("Reattach poisoned cache on %s: loaded=%v path=%q", tc.name, loaded, cachedPath)
			}

			// Immediate same-provider Turn must not hit a.loaded or send turn/start.
			if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{}); !errors.Is(err, errBusy) {
				t.Fatalf("expected follow-up Turn errBusy for %s, got %v", tc.name, err)
			}
			s.mu.Lock()
			turns := len(s.turns)
			interrupts := len(s.interrupts)
			s.mu.Unlock()
			if turns != 0 || interrupts != 0 {
				t.Fatalf("follow-up Turn acted despite active contradiction: turns=%d interrupts=%d", turns, interrupts)
			}
		})
	}
}

// A turn told to be running, but listed as anything else than running or
// over, or not at all, may be running on: it is not followed again as one
// that ended, whichever list says so, nor is its thread kept as loaded. One
// that ends between the lists, or as it is listed, is told as it ended.
func TestReattachRefusesAListContradictingANotification(t *testing.T) {
	turn := func(status string) []any {
		listed := map[string]any{"id": "turn-T", "items": []any{map[string]any{"type": "userMessage", "clientId": "s/1"}}}
		if status != "" {
			listed["status"] = status
		}
		return []any{listed}
	}
	type scenario struct {
		// lists is what is listed each time, the last from then on. The turn
		// is told to be running as the thread is resumed, or as it is first
		// listed, and to have ended before the answer to list ends, if any.
		// The thread is resumed at rest if idle.
		lists    [][]any
		idle     bool
		asListed bool
		ends     int64
		followed bool
	}
	running, stale, none, done := turn("inProgress"), turn("interrupted"), []any{}, turn("completed")
	before := []any{map[string]any{"id": "turn-S", "status": "completed", "completedAt": 1, "items": []any{map[string]any{"type": "userMessage", "clientId": "s/0"}}}}
	cases := map[string]scenario{
		"ended between, told":                         {lists: [][]any{running, done}, ends: 2, followed: true},
		"ended between, not yet told":                 {lists: [][]any{running, done}, followed: true},
		"ended as listed interrupted":                 {lists: [][]any{running, stale, stale, done}, ends: 3, followed: true},
		"ended as listed interrupted, none before":    {lists: [][]any{running, none, stale, done}, ends: 3, followed: true},
		"ended as not listed, interrupted before it":  {lists: [][]any{running, stale, none, done}, ends: 3, followed: true},
		"begun and ended as the one before is listed": {lists: [][]any{before, done}, idle: true, asListed: true, ends: 1, followed: true},
	}
	for name, list := range map[string][]any{"no turn": none, "no status": turn(""), "unknown status": turn("paused"), "interrupted": stale} {
		cases[name+", told before"] = scenario{lists: [][]any{list}}
		cases[name+", told meanwhile"] = scenario{lists: [][]any{list}, asListed: true}
		cases[name+", listed running first"] = scenario{lists: [][]any{running, list}}
	}
	for name, tc := range cases {
		for _, receipted := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, receipt %v", name, receipted), func(t *testing.T) {
				t.Parallel()
				a, s := newServer(t)
				if !tc.idle {
					s.activeByThread = map[string]string{"thr-ext": "turn-T"}
				}
				s.readPath = "/synthetic/rollout.jsonl"
				tell := func(method, status string) {
					s.notifyThread("thr-ext", method, map[string]any{"turn": map[string]any{"id": "turn-T", "status": status}})
				}
				s.onResume = func(map[string]any) *rpcError {
					if !tc.asListed {
						tell("turn/started", "inProgress")
					}
					return nil
				}
				var lists atomic.Int64
				s.onTurnsList = func(map[string]any) []any {
					n := lists.Add(1)
					if n == 1 && tc.asListed {
						tell("turn/started", "inProgress")
					}
					if n == tc.ends {
						tell("turn/completed", "completed")
					}
					return tc.lists[min(n, int64(len(tc.lists)))-1]
				}
				bound := session
				bound.Native, bound.Turn = "thr-ext", "s/1"
				if receipted {
					bound.Receipt = receipt("thr-ext", "turn-T")
				}
				out := &receipting{recorder: &recorder{}}
				err := a.Reattach(ctx(t), bound, out)
				given, _ := out.given()
				a.mu.Lock()
				_, loaded := a.loaded["thr-ext"]
				path := a.paths["thr-ext"]
				a.mu.Unlock()
				if tc.followed {
					if err != nil || len(given) == 1 != receipted || len(out.accounts) != 1 || !loaded || path == "" {
						t.Fatalf("ended %v with %v, %d accounts, loaded %v at %q", err, given, len(out.accounts), loaded, path)
					}
					return
				}
				want := errBusy
				if receipted {
					want = app.ErrReceiptMismatch
				}
				if !errors.Is(err, want) || len(given) != 0 || len(out.accounts) != 0 || len(out.live) != 0 || loaded || path != "" {
					t.Fatalf("ended %v with %v, %d accounts, loaded %v at %q", err, given, len(out.accounts), loaded, path)
				}
			})
		}
	}
}

// A turn listed as interrupted with no time, of a thread at rest nothing is
// told of, is told as interrupted by the first list: no other will differ.
func TestReattachTellsAnOldInterruptionAtOnce(t *testing.T) {
	a, s := newServer(t)
	var lists atomic.Int64
	s.onTurnsList = func(map[string]any) []any {
		lists.Add(1)
		return []any{map[string]any{"id": "turn-T", "status": "interrupted", "items": []any{map[string]any{"type": "userMessage", "clientId": "s/1"}}}}
	}
	bound := session
	bound.Native, bound.Turn, bound.Receipt = "thr-ext", "s/1", receipt("thr-ext", "turn-T")
	out := &receipting{recorder: &recorder{}}
	err := a.Reattach(ctx(t), bound, out)
	given, _ := out.given()
	if err == nil || err.Error() != "codex: turn interrupted" || len(given) != 1 || lists.Load() != 1 {
		t.Fatalf("ended %v with %v after %d lists", err, given, lists.Load())
	}
}

// Pre-wire errors during turn/start (maxCalls saturation, startCtx deadline
// expiring while waiting on writeMu) prove zero bytes reached the wire, so
// Turn rolls back the handoff, unloads the fresh thread, and preserves
// errors.Is; errors after entering wire.write keep the binding.
func TestTurnUnsentErrorsRollbackAndPostWriteKeepsBinding(t *testing.T) {
	provB := &app.Provider{ID: "provB", Name: "Relay B", BaseURL: "https://b.example.invalid/v1", SecretFile: "/synthetic/secret-b"}

	t.Run("maxCalls-full-rolls-back-and-unloads-via-reserved-cleanup-slot", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": "openai"}
		var turnWrites atomic.Int64
		wrapAgentWire(a, func(_ context.Context, msg []byte) error {
			if bytes.Contains(msg, []byte(`"turn/start"`)) {
				turnWrites.Add(1)
			}
			return nil
		})
		r := &recorder{}
		// Keep all maxCalls=16 normal call slots continuously occupied across
		// RollbackHandoff and thread/unsubscribe; reserved cleanup slots must
		// still deliver thread/unsubscribe to the server.
		r.onBind = func(string) {
			conn, err := a.connect(ctx(t))
			if err != nil {
				t.Errorf("connect: %v", err)
				return
			}
			conn.mu.Lock()
			for i := range maxCalls {
				conn.calls[-int64(i+1)] = make(chan message, 1)
			}
			conn.mu.Unlock()
		}

		bound := session
		bound.Native = "thr-old"
		bound.Provider = provB
		err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r)
		if err == nil || !isUnsent(err) || !strings.Contains(err.Error(), "too many requests in flight") {
			t.Fatalf("expected unsent maxCalls error, got %v", err)
		}
		if strings.Contains(err.Error(), "unload handoff thread") {
			t.Fatalf("unexpected unload error when cleanup pool had capacity: %v", err)
		}
		if turnWrites.Load() != 0 || len(s.turns) != 0 {
			t.Fatalf("turn/start reached wire despite maxCalls full: writes=%d turns=%d", turnWrites.Load(), len(s.turns))
		}
		if !slices.Equal(r.handoffs, []string{"thr-1"}) || !slices.Equal(r.rollbacks, []string{"thr-old"}) {
			t.Fatalf("handoffs=%v rollbacks=%v", r.handoffs, r.rollbacks)
		}
		if !slices.Contains(s.unsubscribed, "thr-1") {
			t.Fatalf("fresh thread not unloaded via reserved cleanup pool: unsubscribed=%v", s.unsubscribed)
		}
	})

	t.Run("cleanup-failure-is-observable-when-cleanup-pool-full-or-unsubscribe-fails", func(t *testing.T) {
		t.Run("cleanup-pool-full", func(t *testing.T) {
			a, s := newServer(t)
			s.threadProviders = map[string]string{"thr-old": "openai"}
			r := &recorder{}
			r.onBind = func(string) {
				conn, err := a.connect(ctx(t))
				if err != nil {
					t.Errorf("connect: %v", err)
					return
				}
				conn.mu.Lock()
				for i := range maxCalls {
					conn.calls[-int64(i+1)] = make(chan message, 1)
				}
				for i := range maxCleanupCalls {
					id := -int64(maxCalls + i + 1)
					conn.calls[id] = make(chan message, 1)
					conn.cleanupCalls[id] = struct{}{}
				}
				conn.mu.Unlock()
			}

			bound := session
			bound.Native = "thr-old"
			bound.Provider = provB
			err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r)
			if err == nil || !isUnsent(err) || !strings.Contains(err.Error(), "too many requests in flight") ||
				!strings.Contains(err.Error(), "unload handoff thread") || !strings.Contains(err.Error(), "too many cleanup requests in flight") {
				t.Fatalf("expected joined original + cleanup saturation error, got %v", err)
			}
			if !slices.Equal(r.rollbacks, []string{"thr-old"}) {
				t.Fatalf("rollbacks=%v", r.rollbacks)
			}
			if slices.Contains(s.unsubscribed, "thr-1") {
				t.Fatalf("unexpected unsubscribe while cleanup pool full: %v", s.unsubscribed)
			}
		})

		t.Run("unsubscribe-rpc-error", func(t *testing.T) {
			a, s := newServer(t)
			s.threadProviders = map[string]string{"thr-old": "openai"}
			s.turnStartError = &rpcError{Code: -32602, Message: "invalid model"}
			s.unsubscribeError = &rpcError{Code: -32603, Message: "unsubscribe failed"}
			bound := session
			bound.Native = "thr-old"
			bound.Provider = provB
			r := &recorder{}
			err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r)
			if err == nil || !isRPCRejection(err) || !strings.Contains(err.Error(), "invalid model") ||
				!strings.Contains(err.Error(), "unload handoff thread") || !strings.Contains(err.Error(), "unsubscribe failed") {
				t.Fatalf("expected joined turn/start + unsubscribe error, got %v", err)
			}
			if !slices.Equal(r.rollbacks, []string{"thr-old"}) {
				t.Fatalf("rollbacks=%v", r.rollbacks)
			}
		})
	})

	t.Run("writeMu-startCtx-timeout-rolls-back-and-unloads-with-zero-wire-bytes", func(t *testing.T) {
		orig := startTimeout
		startTimeout = 100 * time.Millisecond
		t.Cleanup(func() { startTimeout = orig })

		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": "openai"}
		var turnWrites atomic.Int64
		wrapAgentWire(a, func(_ context.Context, msg []byte) error {
			if bytes.Contains(msg, []byte(`"turn/start"`)) {
				turnWrites.Add(1)
			}
			return nil
		})
		locked := make(chan string, 1)
		r := &recorder{}
		r.onBind = func(boundID string) {
			conn, err := a.connect(ctx(t))
			if err != nil {
				t.Errorf("connect: %v", err)
				return
			}
			conn.writeMu.Lock()
			locked <- boundID
		}

		bound := session
		bound.Native = "thr-old"
		bound.Provider = provB
		errc := make(chan error, 1)
		go func() { errc <- a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r) }()

		boundID := <-locked
		conn, err := a.connect(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool {
			conn.mu.Lock()
			defer conn.mu.Unlock()
			return len(conn.calls) == 1
		})
		time.Sleep(150 * time.Millisecond)
		conn.writeMu.Unlock()

		err = <-errc
		if !errors.Is(err, context.DeadlineExceeded) || !isUnsent(err) {
			t.Fatalf("expected unsent DeadlineExceeded, got %v", err)
		}
		if turnWrites.Load() != 0 || len(s.turns) != 0 {
			t.Fatalf("turn/start reached wire after startCtx timeout: writes=%d turns=%d", turnWrites.Load(), len(s.turns))
		}
		if !slices.Equal(r.handoffs, []string{boundID}) || !slices.Equal(r.rollbacks, []string{"thr-old"}) {
			t.Fatalf("handoffs=%v rollbacks=%v", r.handoffs, r.rollbacks)
		}
		if !slices.Contains(s.unsubscribed, boundID) {
			t.Fatalf("fresh thread not unloaded: unsubscribed=%v", s.unsubscribed)
		}
	})

	t.Run("error-after-entering-wire-write-keeps-binding", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": "openai"}
		writeErr := errors.New("partial write failure")
		wrapAgentWire(a, func(_ context.Context, msg []byte) error {
			if bytes.Contains(msg, []byte(`"turn/start"`)) {
				return writeErr
			}
			return nil
		})
		bound := session
		bound.Native = "thr-old"
		bound.Provider = provB
		r := &recorder{}
		err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r)
		if !errors.Is(err, writeErr) || isUnsent(err) {
			t.Fatalf("expected non-unsent write error, got %v", err)
		}
		if !slices.Equal(r.handoffs, []string{"thr-1"}) || len(r.rollbacks) != 0 {
			t.Fatalf("ambiguous wire.write failure must keep binding: handoffs=%v rollbacks=%v", r.handoffs, r.rollbacks)
		}
		if slices.Contains(s.unsubscribed, "thr-1") {
			t.Fatalf("ambiguous wire.write failure must not unload thread: %v", s.unsubscribed)
		}
	})
}
