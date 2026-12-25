package app

import (
	"bytes"
	"context"
	"regexp"
	"sync/atomic"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	commandOutputChannel = "command.output"
	// maxCommandTail bounds what is sent of a command's output at first,
	// and each read after.
	maxCommandTail = 256 << 10
	// commandEvery is how often a followed command's output is looked at,
	// and commandFactsEvery how many looks pass between looks at how it
	// stands.
	commandEvery      = 500 * time.Millisecond
	commandFactsEvery = 4
	// maxCommandFollows bounds the commands followed at once.
	maxCommandFollows = 32
)

// taskName is what a task's name may be.
var taskName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// Recording is an Agent that keeps what its background commands print.
type Recording interface {
	// CommandOutput reads what background command task of s printed: from
	// byte at, at most max bytes, at below 0 reading the last max. ok is
	// false where the agent keeps none of it for s.
	CommandOutput(ctx context.Context, s SessionRef, task string, at int64, max int) (p Printed, ok bool, err error)
}

// Printed is a piece of a command's record: Data, from byte At of a record
// Size bytes long when read.
type Printed struct {
	Data     []byte
	At, Size int64
	// StopRun identifies a live run the agent can stop, even without output.
	StopRun string
}

// commandFollows counts the commands followed now.
var commandFollows atomic.Int32

// followCommand serves channel "command.output": what one of a session's
// background commands prints, while the channel is open.
func (a *App) followCommand(ctx context.Context, _ keywire.Peer, payload []byte, ch state.Channel) error {
	var open apppb.CommandOutputOpen
	if proto.Unmarshal(payload, &open) != nil || !validID(open.GetSession()) || !taskName.MatchString(open.GetTask()) {
		return &state.Rejection{Code: "bad_request", Message: "no such command"}
	}
	if commandFollows.Add(1) > maxCommandFollows {
		commandFollows.Add(-1)
		return &state.Rejection{Code: "busy", Message: "too many commands followed"}
	}
	defer commandFollows.Add(-1)
	r, agent, ok, err := a.lookup(ctx, open.GetSession())
	if err != nil {
		return err
	}
	if !ok {
		return &state.Rejection{Code: "not_found", Message: "no session " + open.GetSession()}
	}
	f := commandFollow{a: a, session: open.GetSession(), task: open.GetTask(), ref: r, at: -1}
	f.rec, _ = as[Recording](agent)
	_, f.stoppable = as[CommandStopping](agent)
	f.tasking, _ = as[Tasking](agent)
	facts, err := f.facts(ctx)
	if err != nil {
		return err
	}
	tick := time.NewTicker(commandEvery)
	defer tick.Stop()
	var sent *apppb.CommandOutput
	for n := 0; ; n++ {
		if n > 0 && n%commandFactsEvery == 0 {
			if facts, err = f.facts(ctx); err != nil {
				return err
			}
		}
		// Ended, what is read next is all there is.
		ended := facts.GetEnded()
		msg, err := f.read(ctx, facts)
		if err != nil {
			return err
		}
		if len(msg.GetOutput()) > 0 || msg.GetRestart() || !sameFacts(sent, msg) {
			b, err := proto.Marshal(msg)
			if err != nil {
				return err
			}
			if err := ch.Send(ctx, b); err != nil {
				return nil
			}
			sent = msg
		}
		if ended && len(msg.GetOutput()) < maxCommandTail {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// commandFollow is one command followed.
type commandFollow struct {
	a             *App
	session, task string
	ref           SessionRef
	rec           Recording
	stoppable     bool
	tasking       Tasking
	// at is the byte of its record read next; -1 before the first read.
	at int64
}

// facts are what the command is and how it stands, without output: a
// rejection for a task that is no command of the session's.
func (f *commandFollow) facts(ctx context.Context) (*apppb.CommandOutput, error) {
	run, end, ok, err := f.a.transcripts.command(ctx, f.session, f.task)
	if err != nil {
		return nil, err
	}
	if !ok || run.Kind != int32(apppb.ToolKind_TOOL_KIND_EXECUTE) {
		return nil, &state.Rejection{Code: "not_found", Message: "no such command"}
	}
	out := &apppb.CommandOutput{Command: run.Title, Cwd: f.ref.Cwd, SinceMs: run.Since}
	switch {
	case end != nil:
		out.Ended, out.Status, out.EndedMs = true, apppb.TaskStatus(end.Status), end.At
		if end.Exit != nil {
			out.ExitCode = new(*end.Exit)
		}
	case f.gone(ctx, run.Since):
		// Its process is gone, and with it the command, unsaid.
		out.Ended = true
	}
	return out, nil
}

// gone says whether the process that ran a command started at since has
// ended, as an agent that is Tasking says: one that cannot say runs on.
func (f *commandFollow) gone(ctx context.Context, since int64) bool {
	if f.tasking == nil {
		return false
	}
	live, err := f.tasking.Live(ctx)
	if err != nil {
		return false
	}
	at, ok := live[f.ref.Native]
	return !ok || since != 0 && !at.IsZero() && since < at.Add(-startSlack).UnixMilli()
}

// read is facts with what the command printed since the last read.
func (f *commandFollow) read(ctx context.Context, facts *apppb.CommandOutput) (*apppb.CommandOutput, error) {
	msg := proto.CloneOf(facts)
	if f.rec == nil {
		return msg, nil
	}
	p, ok, err := f.rec.CommandOutput(ctx, f.ref, f.task, f.at, maxCommandTail)
	if err == nil && f.stoppable && !facts.GetEnded() && len(p.StopRun) <= maxStopRun {
		msg.StopRun = p.StopRun
	}
	if err != nil || !ok {
		return msg, ctx.Err()
	}
	msg.Recorded = true
	if f.at >= 0 && p.Size < f.at {
		// Its record began again: from its last part.
		f.at = -1
		if p, _, err = f.rec.CommandOutput(ctx, f.ref, f.task, -1, maxCommandTail); err != nil {
			return msg, ctx.Err()
		}
	}
	data := p.Data
	if f.at < 0 {
		msg.Restart = true
		if p.At > 0 {
			// From the start of a line: the first is likely cut.
			msg.Truncated = true
			if i := bytes.IndexByte(data, '\n'); i >= 0 {
				data = data[i+1:]
			}
		}
	}
	msg.Output = data
	f.at = p.At + int64(len(p.Data))
	return msg, nil
}

// sameFacts says whether a and b say the same of their command, but its
// output.
func sameFacts(a, b *apppb.CommandOutput) bool {
	if a == nil {
		return false
	}
	x, y := proto.CloneOf(a), proto.CloneOf(b)
	x.Output, y.Output, x.Restart, y.Restart, x.Truncated, y.Truncated = nil, nil, false, false, false, false
	return proto.Equal(x, y)
}

// command is task as session's transcript names it, started and maybe
// ended: ok is false where it names no such task.
func (t *transcripts) command(ctx context.Context, session, task string) (runningTask, *endedTask, bool, error) {
	x, err := t.index(ctx, session)
	if err != nil || x == nil {
		return runningTask{}, nil, false, err
	}
	defer x.lock("command")()
	if err := x.refresh(ctx); err != nil {
		return runningTask{}, nil, false, err
	}
	run, end, ok := x.tasks.started(task)
	return run, end, ok, nil
}
