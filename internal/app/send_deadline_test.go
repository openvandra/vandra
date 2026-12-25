package app

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// holdWrites holds the State's writes until the test ends or release is
// called, as a write that hangs would.
func holdWrites(f *fixture) (release func()) {
	held, done := make(chan struct{}), make(chan struct{})
	go func() {
		_ = f.srv.Update(f.ctx, func(state.Tx) error {
			close(held)
			<-done
			return nil
		})
	}()
	<-held
	var once bool
	release = func() {
		if !once {
			once = true
			close(done)
		}
	}
	f.t.Cleanup(release)
	return release
}

// A message whose command waited past its deadline for held writes is
// told timeout and never goes in late, so that a sender told it failed
// may send it again without its going twice.
func TestASendPastItsDeadlineIsToldTimeoutAndNeverRuns(t *testing.T) {
	defer func(d time.Duration) { commandDeadline = d }(commandDeadline)
	commandDeadline = time.Second
	f, _ := newMessagingFixture(t)
	// A device, as the browser is: its admission reads nothing the held
	// writes would hold, so the deadline runs from the send.
	peer := keywire.Peer{Key: keywire.Key{9}, Role: keywire.RoleMember}
	turns := f.session(sidA).GetTurns()
	payload, _ := proto.Marshal(&apppb.SendMessage{SessionId: sidA, Text: "late", SentId: "lateaaaaaaaaaaaaaaaaaaaaaa"})
	release := holdWrites(f)
	answered := make(chan error, 1)
	go func() {
		_, err := f.srv.Call(f.ctx, peer, state.KindCommand, [16]byte{9}, "session.send", payload)
		answered <- err
	}()
	time.Sleep(commandDeadline + 200*time.Millisecond)
	release()
	var fail *state.Failure
	if err := <-answered; !errors.As(err, &fail) || fail.Code != "timeout" {
		t.Fatalf("got %v, want a timeout failure", err)
	}
	time.Sleep(100 * time.Millisecond)
	if got := f.session(sidA).GetTurns(); got != turns || len(f.queue(sidA)) != 0 {
		t.Fatalf("the late message went in: %d turns, queue %v", got, f.queue(sidA))
	}
}

// message_send without a reply ends with an error, not a call that waits
// for as long as the Node's writes are held.
func TestMessageSendGivesUpOnHeldWrites(t *testing.T) {
	defer func(d time.Duration) { postWait = d }(postWait)
	postWait = 100 * time.Millisecond
	f, _ := newMessagingFixture(t)
	holdWrites(f)
	args, _ := json.Marshal(map[string]any{"to": f.app.sessionURI(sidB), "text": "fyi"})
	start := time.Now()
	_, err := f.app.sendTool(f.ctx, sidA, args)
	if err == nil || !strings.Contains(err.Error(), "not posted within") {
		t.Fatalf("got %v, want the post given up", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("gave up after %s", took)
	}
}
