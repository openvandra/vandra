package claude

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

func TestMCPReattachRunsUnansweredCalls(t *testing.T) {
	for _, chatty := range []bool{false, true} {
		prompt := "mcp-call"
		if chatty {
			prompt = "mcp-chatty"
		}
		t.Run(prompt, func(t *testing.T) {
			if chatty {
				defer func(n int) { heldOutput = n }(heldOutput)
				heldOutput = 1024
			}
			h := heldHarness(t)
			h.ref.Tools = nodeTools()
			c, detach := context.WithCancelCause(ctx(t))
			r := &recorder{h: h, call: func(c context.Context, _ string, _ json.RawMessage) (string, error) {
				if chatty {
					if err := waitMCPLog(c, h.logged("mcp chattered")); err != nil {
						return "", err
					}
				}
				detach(app.ErrDetached)
				<-c.Done()
				return "", c.Err()
			}}

			if err := h.agent.Turn(c, h.ref, app.Prompt{Text: prompt}, r); !errors.Is(err, app.ErrDetached) {
				t.Fatalf("detach: %v", err)
			}
			if len(r.calls) != 1 || !r.calls[0].cancelled || len(h.mcpReplies("mcp-call-")) != 0 {
				t.Fatalf("detached call: %+v; log: %q", r.calls, h.logLines())
			}
			next := h.nextNode()
			r = &recorder{h: h, call: func(context.Context, string, json.RawMessage) (string, error) { return "next Node", nil }}
			if err := next.Reattach(ctx(t), h.ref, r); err != nil {
				t.Fatal(err)
			}
			if len(r.calls) != 1 {
				t.Fatalf("replayed calls: %+v", r.calls)
			}
			h.mcpCallResult("next Node", false)
			// The adopted process retains its tools for later handshakes and reuse.
			if err := next.Turn(ctx(t), h.ref, app.Prompt{Text: "mcp-fallback"}, &recorder{h: h}); err != nil {
				t.Fatal(err)
			}
			next.mu.Lock()
			p := next.procs[h.ref.ID].proc
			next.mu.Unlock()
			if p.mcp.key != toolsKey(h.ref.Tools) || len(p.mcp.tools) != len(h.ref.Tools) {
				t.Fatalf("adopted tools: %+v", p.mcp.tools)
			}
		})
	}
}

func TestMCPReattachSkipsAnsweredCalls(t *testing.T) {
	h := heldHarness(t)
	h.ref.Tools = nodeTools()
	c, detach := context.WithCancelCause(ctx(t))
	r := &recorder{h: h, call: func(context.Context, string, json.RawMessage) (string, error) { return "first Node", nil }}
	errc := make(chan error, 1)
	go func() { errc <- h.agent.Turn(c, h.ref, app.Prompt{Text: "mcp-hang"}, r) }()
	if err := waitMCPLog(ctx(t), h.logged("mcp answered")); err != nil {
		t.Fatal(err)
	}
	detach(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("detach: %v", err)
	}
	next := h.nextNode()
	c, cancel := context.WithCancel(ctx(t))
	r = &recorder{h: h, live: func(app.Live) { cancel() }}
	if err := next.Reattach(c, h.ref, r); !errors.Is(err, context.Canceled) {
		t.Fatalf("reattach: %v", err)
	}
	if len(r.calls) != 0 {
		t.Fatalf("called again: %+v", r.calls)
	}
	for _, l := range h.logLines() {
		if strings.Contains(l, "unexpected") {
			t.Fatalf("unexpected reply: %s", l)
		}
	}
	h.mcpCallResult("first Node", false)
}

func waitMCPLog(ctx context.Context, ready func() bool) error {
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
	return nil
}
