package app_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/fakeagent"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// sentChannel keeps what a channel handler sends.
type sentChannel struct{ sent chan []byte }

func (c sentChannel) Send(ctx context.Context, b []byte) error {
	select {
	case c.sent <- b:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c sentChannel) Recv(ctx context.Context) ([]byte, error) {
	<-ctx.Done()
	return nil, io.EOF
}

func (sentChannel) Close() error { return nil }

func (c sentChannel) next(t *testing.T) *apppb.CommandOutput {
	t.Helper()
	select {
	case b := <-c.sent:
		m := &apppb.CommandOutput{}
		must(t, proto.Unmarshal(b, m))
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("nothing sent")
		return nil
	}
}

const commandTranscript = `{"id":"u1","role":"user","text":"go"}
{"id":"c1","role":"tool","call_id":"call-1","text":"make test"}
{"id":"r1","role":"result","call_id":"call-1","text":"running","task":"b1"}
{"id":"c2","role":"tool","call_id":"call-2","text":"review","delegate":true}
{"id":"r2","role":"result","call_id":"call-2","text":"started","task":"a2"}
`

// A command followed sends the last of what it printed, from a line's
// start, then what it prints next, then how it ended, and then ends.
func TestCommandOutputFollowsToItsEnd(t *testing.T) {
	f := sharing(t)
	writeTranscript(t, f, commandTranscript)
	out := f.agent.OutputPath("b1")
	must(t, os.MkdirAll(filepath.Dir(out), 0o700))
	var early strings.Builder
	for i := 0; early.Len() < 300<<10; i++ {
		fmt.Fprintf(&early, "line %d\n", i)
	}
	must(t, os.WriteFile(out, []byte(early.String()), 0o600))

	ch := sentChannel{sent: make(chan []byte, 16)}
	done := make(chan error, 1)
	go func() { done <- f.FollowCommand(f.ctx, sessionID, "b1", ch) }()

	first := ch.next(t)
	if !first.GetRestart() || !first.GetTruncated() || !first.GetRecorded() || first.GetEnded() {
		t.Fatalf("first is %+v", first)
	}
	if len(first.GetOutput()) > 256<<10 || !strings.HasPrefix(string(first.GetOutput()), "line ") || !strings.HasSuffix(early.String(), string(first.GetOutput())) {
		t.Fatalf("first holds %d bytes from %q", len(first.GetOutput()), first.GetOutput()[:16])
	}
	if first.GetCommand() != "make test" || first.GetCwd() == "" {
		t.Fatalf("first says %q in %q", first.GetCommand(), first.GetCwd())
	}

	file, err := os.OpenFile(out, os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	_, err = file.WriteString("more\n")
	must(t, err)
	must(t, file.Close())
	if next := ch.next(t); string(next.GetOutput()) != "more\n" || next.GetRestart() {
		t.Fatalf("next is %+v", next)
	}

	transcript, err := os.OpenFile(filepath.Join(f.agent.Dir, sessionID+".jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	_, err = transcript.WriteString(`{"id":"n1","role":"task","call_id":"call-1","task":"b1","text":"done"}` + "\n")
	must(t, err)
	must(t, transcript.Close())
	end := ch.next(t)
	if !end.GetEnded() || end.GetStatus() != apppb.TaskStatus_TASK_STATUS_COMPLETED {
		t.Fatalf("end is %+v", end)
	}
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("still following a command that ended")
	}
}

// Only a command the session's transcript started can be followed: not
// a task it never named, even with a record, nor a subagent, nor a name
// that is no task's.
func TestCommandOutputOnlyOfTheSessionsCommands(t *testing.T) {
	f := sharing(t)
	writeTranscript(t, f, commandTranscript)
	for _, task := range []string{"b9", "a2"} {
		out := f.agent.OutputPath(task)
		must(t, os.MkdirAll(filepath.Dir(out), 0o700))
		must(t, os.WriteFile(out, []byte("secret\n"), 0o600))
	}
	for task, code := range map[string]string{"b9": "not_found", "a2": "not_found", "../b1": "bad_request"} {
		ch := sentChannel{sent: make(chan []byte, 1)}
		refused(t, code, f.FollowCommand(f.ctx, sessionID, task, ch))
		if len(ch.sent) != 0 {
			t.Fatalf("%s: sent what it printed", task)
		}
	}
}

type stoppingCommands struct {
	fakeagent.Agent
	stopped []string
}

func (a *stoppingCommands) StopCommand(_ context.Context, s app.SessionRef, task, run string) error {
	a.stopped = append(a.stopped, s.ID+"/"+task+"/"+run)
	return nil
}

func TestCommandStopRequiresCapabilityAndLiveCommand(t *testing.T) {
	f := sharing(t)
	writeTranscript(t, f, commandTranscript)
	m := &apppb.StopCommand{Session: sessionID, Task: "b1", Run: "run"}
	refused(t, "unsupported", f.StopCommand(f.ctx, m))
	st := &stoppingCommands{Agent: f.agent}
	h := app.NewShareTest(st)
	must(t, h.Put(f.ctx, "sessions", sessionID, &apppb.Session{Id: sessionID, Agent: "fake", Cwd: t.TempDir(), State: apppb.SessionState_SESSION_STATE_IDLE}))
	for _, task := range []string{"missing", "a2"} {
		refused(t, "not_found", h.StopCommand(f.ctx, &apppb.StopCommand{Session: sessionID, Task: task, Run: "run"}))
	}
	must(t, h.StopCommand(f.ctx, m))
	writeTranscript(t, f, commandTranscript+`{"id":"n1","role":"task","call_id":"call-1","task":"b1","text":"done"}`+"\n")
	refused(t, "ended", h.StopCommand(f.ctx, m))
	if len(st.stopped) != 1 || st.stopped[0] != sessionID+"/b1/run" {
		t.Fatalf("agent received %v", st.stopped)
	}
}
