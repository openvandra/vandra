package agentplugin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// The child keeps stdin open while a real Turn and Steer share the pipe.
func servePausedReader() int {
	dec := json.NewDecoder(os.Stdin)
	var init message
	var cfg apppb.PluginInitialize
	if dec.Decode(&init) != nil || decode(init.Params, &cfg) != nil {
		return 1
	}
	c := newConn(os.Stdin, os.Stdout, nil)
	c.reply(*init.ID, &apppb.PluginInfo{Protocol: Protocol}, nil)
	if os.Getenv(asPlugin) == "drip-reader" {
		dec = json.NewDecoder(&dripReader{})
	}
	if os.Getenv(asPlugin) == "blocked-reader" {
		var m message
		var turn apppb.PluginTurn
		if dec.Decode(&m) != nil || m.Method != "turn" || decode(m.Params, &turn) != nil {
			return 1
		}
		fmt.Printf("{\"jsonrpc\":\"2.0\",\"id\":21,\"method\":\"output/ask\",\"params\":{\"out\":%q}}\n", turn.Out)
		time.Sleep(time.Minute)
		return 1
	}
	for {
		if _, err := os.Stat(filepath.Join(cfg.Dir, "resume")); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for {
		var m message
		if dec.Decode(&m) != nil {
			return 0
		}
		if m.Method == "turn" {
			c.reply(*m.ID, nil, nil)
		}
	}
}

func awaitSteer[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(15 * time.Second):
		t.Fatal("plugin did not settle")
		panic("unreachable")
	}
}

func TestSteerDoesNotAbortAnotherSession(t *testing.T) {
	for _, phase := range []string{"queued request", "queued cancellation", "partial steer"} {
		t.Run(phase, func(t *testing.T) {
			p := startAs(t, "slow-reader")
			c := p.c
			defer c.abort()
			writing := make(chan struct{}, 4)
			c.w = observedWriter{c.w, writing}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			steerText, turnText := "once", strings.Repeat("x", 2<<20)
			if phase == "partial steer" {
				steerText, turnText = turnText, steerText
			}
			steered := make(chan error, 1)
			steer := func() {
				steered <- p.Steer(ctx, app.SessionRef{ID: "first"}, app.Prompt{Text: steerText})
			}
			if phase == "queued cancellation" {
				go steer()
				awaitSteer(t, writing)
			}
			other := make(chan error, 1)
			go func() {
				other <- p.Turn(t.Context(), app.SessionRef{ID: "other"}, app.Prompt{Text: turnText}, &recorded{})
			}()
			awaitSteer(t, writing)
			if phase == "partial steer" {
				go steer()
				awaitSteer(t, writing)
			}
			if phase == "queued request" {
				go steer()
				for deadline := time.Now().Add(3 * time.Second); ; {
					c.mu.Lock()
					n := len(c.pending)
					c.mu.Unlock()
					if n == 2 {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("steer not queued")
					}
					time.Sleep(time.Millisecond)
				}
			}
			cancel()
			time.Sleep(350 * time.Millisecond)
			if err := os.WriteFile(filepath.Join(p.init.Dir, "resume"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := awaitSteer(t, steered); err != app.ErrSteerUnconfirmed {
				t.Fatalf("steer returned %v", err)
			}
			if err := awaitSteer(t, other); err != nil || c.stopped() {
				t.Fatalf("cancelled steering interrupted another turn: %v", err)
			}
		})
	}
}

type heldAsk struct {
	recorded
	entered, exited chan struct{}
}

func (o *heldAsk) Ask(ctx context.Context, _ *apppb.Request) (app.Answer, error) {
	close(o.entered)
	defer close(o.exited)
	<-ctx.Done()
	return app.Answer{}, ctx.Err()
}

func afterWait(p *Plugin) <-chan struct{} {
	reaped := make(chan struct{})
	// The shutdown callback runs only after c.run joins all handlers
	// and cmd.Wait returns. The earlier c.done signal is insufficient.
	p.mu.Lock()
	p.settled = func(string) { close(reaped) }
	p.mu.Unlock()
	return reaped
}

func TestSteerStallReapsPluginAndReleasesOtherTurn(t *testing.T) {
	p := startAs(t, "blocked-reader")
	c := p.c
	defer c.abort()
	reaped := afterWait(p)
	out := &heldAsk{entered: make(chan struct{}), exited: make(chan struct{})}
	other := make(chan error, 1)
	go func() {
		other <- p.Turn(t.Context(), app.SessionRef{ID: "other"}, app.Prompt{Text: "hold"}, out)
	}()
	awaitSteer(t, out.entered)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	steered := make(chan error, 1)
	go func() {
		steered <- p.Steer(ctx, app.SessionRef{ID: "first"}, app.Prompt{Text: strings.Repeat("x", 2<<20)})
	}()
	if err := awaitSteer(t, steered); err != app.ErrSteerUnconfirmed {
		t.Fatalf("stalled steering returned %v", err)
	}
	if err := awaitSteer(t, other); err == nil || !out.submitted || app.RejectedBeforeExecution(err) {
		t.Fatalf("lost turn treated as safe to replay: %v", err)
	}
	awaitSteer(t, out.exited)
	awaitSteer(t, reaped)
}
