package agentplugin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const textProtocol = "text/1"

var errText = errors.New("text processing failed")

// TextPlugin shares the process supervisor, but has no agent callbacks.
type TextPlugin struct{ plugin *Plugin }

func NewTextPlugin(argv []string) *TextPlugin {
	return &TextPlugin{plugin: &Plugin{name: "text", argv: argv, textOnly: true, log: slog.New(slog.DiscardHandler)}}
}
func (p *TextPlugin) Close() { p.plugin.Close() }

func (p *TextPlugin) Process(ctx context.Context, r *apppb.TextRequest) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var reply apppb.TextResult
	if err := p.plugin.call(ctx, "process", r, &reply); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errText
	}
	return reply.Text, nil
}

func refuseTextCall(context.Context, string, json.RawMessage) (proto.Message, error) {
	return nil, errNotFound
}

// ServeText answers only text/1. The processor's errors may contain input,
// endpoint credentials or a provider response. Never forward their text.
func ServeText(r io.Reader, w io.Writer, process app.TextProcessor) error {
	var ready atomic.Bool
	c := newConn(r, w, func(ctx context.Context, method string, params json.RawMessage) (proto.Message, error) {
		decode := protojson.UnmarshalOptions{DiscardUnknown: true}
		switch method {
		case "initialize":
			var init apppb.TextProtocol
			if decode.Unmarshal(params, &init) != nil || init.Protocol != textProtocol || !ready.CompareAndSwap(false, true) {
				return nil, errText
			}
			return &init, nil
		case "process":
			var req apppb.TextRequest
			if !ready.Load() || decode.Unmarshal(params, &req) != nil || len(req.Text) > 256<<10 || req.Text == "" || req.Source == "" || req.Target == "" || (req.Direction != "in" && req.Direction != "out") {
				return nil, errText
			}
			ctx, cancel := context.WithTimeout(ctx, callTimeout)
			defer cancel()
			result, err := process(ctx, &req)
			if err != nil || len(result) > 256<<10 {
				return nil, errText
			}
			return &apppb.TextResult{Text: result}, nil
		}
		return nil, errNotFound
	})
	if err := c.run(); !errors.Is(err, ErrStopped) {
		return err
	}
	return nil
}
