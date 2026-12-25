package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// recorder is the Output of turns in tests.
type recorder struct {
	mu       sync.Mutex
	live     []*apppb.Item
	dropped  []string
	asked    []*apppb.Request
	bound    []string
	applied  int
	commands [][]*apppb.Command
	calls    []string
	alive    atomic.Int64
	// answer is the option chosen for permissions; answers answer
	// questions.
	answer  string
	answers []*apppb.QuestionAnswer
	// call runs the turn's tools; nil fails them.
	call func(ctx context.Context, tool string, args json.RawMessage) (string, error)
	// onLive sees each live item as it comes.
	onLive func(*apppb.Item)
	// receipts are the execution receipts given; onReceipt sees each.
	receipts  []string
	onReceipt func(string)
}

func (r *recorder) Live(l app.Live) error {
	r.mu.Lock()
	if l.Item == nil {
		r.dropped = append(r.dropped, l.Replaces)
		r.mu.Unlock()
		return nil
	}
	r.live = append(r.live, l.Item)
	f := r.onLive
	r.mu.Unlock()
	if f != nil {
		f(l.Item)
	}
	return nil
}

func (r *recorder) Ask(ctx context.Context, req *apppb.Request) (app.Answer, error) {
	r.mu.Lock()
	r.asked = append(r.asked, req)
	r.mu.Unlock()
	if req.GetQuestions() != nil {
		return app.Answer{Answers: r.answers}, nil
	}
	return app.Answer{Option: r.answer}, nil
}

func (r *recorder) Bind(native string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bound = append(r.bound, native)
	return nil
}

func (r *recorder) Receipt(id string) error {
	if r.onReceipt != nil {
		r.onReceipt(id)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.receipts = append(r.receipts, id)
	return nil
}

func (r *recorder) Submitted() {}

func (r *recorder) Applied() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.applied++
	return nil
}

func (r *recorder) Alive()                                                      { r.alive.Add(1) }
func (r *recorder) Moved(string) error                                          { return nil }
func (r *recorder) Account(*apppb.AgentAccount, *apppb.AgentRestrictions) error { return nil }
func (r *recorder) Limits([]*apppb.LimitWindow) error                           { return nil }
func (r *recorder) Commands(list []*apppb.Command) error {
	r.mu.Lock()
	r.commands = append(r.commands, list)
	r.mu.Unlock()
	return nil
}

func (r *recorder) Call(ctx context.Context, tool string, args json.RawMessage) (string, error) {
	r.mu.Lock()
	r.calls = append(r.calls, tool+string(args))
	f := r.call
	r.mu.Unlock()
	if f == nil {
		return "", errors.New("no tools")
	}
	return f(ctx, tool, args)
}

func (r *recorder) liveIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ids []string
	for _, it := range r.live {
		ids = append(ids, it.GetId())
	}
	return ids
}

// show sums up an item for comparing.
func show(it *apppb.Item) string {
	switch k := it.GetKind().(type) {
	case *apppb.Item_User:
		return "user:" + k.User.GetText()
	case *apppb.Item_Agent:
		return "agent:" + k.Agent.GetText()
	case *apppb.Item_Reasoning:
		return "think:" + k.Reasoning.GetText()
	case *apppb.Item_ToolCall:
		c := k.ToolCall
		s := "call:" + c.GetTool() + ":" + c.GetTitle()
		if c.GetNodeTool() != "" {
			s += ":node"
		}
		return s
	case *apppb.Item_ToolResult:
		r := k.ToolResult
		return fmt.Sprintf("result:%v:%s", r.GetError(), strings.TrimSpace(r.GetOutput()))
	case *apppb.Item_Usage:
		u := k.Usage
		return fmt.Sprintf("usage:%d/%d", u.GetInput(), u.GetOutput())
	case *apppb.Item_Interruption:
		return "interrupted"
	case *apppb.Item_Compaction:
		return "compaction"
	case *apppb.Item_Notice:
		return fmt.Sprintf("notice:%v:%s", k.Notice.GetError(), k.Notice.GetText())
	}
	return "?"
}
