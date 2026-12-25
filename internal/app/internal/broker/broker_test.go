package broker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestApprovalRecovery(t *testing.T) {
	instance := new(Instance)
	for _, test := range []struct {
		reply     string
		confirmed bool
		want      string
	}{
		{"allow", false, "abstain"}, {"allow", true, "allow"}, {"deny", false, "deny"}, {"ask", false, "ask"}, {"invalid", true, "ask"},
	} {
		got := Decide(t.Context(), instance, Invocation{Method: Approval, Start: time.Now()}, func() bool { return test.confirmed }, func(context.Context) (string, error) { return test.reply, nil })
		if got != test.want {
			t.Fatalf("%+v got %s", test, got)
		}
	}
	stats := new(apppb.PluginStats)
	instance.Stats(stats)
	if len(stats.Latency) != 1 || stats.Latency[0].Outcomes["invalid"] != 1 {
		t.Fatal(stats)
	}
}

func TestAbandonedCallsHoldSlots(t *testing.T) {
	instance := new(Instance)
	release := make(chan struct{})
	defer close(release)
	for range Slots {
		ctx, cancel := context.WithCancel(t.Context())
		_, err := Call(ctx, instance, Invocation{Method: Route, Start: time.Now()}, func(context.Context) (bool, error) { cancel(); <-release; return true, nil })
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	_, err := Call(t.Context(), instance, Invocation{Method: Route, Start: time.Now()}, func(context.Context) (bool, error) { return true, nil })
	if !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
}

func TestDeadlineAndChain(t *testing.T) {
	instance := new(Instance)
	run := func(context.Context) (bool, error) { return true, nil }
	if _, err := Call(t.Context(), instance, Invocation{Method: Route, Start: time.Now().Add(-time.Second)}, run); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	invocation := Invocation{Method: Route, Start: time.Now()}
	_, err := Call(t.Context(), instance, invocation, func(ctx context.Context) (bool, error) { return Call(ctx, instance, invocation, run) })
	if !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestHalfOpen(t *testing.T) {
	var state breaker
	now := time.Now()
	for range 3 {
		state.record(now, state.admit(now), "crash", false)
	}
	if state.admit(now) != 0 {
		t.Fatal("breaker stayed closed")
	}
	now = now.Add(time.Minute)
	probe := state.admit(now)
	if probe == 0 || state.admit(now) != 0 {
		t.Fatal("probe not exclusive")
	}
	state.record(now, probe, "timeout", true)
	if state.admit(now.Add(time.Minute)) != 0 {
		t.Fatal("backoff did not double")
	}
	now = now.Add(2 * time.Minute)
	state.record(now, state.admit(now), "decided", false)
	if state.admit(now) == 0 {
		t.Fatal("successful probe did not close breaker")
	}
}

func TestCrashesTripBreakerUntilRestart(t *testing.T) {
	instance := new(Instance)
	for range 3 {
		_, err := Call(t.Context(), instance, Invocation{Method: Route, Start: time.Now()}, func(context.Context) (bool, error) { panic("synthetic crash") })
		if !errors.Is(err, ErrUnavailable) {
			t.Fatal(err)
		}
	}
	run := func(context.Context) (bool, error) { return true, nil }
	if _, err := Call(t.Context(), instance, Invocation{Method: Route, Start: time.Now()}, run); !errors.Is(err, ErrOpen) {
		t.Fatal(err)
	}
	instance.Reset()
	if ok, err := Call(t.Context(), instance, Invocation{Method: Route, Start: time.Now()}, run); !ok || err != nil {
		t.Fatal(err)
	}
}

type pipes struct {
	reader, writer *os.File
}

func (pipe pipes) Read(data []byte) (int, error)  { return pipe.reader.Read(data) }
func (pipe pipes) Write(data []byte) (int, error) { return pipe.writer.Write(data) }
func (pipe pipes) Close() error                   { return errors.Join(pipe.reader.Close(), pipe.writer.Close()) }

func echo(test testing.TB, instance *Instance) *Envelope {
	requests, send, err := os.Pipe()
	if err != nil {
		test.Fatal(err)
	}
	replies, respond, err := os.Pipe()
	if err != nil {
		test.Fatal(err)
	}
	client, server := pipes{replies, send}, pipes{requests, respond}
	go func() {
		defer func() { _ = server.Close() }()
		reader := bufio.NewReader(server)
		for {
			line, err := reader.ReadSlice('\n')
			if err != nil {
				return
			}
			var request frame
			if json.Unmarshal(line, &request) != nil {
				return
			}
			if _, err := fmt.Fprintf(server, "{\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":true}\n", request.ID); err != nil {
				return
			}
		}
	}()
	return Connect(instance, client)
}

func TestPartialFrameClosesConnection(t *testing.T) {
	instance := new(Instance)
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	link := Connect(instance, client)
	defer link.Close()
	go func() { _, _ = server.Read(make([]byte, 5)) }()
	_, err := link.Invoke(t.Context(), Invocation{Method: Route, Start: time.Now(), Budget: 50 * time.Millisecond}, json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("blocked write succeeded")
	}
	select {
	case <-link.closed:
	case <-time.After(time.Second):
		t.Fatal("partial frame left connection live")
	}
	back := echo(t, instance)
	defer back.Close()
	result, err := back.Invoke(t.Context(), Invocation{Method: Route, Start: time.Now()}, json.RawMessage(`{}`))
	if err != nil || string(result) != "true" {
		t.Fatal(string(result), err)
	}
}

func BenchmarkBroker(b *testing.B) {
	for _, transport := range []string{"inproc", "envelope"} {
		b.Run(transport, func(b *testing.B) {
			instance := new(Instance)
			var link *Envelope
			if transport == "envelope" {
				link = echo(b, instance)
				defer link.Close()
			}
			var workers sync.WaitGroup
			times := make([]time.Duration, min(b.N, 65536))
			b.ResetTimer()
			for worker := range 16 {
				workers.Go(func() {
					parent, cancel := context.WithCancel(b.Context())
					defer cancel()
					for index := worker; index < b.N; index += 16 {
						invocation := Invocation{Method: Route, Start: time.Now()}
						var err error
						if link == nil {
							_, err = Call(parent, instance, invocation, func(context.Context) (bool, error) { return true, nil })
						} else {
							_, err = link.Invoke(parent, invocation, json.RawMessage(`{}`))
						}
						times[index%len(times)] = time.Since(invocation.Start)
						if err != nil {
							b.Error(err)
							return
						}
					}
				})
			}
			workers.Wait()
			b.StopTimer()
			slices.Sort(times)
			p99 := times[(len(times)*99-1)/100]
			b.ReportMetric(float64(p99)/float64(time.Microsecond), "p99-us")
			limit := 50 * time.Microsecond
			if link != nil {
				limit = time.Millisecond
			}
			if len(times) >= 1000 && p99 >= limit {
				b.Errorf("p99 %s reached %s", p99, limit)
			}
		})
	}
}

func TestHalfOpenIgnoresLateSuccess(t *testing.T) {
	for _, failure := range []error{ErrInvalid, context.Canceled} {
		var instance Instance
		now := time.Now()
		instance.breaker = breaker{generation: 1, until: now, delay: time.Minute}
		instance.closedGeneration.Store(^uint64(0))
		ticket := instance.breaker.admit(now)
		instance.fast.Add(1)
		instance.finish(Invocation{Method: Route, Start: now}, 0, now.Add(time.Second), failure, ticket)
		if instance.breaker.until.IsZero() || instance.breaker.probe || instance.fast.Load() != 0 {
			t.Fatalf("stale success settled probe: %v", failure)
		}
		if failure == ErrInvalid && !instance.breaker.until.After(now) {
			t.Fatal("failed probe did not reopen circuit")
		}
	}
}

func TestHostRepliesUnderBackpressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		link := ConnectHost(new(Instance), client, func(context.Context, Method, json.RawMessage, bool) (json.RawMessage, string) {
			return json.RawMessage(`true`), ""
		})
		defer link.Close()
		done := make(chan error, Slots)
		for range Slots {
			go func() {
				_, err := link.Invoke(t.Context(), Invocation{Method: Models, Start: time.Now()}, json.RawMessage(`{}`))
				done <- err
			}()
		}
		// Hold the writer while the plugin requests all its host replies.
		synctest.Wait()
		encoder, decoder := json.NewEncoder(peer), json.NewDecoder(peer)
		for i := range Slots + 2 {
			if err := encoder.Encode(frame{Version: "2.0", ID: uint64(i + 1), Method: "host/egress.fetch", Params: json.RawMessage(`{}`)}); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		for range 2*Slots + 2 {
			var request frame
			if err := decoder.Decode(&request); err != nil {
				t.Fatal(err)
			}
			if request.Method == Models {
				if err := encoder.Encode(frame{Version: "2.0", ID: request.ID, Result: json.RawMessage(`true`)}); err != nil {
					t.Fatal(err)
				}
			} else if string(request.Result) != "true" {
				t.Fatal("missing host reply")
			}
		}
		for range Slots {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
	})
}
