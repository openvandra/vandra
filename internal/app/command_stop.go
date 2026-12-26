package app

import (
	"context"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const maxStopRun = 256

// CommandStopping stops only the live run identified by Printed.StopRun.
// Agents must check the run again before sending the stop request.
type CommandStopping interface {
	StopCommand(ctx context.Context, s SessionRef, task, run string) error
}

func (a *App) stopCommand(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var in apppb.StopCommand
	if proto.Unmarshal(args, &in) != nil || !validID(in.GetSession()) || !taskName.MatchString(in.GetTask()) || in.GetRun() == "" || len(in.GetRun()) > maxStopRun {
		return nil, invalid("invalid background command")
	}
	ref, agent, ok, err := a.lookup(ctx, in.GetSession())
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &state.Rejection{Code: "not_found", Message: "no such session"}
	}
	st, ok := as[CommandStopping](agent)
	if !ok {
		return nil, &state.Rejection{Code: "unsupported", Message: "the agent cannot stop background commands"}
	}
	f := commandFollow{a: a, session: in.GetSession(), task: in.GetTask(), ref: ref}
	f.tasking, _ = as[Tasking](agent)
	facts, err := f.facts(ctx)
	if err != nil {
		return nil, err
	}
	if facts.GetEnded() {
		return nil, &state.Rejection{Code: "ended", Message: "the command has ended"}
	}
	if err := st.StopCommand(ctx, ref, in.GetTask(), in.GetRun()); err != nil {
		return nil, &state.Rejection{Code: "stop_failed", Message: err.Error()}
	}
	return nil, nil
}
