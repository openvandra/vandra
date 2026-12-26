package bridgewire

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Bowl42/modelwire/dialect"
	"github.com/Bowl42/modelwire/dialect/anthropic"
	"github.com/Bowl42/modelwire/dialect/openai/responses"
	"github.com/Bowl42/modelwire/neutral"
	"github.com/openvandra/vandra/internal/apppb"
)

// API is the modelwire chat API used on either side of a bridge.
type API = dialect.API[neutral.Request, neutral.Response, neutral.Event]

// Bridge events do not report every usage count, nor usage before content.
// Leave those fields unstated instead of inventing zero counts. A count the
// API has no field for is left out as well: a streamed Messages answer, and
// any Responses one, tells five-minute and one-hour cache writes only in
// total, and refusing the split would cost the answer its end.
var losses = dialect.WithResponseLoss("usage_unstated", "usage_field")

// Writer converts bridge events into sequential neutral parts. Content is bounded
// even for streaming: Responses includes complete items in its final event.
type Writer struct {
	api           *API
	w             http.ResponseWriter
	req           *neutral.Request
	desc          dialect.StreamDescriptor
	stream        *dialect.StreamWriter[neutral.Event]
	acc           neutral.Accumulator
	response      neutral.Response
	open          *neutral.Part
	index         int
	size          int
	started, done bool
	tools         map[string]neutral.Tool
	calls         map[string]called
}

func NewWriter(api *API, w http.ResponseWriter, req *neutral.Request) (*Writer, error) {
	var desc dialect.StreamDescriptor
	if req.Stream {
		var err error
		desc, err = api.DescribeStream(req, nil)
		if err != nil {
			return nil, err
		}
	}
	tools, calls := flattened(req)
	return &Writer{api: api, w: w, req: req, desc: desc, response: neutral.Response{ID: "resp_" + rand.Text(), Model: req.Model}, tools: tools, calls: calls}, nil
}

