package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

// Serve makes the test agent an engine: it says who asked, with which
// provider, and what.
func (c *caller) Serve(ctx context.Context, by BridgeCaller, p *Provider, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	c.served.Add(1)
	items := turn.GetItems()
	// An engine's own failures, in words naming what is the lender's.
	switch items[len(items)-1].GetUser() {
	case "too long":
		return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID,
			Reason: apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_CONTEXT_LENGTH, Tokens: 227000, Window: 200000, Message: lenderSecret + ": prompt is too long: 227000 tokens > 200000 maximum"}}})
	case "fail raw":
		return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_AUTH, Message: lenderSecret + " is signed out"}}})
	}
	if items[len(items)-1].GetUser() == "hold" {
		// Nothing of the answer until the test lets it go.
		select {
		case <-c.hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	from := by.Node
	if items[len(items)-1].GetUser() == "retention" {
		if by.KeepTranscripts {
			from += " kept"
		} else {
			from += " ephemeral"
		}
	}
	if items[len(items)-1].GetUser() == "effort" {
		from += " effort=" + turn.GetEffort() + ";"
	}
	if turn.Conversation != "" {
		from += " conversation " + turn.Conversation
	}
	if by.Session != "" {
		from += " for " + by.Session
	}
	if p != nil {
		from += " with " + seenProvider(p)
	}
	if items[len(items)-1].GetUser() == "limits" && by.Limits != nil {
		used := 0.25
		if err := by.Limits(context.Background(), []*apppb.LimitWindow{{Id: "five_hour", Label: "5 hours",
			Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, UsedFraction: &used}}); err != nil {
			return err
		}
	}
	if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: "served " + from + ": " + items[len(items)-1].GetUser()}}); err != nil {
		return err
	}
	if items[len(items)-1].GetUser() == "drop" {
		// Some of the answer, then the run ends as a lost connection would.
		return errors.New("synthetic drop")
	}
	if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Usage{Usage: &apppb.BridgeUsage{Output: 1, ContextWindow: engineWindow}}}); err != nil {
		return err
	}
	return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END}}})
}

// lenderSecret stands for what an engine's own words may name of its
// machine: paths, endpoints, accounts.
const lenderSecret = "/home/lender/.claude via https://lender.example.invalid as lender@example.invalid"

// engineWindow is the context window the test engine's model has.
const engineWindow = 4242

// Release keeps the sessions told they are over.
func (c *caller) Release(_ context.Context, session string, ended bool) error {
	c.relMu.Lock()
	defer c.relMu.Unlock()
	if ended {
		c.released = append(c.released, session)
	}
	return nil
}

// ProviderDialects lets the test engine answer with Messages API
// endpoints.
func (*caller) ProviderDialects() []string { return []string{"anthropic.messages"} }
func (*caller) ClaudeAccount() bool        { return false }

func withBridges(t *testing.T) func(*App) {
	return func(a *App) {
		dir := t.TempDir()
		a.Secrets = filepath.Join(dir, "secrets")
		a.BridgesAddr = filepath.Join(dir, "bridges.addr")
	}
}

// ask posts a Messages API request to bridge id of f, with key, and returns
// the status and body.
func (f *fixture) ask(id, key, text string) (int, string) {
	f.t.Helper()
	f.waitBridges()
	base, err := f.app.bridgeBase(id, "anthropic.messages")
	if err != nil {
		f.t.Fatal(err)
	}
	body := `{"model":"claude-x","max_tokens":10,"stream":true,"messages":[{"role":"user","content":"` + text + `"}]}`
	req, _ := http.NewRequest(http.MethodPost, base+"/v1/messages", strings.NewReader(body))
	req.Header.Set("x-api-key", key)
	req.Header.Set("anthropic-version", "2023-06-01")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (f *fixture) waitBridges() {
	f.t.Helper()
	for f.app.bridges.Load() == nil {
		select {
		case <-f.ctx.Done():
			f.t.Fatal("bridges never served")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (f *fixture) bridgeKey(id string) string {
	b, err := os.ReadFile(f.keyPath(id))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func TestBridgesAnswerOnlyTheirOwnKey(t *testing.T) {
	one, _, oneNodes, _ := newNodeFixtures(t, withBridges(t))
	one.must("provider.save", &apppb.SaveProvider{Id: pid, Name: "Here", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: oneNodes.self.String(), Engine: "gate"})
	if p := one.providerRow(); p.GetKeyHint() != "" || p.GetNode() != oneNodes.self.String() {
		t.Fatalf("bridge %v", p)
	}
	key := one.bridgeKey(pid)
	if status, body := one.ask(pid, key, "hello"); status != 200 || !strings.Contains(body, "served "+oneNodes.self.String()+": hello") {
		t.Fatalf("own bridge: %d %s", status, body)
	}
	if status, _ := one.ask(pid, key+"x", "hello"); status != http.StatusUnauthorized {
		t.Fatalf("wrong key: %d", status)
	}
	// A bridge takes no key or URL of the user's.
	one.reject("invalid", "provider.save", &apppb.SaveProvider{Id: pid, Name: "Here", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: oneNodes.self.String(), Engine: "gate", Secret: "sk-mine-0000000000000000"})
}

func TestNetworkBridgesKeepNativeTranscripts(t *testing.T) {
	one, _, self, remote := bridgeNodes(t)
	for _, node := range []*testNodes{self, remote} {
		id, key := bridgeTo(t, one, node.self, "gate", "")
		if status, body := one.ask(id, key, "retention"); status != 200 || !strings.Contains(body, " kept: retention") {
			t.Fatalf("same-Network bridge: %d %s", status, body)
		}
	}
}
