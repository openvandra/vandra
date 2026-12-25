package codex

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type blockedPlanWire struct {
	pipe
	entered chan struct{}
	resume  chan struct{}
}

func newBlockedPlanWire() *blockedPlanWire {
	return &blockedPlanWire{
		pipe:    pipe{in: make(chan []byte, 2), out: make(chan []byte, 1), done: make(chan struct{})},
		entered: make(chan struct{}),
		resume:  make(chan struct{}),
	}
}

func (wire *blockedPlanWire) write(ctx context.Context, frame []byte) error {
	close(wire.entered)
	select {
	case <-wire.resume:
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		_ = wire.close()
		return err
	}
	return wire.pipe.write(ctx, frame)
}

type homePlanAgent struct {
	app.Agent
	reader *Agent
	done   chan int
}

func (agent *homePlanAgent) History(context.Context, int) ([]app.Past, error) {
	return nil, nil
}

func (agent *homePlanAgent) Turn(context.Context, app.SessionRef, app.Prompt, app.Output) error {
	conn := agent.reader.rpc
	_, end := conn.subscribe("home", "")
	defer end()
	conn.route(message{Method: "account/rateLimits/updated", Params: []byte(limitUpdate)})
	return nil
}

func (agent *homePlanAgent) PlanLimits(ctx context.Context, afterTurn bool) ([]*apppb.LimitWindow, error) {
	windows, err := agent.reader.PlanLimits(ctx, afterTurn)
	agent.done <- len(windows)
	return windows, err
}

func planArchiveNode(t *testing.T, ctx context.Context, agent app.Agent) *state.State {
	t.Helper()
	node := app.New(app.Offered{ID: "test", Name: "Test", Agent: agent})
	store, err := state.NewMemStore(state.DefaultMemLimits())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := state.Open(ctx, state.Options{
		Store: store, Limits: app.Limits(), QueryTimeout: app.QueryTimeout,
		Collections: node.Collections(), Feeds: node.Feeds(), Authorize: node.Authorize,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if err := node.Register(srv); err != nil {
		t.Fatal(err)
	}
	run, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- node.Run(run) }()
	t.Cleanup(func() {
		stop()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("Node stopped: %v", err)
		}
	})
	return srv
}

func TestArchiveDuringPlanWrite(t *testing.T) {
	for _, phase := range []string{"queued", "writing"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			t.Cleanup(cancel)
			wire := newBlockedPlanWire()
			conn := newRPC(wire)
			t.Cleanup(conn.close)
			provider, stop := conn.subscribe("other", "provider")
			defer stop()
			reader := &Agent{rpc: conn, Home: t.TempDir()}
			agent := &homePlanAgent{Agent: reader, reader: reader, done: make(chan int, 1)}
			srv := planArchiveNode(t, ctx, agent)
			call := func(id byte, name string, request proto.Message) {
				t.Helper()
				payload, err := proto.Marshal(request)
				if err != nil {
					t.Fatal(err)
				}
				peer := keywire.Peer{Role: keywire.RoleMember, Key: keywire.Key{1}}
				if _, err := srv.Call(ctx, peer, state.KindCommand, [16]byte{id}, name, payload); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
			}
			const session = "sessionaaaaaaaaaaaaaaaaaaa"
			call(1, "session.create", &apppb.CreateSession{Id: session, Agent: "test", Title: "Home", Cwd: t.TempDir()})
			conn.writeMu.Lock()
			unlock := sync.OnceFunc(conn.writeMu.Unlock)
			defer unlock()
			if phase == "writing" {
				unlock()
			}
			call(2, "session.send", &apppb.SendMessage{SessionId: session, Text: "hello"})
			if phase == "queued" {
				for {
					conn.mu.Lock()
					asked := conn.plan.asked
					conn.mu.Unlock()
					if asked != 0 {
						break
					}
					if ctx.Err() != nil {
						t.Fatal("plan request never queued")
					}
					time.Sleep(time.Millisecond)
				}
			} else {
				select {
				case <-wire.entered:
				case <-ctx.Done():
					t.Fatal("plan write never began")
				}
			}
			call(3, "session.archive", &apppb.ArchiveSession{SessionId: session})
			unlock()
			close(wire.resume)
			select {
			case count := <-agent.done:
				if count != 0 {
					t.Fatalf("canceled read returned %d windows", count)
				}
			case <-ctx.Done():
				t.Fatal("canceled read kept waiting for a reply")
			}
			select {
			case <-wire.done:
				t.Fatal("archiving home closed the shared transport")
			default:
			}
			if phase == "queued" {
				select {
				case <-wire.entered:
					t.Fatal("canceled queued request reached the transport")
				default:
				}
			} else {
				var request message
				select {
				case frame := <-wire.out:
					if err := json.Unmarshal(frame, &request); err != nil || request.Method != planReadMethod {
						t.Fatalf("plan frame: %v, %v", request, err)
					}
				default:
					t.Fatal("started plan frame was abandoned")
				}
				wire.in <- []byte(`{"id":` + string(request.ID) + `,"result":` + limitUpdate + `}`)
			}
			wire.in <- []byte(`{"method":"turn/completed","params":{"threadId":"other","turn":{"id":"second"}}}`)
			select {
			case msg := <-provider:
				if msg.Method != "turn/completed" || !conn.alive() {
					t.Fatalf("provider lost its turn: %v", msg)
				}
			case <-ctx.Done():
				t.Fatal("provider never received completion")
			}
			if _, ok, err := srv.Get(ctx, "limits", "home:test"); err != nil || ok {
				t.Fatalf("canceled snapshot stored: %v, %v", ok, err)
			}
		})
	}
}

func TestCanceledPlanDiscardsDeliveredReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		agent, wire := planConnection()
		conn := agent.rpc
		defer conn.close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan int, 1)
		go func() {
			windows, _ := conn.readPlanLimits(ctx)
			done <- len(windows)
		}()
		var request message
		if err := json.Unmarshal(<-wire.out, &request); err != nil || request.Method != planReadMethod {
			t.Fatalf("plan request: %v, %v", request, err)
		}
		synctest.Wait()
		// Deliver directly to the waiting select and hold call's deferred
		// cleanup until cancellation reaches the read.
		conn.mu.Lock()
		conn.calls[conn.plan.asked] <- message{ID: request.ID, Result: []byte(limitUpdate)}
		cancel()
		conn.mu.Unlock()
		if count := <-done; count != 0 {
			t.Fatalf("canceled read returned %d windows", count)
		}
	})
}

func TestBlockedFrameStillTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		wire := newBlockedPlanWire()
		conn := newRPC(wire)
		defer conn.close()
		start := time.Now()
		err := conn.send(t.Context(), message{Method: planReadMethod})
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != writeTimeout {
			t.Fatalf("blocked write took %v: %v", time.Since(start), err)
		}
		synctest.Wait()
		if conn.alive() {
			t.Fatal("wedged connection survived the transport timeout")
		}
	})
}
