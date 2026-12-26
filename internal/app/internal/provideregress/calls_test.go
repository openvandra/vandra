package provideregress

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/broker"
)

func respondingProcess(t *testing.T, host *Host, reply string) *Process {
	client, peer := net.Pipe()
	process := host.Connect(client)
	t.Cleanup(process.Close)
	t.Cleanup(func() { _ = peer.Close() })
	go func() {
		decoder := json.NewDecoder(peer)
		for {
			var request struct{ ID int }
			if decoder.Decode(&request) != nil {
				return
			}
			if _, err := fmt.Fprintf(peer, "{\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":%s}\n", request.ID, reply); err != nil {
				return
			}
		}
	}()
	return process
}

func TestProviderBreaker(t *testing.T) {
	for _, dialect := range []string{"", "openai.chat"} {
		host, entry, _, _ := fixture(t, nil)
		reply := fmt.Sprintf(`{"models":[{"id":%q}],"fresh_ms":60000}`, strings.Repeat("x", 129))
		if dialect == "" {
			reply = `{"health":"ok","windows":[],"observed_at_ms":0,"balance":{"amount":"123456789012345678901234567890123","unit":"USD"}}`
		}
		process := respondingProcess(t, host, reply)
		denied := entry
		denied.Revision++
		for range 4 {
			if _, err := process.refresh(t.Context(), denied, dialect, 0); err != ErrDenied {
				t.Fatal("host refusal", err)
			}
		}
		for _, want := range []error{broker.ErrInvalid, broker.ErrInvalid, broker.ErrInvalid, broker.ErrOpen} {
			if _, err := process.refresh(t.Context(), entry, dialect, 0); err != want {
				t.Fatalf("%q: got %v, want %v", dialect, err, want)
			}
		}
	}
}

func TestPrepareFailures(t *testing.T) {
	host, entry, _, _ := fixture(t, nil)
	attempt := Attempt{ID: "attempt", Agent: "example", Dialect: "openai.chat", Model: "model"}
	prepare := func(ctx context.Context, process *Process, budget time.Duration) error {
		_, err := process.Prepare(ctx, entry, attempt, "session", []Destination{entry.Destination}, &entry.Destination, budget)
		return err
	}
	client, peer := net.Pipe()
	defer func() { _ = peer.Close() }()
	process := host.Connect(client)
	defer process.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := prepare(ctx, process, 0); err != context.Canceled {
		t.Fatal(err)
	}
	if err := prepare(t.Context(), process, time.Millisecond); err != ErrPrepareFailed {
		t.Fatal("timeout", err)
	}
	process.Close()
	if err := prepare(t.Context(), process, 0); err != ErrPrepareFailed {
		t.Fatal("disconnect", err)
	}
	host.broker.Reset()
	mismatch := respondingProcess(t, host, fmt.Sprintf(`{"destination":%q,"credential":true}`, strings.TrimSuffix(entry.Destination.base.String(), "/")+"/other"))
	for range 3 {
		if err := prepare(t.Context(), mismatch, 0); err != ErrPrepare {
			t.Fatal("pin", err)
		}
	}
	if err := prepare(t.Context(), mismatch, 0); err != ErrPrepareFailed {
		t.Fatal("breaker", err)
	}
	if _, err := mismatch.refresh(t.Context(), entry, "", 0); err != broker.ErrOpen {
		t.Fatal(err)
	}
}
