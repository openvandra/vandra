package claude

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
)

// run is a Claude Code answering one bridged conversation; conv is
// touched only by the request that holds it busy.
type run struct {
	sealMu  sync.Mutex
	sealKey []byte
	// claude is the Claude Code session answering, in work, the folder of
	// its conversation's key, with its transcript in project; dir is the
	// run's own.
	kept          *keptRun
	assistantUUID string
	claude        string
	p             *process
	// sessions is where Claude Code records its processes, for an Exit
	// to remove its run's records as it ends.
	sessions      string
	dir           string
	work          string
	project       string
	cleanup       func()
	frames        <-chan frame
	stopListening func()
	stopServing   func()
	cancel        context.CancelFunc
	closeOnce     sync.Once
	retryOwner    *Agent
	retryKey      string
	retryAnchor   string

	// settings digests how it was started to answer; model is the one it
	// was asked to answer with, "" for Claude Code's choice, whose window
	// windows keeps.
	settings string
	model    string
	// tools are the requester's names for the tools offered, by the name
	// Claude Code offers each under; offered are those tools, defs their
	// definitions' digests by the requester's names, base the settings but
	// for the tools.
	tools   map[string]string
	offered []app.Tool
	defs    map[string]string
	base    string
	windows *bridgeconv.Windows
	conv    bridgeconv.Conversation
	parking bridgeconv.Parking
	// points are its last stops, which a request sent again goes on from;
	// origin is where it started from, as its start is logged.
	points []point
	origin string
	// forkKeptID is the kept run ID whose folder this non-destructive side fork
	// shares (empty for non-forked runs). served counts completed turns on this
	// run so one-shot forks yield their pool slot first unless continued as a
	// real conversation. used tracks last activity for idle side-fork expiry
	// under Agent.mu.
	forkKeptID string
	served     int
	used       time.Time
	// failure is why its last request failed, as the log says.
	failure bridge.Cause
}

func imageBlock(img *apppb.BridgeImage) map[string]any {
	return map[string]any{"type": "image", "source": map[string]any{
		"type": "base64", "media_type": img.GetMediaType(), "data": base64.StdEncoding.EncodeToString(img.GetData()),
	}}
}

// isToolResultExtra reports whether text arriving beside tool results is not
// genuine user steering — blank text or only <system-reminder>...</system-reminder>
// blocks — so it folds onto the last tool result instead of being queued as a
// mid-turn user message.
func isToolResultExtra(text string) bool {
	s := strings.TrimSpace(text)
	const openTag, closeTag = "<system-reminder>", "</system-reminder>"
	for s != "" {
		if !strings.HasPrefix(s, openTag) {
			return false
		}
		end := strings.Index(s[len(openTag):], closeTag)
		if end < 0 {
			return false
		}
		s = strings.TrimSpace(s[len(openTag)+end+len(closeTag):])
	}
	return true
}

// foldToolResultExtras appends reminder-only or blank text parts arriving
// beside tool results onto the last pending tool answer, leaving genuine user
// steering (non-reminder text and images) in in.Message to stay outside
// tool_result.
func foldToolResultExtras(in *bridgeconv.Input, pending []string) {
	if len(in.Answers) == 0 || len(in.Message) == 0 || len(pending) == 0 {
		return
	}
	var extra []string
	var kept []bridgeconv.Part
	for _, part := range in.Message {
		if part.Image == nil && isToolResultExtra(part.Text) {
			extra = append(extra, part.Text)
		} else {
			kept = append(kept, part)
		}
	}
	if len(extra) == 0 {
		return
	}
	last := pending[len(pending)-1]
	a := in.Answers[last]
	a.Text += "\n\n" + strings.Join(extra, "\n\n")
	in.Answers[last] = a
	in.Message = kept
}

// give hands Claude Code the request's input. Reminder-only blocks beside tool
// results fold onto the last pending tool answer; genuine user steering is sent
// as a user frame before delivering the parked tool answers so Claude Code
// queues it outside tool_result rather than folding it into untrusted tool
// output.
func (r *run) give(in bridgeconv.Input) error {
	foldToolResultExtras(&in, r.conv.Pending())
	if len(in.Message) != 0 {
		content := make([]any, 0, len(in.Message))
		for _, part := range in.Message {
			if part.Image != nil {
				content = append(content, imageBlock(part.Image))
			} else {
				content = append(content, map[string]any{"type": "text", "text": part.Text})
			}
		}
		if err := r.send(content); err != nil {
			return err
		}
	}
	for id, a := range in.Answers {
		r.parking.Deliver(id, a)
	}
	return nil
}

// send gives Claude Code a message from the user.
func (r *run) send(content []any) error {
	return r.p.send(map[string]any{
		"type": "user", "uuid": newID(), "session_id": "", "parent_tool_use_id": nil,
		"message": map[string]any{"role": "user", "content": content},
		"origin":  map[string]any{"kind": "human"},
	})
}

func (r *run) Conv() *bridgeconv.Conversation { return &r.conv }
func (r *run) Origin() string                 { return r.origin }
func (r *run) Alive() bool                    { return r.p != nil && r.p.alive() }
func (r *run) Close()                         { r.close() }
func (r *run) EvictFirst() bool {
	return r.forkKeptID != "" && r.served <= 1 && len(r.conv.Pending()) == 0
}

func (r *run) close() {
	r.closeOnce.Do(func() {
		r.clearSealKey()
		// Native runs between turns finish writing before their process ends.
		if r.p != nil {
			r.stopListening()
			if r.nativeCheckpointReady() {
				r.p.close()
			} else {
				// End the process before cancelling parked handlers, and at
				// once: told to end, Claude Code would take its calls for
				// interrupted and ask the model again.
				r.p.abort()
			}
			r.cancel()
			r.stopServing()
			removeSessionRecords(r.sessions, r.p.h.Pid)
		}
		if r.dir != "" && r.kept == nil {
			_ = os.RemoveAll(r.dir)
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

func (r *run) clearSealKey() {
	r.sealMu.Lock()
	defer r.sealMu.Unlock()
	clear(r.sealKey)
	r.sealKey = nil
}