func (w *Writer) Done() bool { return w.done }
func (w *Writer) emit(e neutral.Event) error {
	if w.req.Stream {
		if err := w.stream.Write(e); err != nil {
			return err
		}
		err := http.NewResponseController(w.w).Flush()
		if errors.Is(err, http.ErrNotSupported) {
			return nil
		}
		return err
	}
	return w.acc.Add(e)
}
func (w *Writer) start() error {
	if w.started {
		return nil
	}
	w.started = true
	if w.req.Stream {
		w.api.ResponseHeader(w.w.Header(), w.desc)
		w.w.Header().Set("Cache-Control", "no-cache")
		w.stream = w.api.NewStreamWriter(w.w, w.desc, losses)
	}
	return w.emit(neutral.Event{Type: neutral.EventStart, Response: &w.response})
}
func (w *Writer) closePart() error {
	if w.open == nil {
		return nil
	}
	p := w.open
	w.open = nil
	err := w.emit(neutral.Event{Type: neutral.EventPartEnd, Index: w.index, Part: p})
	w.index++
	return err
}
func (w *Writer) piece(kind neutral.PartType, text, sig string) error {
	if w.open == nil || w.open.Type != kind {
		if err := w.closePart(); err != nil {
			return err
		}
		if err := w.start(); err != nil {
			return err
		}
		p := &neutral.Part{Type: kind}
		if kind == neutral.PartReasoning {
			p.Origin = w.api.Name()
			p.Reasoning = &neutral.Reasoning{Summary: w.api == responses.Responses}
		}
		w.open = p
		if err := w.emit(neutral.Event{Type: neutral.EventPartStart, Index: w.index, Part: p}); err != nil {
			return err
		}
	}
	d := &neutral.Delta{Text: text}
	if kind == neutral.PartReasoning {
		w.open.Reasoning.Text += text
		if sig != "" {
			if w.api == anthropic.Messages {
				w.open.Signature = sig
				d.Signature = sig
			} else {
				w.open.Reasoning.Encrypted = sig
				d.Encrypted = sig
			}
		}
	} else {
		w.open.Text += text
	}
	return w.emit(neutral.Event{Type: neutral.EventDelta, Index: w.index, Delta: d})
}
func (w *Writer) Send(ev *apppb.BridgeEvent) (err error) {
	if w.done {
		return errors.New("answer already ended")
	}
	defer func() {
		if err != nil {
			w.done = true
		}
	}()
	extra := 0
	switch e := ev.GetKind().(type) {
	case *apppb.BridgeEvent_Text:
		extra = len(e.Text)
	case *apppb.BridgeEvent_Thinking:
		extra = len(e.Thinking.GetText()) + len(e.Thinking.GetSignature())
	case *apppb.BridgeEvent_Call:
		extra = len(e.Call.GetId()) + len(e.Call.GetName()) + len(e.Call.GetArguments())
	}
	if extra > 16<<20-w.size || w.index >= MaxItems {
		return w.fail(&neutral.Error{Kind: neutral.ErrServer, Message: "answer exceeds output limit"})
	}
	w.size += extra
	switch e := ev.GetKind().(type) {
	case *apppb.BridgeEvent_Model:
		if !w.started {
			w.response.Model = e.Model
		}
	case *apppb.BridgeEvent_Usage:
		u := e.Usage
		w.response.Usage = &neutral.Usage{InputTokens: int(u.GetInput() + u.GetCacheRead() + u.GetCacheWrite()), OutputTokens: int(u.GetOutput()), CacheReadTokens: int(u.GetCacheRead()), CacheWriteTokens: cacheWrites(u), Reported: neutral.UsageInputTokens | neutral.UsageOutputTokens | neutral.UsageCacheReadTokens}
		if u.Reasoning != nil {
			w.response.Usage.ReasoningTokens = int(u.GetReasoning())
			w.response.Usage.Reported |= neutral.UsageReasoningTokens
		}
	case *apppb.BridgeEvent_Text:
		return w.piece(neutral.PartText, e.Text, "")
	case *apppb.BridgeEvent_Thinking:
		return w.piece(neutral.PartReasoning, e.Thinking.GetText(), e.Thinking.GetSignature())
	case *apppb.BridgeEvent_Call:
		return w.call(e.Call)
	case *apppb.BridgeEvent_Stop:
		return w.stop(e.Stop)
	case *apppb.BridgeEvent_Error:
		if !w.started && w.api == anthropic.Messages && e.Error.GetKind() == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA && e.Error.GetResetMs() > 0 {
			w.w.Header().Set("anthropic-ratelimit-unified-reset", strconv.FormatInt(e.Error.GetResetMs()/1000, 10))
		}
		return w.fail(Error(e.Error, w.api))
	default:
		return w.fail(&neutral.Error{Kind: neutral.ErrServer, Message: "unknown answer event"})
	}
	return nil
}
func (w *Writer) writeError(e *neutral.Error) error {
	if e.RetryAfter > 0 {
		w.w.Header().Set("Retry-After", strconv.FormatInt(int64((e.RetryAfter+time.Second-1)/time.Second), 10))
	}
	status, body := w.api.EncodeError(w.w.Header(), e)
	w.w.WriteHeader(status)
	_, err := w.w.Write(body)
	return err
}
func (w *Writer) fail(e *neutral.Error) error {
	w.done = true
	if w.started && w.req.Stream {
		if w.api == responses.Responses {
			// Responses clients wait for a terminal response event; a bare
			// error event can hide the lender's failure as a truncated stream.
			_, body := w.api.EncodeError(http.Header{}, e)
			var envelope struct{ Error json.RawMessage }
			_ = json.Unmarshal(body, &envelope)
			response := w.response
			response.Origin = responses.Name
			response.StopReason, response.StopDetail = neutral.StopOther, "failed"
			response.Extra.Set(responses.Name, "error", envelope.Error)
			return w.emit(neutral.Event{Type: neutral.EventEnd, Response: &response})
		}
		return w.emit(neutral.Event{Type: neutral.EventError, Error: e})
	}
	return w.writeError(e)
}

// cacheWrites are u's cache writes by lifetime, as the engine split them;
// where it did not, of no lifetime, which the requester is not told as a
// split of zeros.
func cacheWrites(u *apppb.BridgeUsage) map[string]int {
	if u.CacheWrite_5M == nil || u.CacheWrite_1H == nil || u.GetCacheWrite_5M()+u.GetCacheWrite_1H() != u.GetCacheWrite() {
		return map[string]int{"": int(u.GetCacheWrite())}
	}
	return map[string]int{"5m": int(u.GetCacheWrite_5M()), "1h": int(u.GetCacheWrite_1H())}
}
