package claude

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
	"github.com/Bowl42/vandra/internal/apppb"
)

// endGrace bounds waiting, once an answer has ended, for Claude Code to
// close its turn.
const endGrace = 5 * time.Second

// run is a Claude Code answering one bridged conversation; conv is
// touched only by the request that holds it busy.
type run struct {
	// claude is the Claude Code session answering; seeded, the copy of
	// its caller's record it was forked from, until it answered.
	claude        string
	seeded        string
	p             *process
	dir           string
	project       string
	cleanup       func()
	frames        <-chan frame
	stopListening func()
	stopServing   func()
	cancel        context.CancelFunc
	closeOnce     sync.Once

	// settings digests how it was started to answer; model is the one it
	// was asked to answer with, "" for Claude Code's choice, whose window
	// windows keeps.
	settings string
	model    string
	// tools are the requester's names for the tools offered, by the name
	// Claude Code offers each under.
	tools   map[string]string
	windows *bridgeconv.Windows
	// unclosed is set while Claude Code may still close a turn the model
	// finished: its closing is not the next answer's.
	unclosed bool

	conv    bridgeconv.Conversation
	parking bridgeconv.Parking

	// records, where its caller keeps them, are its records, the run's own
	// given with each answer; sent is how much of it was given; unkept
	// says no more is.
	records app.RecordStore
	sent    int64
	unkept  bool
	// said is the id of the model's last message, lastBlock the index of
	// its last block.
	said      string
	lastBlock int
	// work is the run's working directory, removed with it, where it is
	// not dir; linked says project links to dir.
	work   string
	linked bool
}

func imageBlock(img *apppb.BridgeImage) map[string]any {
	return map[string]any{"type": "image", "source": map[string]any{
		"type": "base64", "media_type": img.GetMediaType(), "data": base64.StdEncoding.EncodeToString(img.GetData()),
	}}
}

// give hands Claude Code the request's input.
func (r *run) give(in bridgeconv.Input) error {
	for id, a := range in.Answers {
		r.parking.Deliver(id, a)
	}
	if in.Message == nil {
		return nil
	}
	content := make([]any, 0, len(in.Message))
	for _, part := range in.Message {
		if part.Image != nil {
			content = append(content, imageBlock(part.Image))
		} else {
			content = append(content, map[string]any{"type": "text", "text": part.Text})
		}
	}
	return r.p.send(map[string]any{
		"type": "user", "uuid": newID(), "session_id": "", "parent_tool_use_id": nil,
		"message": map[string]any{"role": "user", "content": content},
		"origin":  map[string]any{"kind": "human"},
	})
}

func (r *run) Conv() *bridgeconv.Conversation { return &r.conv }
func (r *run) Alive() bool                    { return r.p != nil && r.p.alive() }
func (r *run) Close()                         { r.close() }

func (r *run) close() {
	r.closeOnce.Do(func() {
		// Nothing of the run outlives it: its caller keeps its record.
		if r.p != nil {
			r.cancel()
			r.stopListening()
			r.p.kill()
			r.stopServing()
		}
		if r.linked {
			_ = os.Remove(r.project)
		} else if r.project != "" {
			_ = os.RemoveAll(r.project)
		}
		if r.dir != "" {
			_ = os.RemoveAll(r.dir)
		}
		if r.work != "" && r.work != r.dir {
			_ = os.RemoveAll(r.work)
		}
		if r.cleanup != nil {
			r.cleanup()
		}
	})
}

// engineOutput parks the calls Claude Code makes of the requester's tools
// until their results come.
type engineOutput struct{ r *run }

func (o *engineOutput) Call(ctx context.Context, _ string, args json.RawMessage) (string, error) {
	text, _, err := o.callWithImages(ctx, args)
	return text, err
}

func (o *engineOutput) callWithImages(ctx context.Context, _ json.RawMessage) (string, []*apppb.BridgeImage, error) {
	id := app.CallOf(ctx)
	if id == "" {
		return "", nil, errors.New("the tool call could not be matched to the model's")
	}
	a, err := o.r.parking.Wait(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if a.Failed {
		return "", a.Images, errors.New(a.Text)
	}
	return a.Text, a.Images, nil
}

func (*engineOutput) Live(app.Live) error { return nil }
func (*engineOutput) Ask(context.Context, *apppb.Request) (app.Answer, error) {
	return app.Answer{}, errors.New("claude: a bridged turn asks nobody")
}
func (*engineOutput) Bind(string) error { return nil }
func (*engineOutput) Submitted()        {}

func (*engineOutput) Applied() error                                              { return nil }
func (*engineOutput) Alive()                                                      {}
func (*engineOutput) Moved(string) error                                          { return nil }
func (*engineOutput) Commands([]*apppb.Command) error                             { return nil }
func (*engineOutput) Account(*apppb.AgentAccount, *apppb.AgentRestrictions) error { return nil }
func (*engineOutput) Limits([]*apppb.LimitWindow) error                           { return nil }
