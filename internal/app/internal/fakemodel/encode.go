package fakemodel

import (
	"bytes"
	"io"
	"net/http"
	"time"

	"github.com/Bowl42/modelwire/dialect"
	"github.com/Bowl42/modelwire/neutral"
)

type chatAPI = dialect.API[neutral.Request, neutral.Response, neutral.Event]

func modelError(api *chatAPI, w http.ResponseWriter, status int, message string) {
	// Decode the synthetic status through the API to obtain its classification.
	e := api.ReadError(&http.Response{StatusCode: status, Header: http.Header{}, Body: http.NoBody})
	e.Message = message
	code, body := api.EncodeError(w.Header(), e)
	w.WriteHeader(code)
	_, _ = w.Write(body)
}

// pacing streams each part in pieces deltas, pace apart; zero is three,
// at once.
type pacing struct {
	pieces int
	pace   time.Duration
	cut    bool
}

// encodeReply uses the same encoders as the bridge, with fragmented deltas to
// exercise the agents' stream handling against a synthetic model.
func encodeReply(api *chatAPI, w http.ResponseWriter, stream bool, resp *neutral.Response, pc pacing) {
	if pc.pieces == 0 {
		pc.pieces = 3
	}
	opts := dialect.WithResponseLoss("usage_unstated")
	if !stream {
		body, _, err := api.EncodeResponse(w.Header(), resp, opts)
		if err != nil {
			modelError(api, w, 500, err.Error())
			return
		}
		_, _ = w.Write(body)
		return
	}
	d, err := api.DescribeStream(&neutral.Request{Stream: true}, nil)
	if err != nil {
		modelError(api, w, 500, err.Error())
		return
	}
	api.ResponseHeader(w.Header(), d)
	sw := api.NewStreamWriter(w, d, opts)
	send := func(e neutral.Event) bool {
		if sw.Write(e) != nil {
			return false
		}
		w.(http.Flusher).Flush()
		return true
	}
	if !send(neutral.Event{Type: neutral.EventStart, Response: &neutral.Response{ID: resp.ID, Model: resp.Model}}) {
		return
	}
	for i, p := range resp.Parts {
		start := p
		text := ""
		switch p.Type {
		case neutral.PartText:
			text = p.Text
			start.Text = ""
		case neutral.PartReasoning:
			r := *p.Reasoning
			text = r.Text
			r.Text = ""
			start.Reasoning = &r
			start.Signature = ""
		case neutral.PartToolCall:
			c := *p.ToolCall
			text = string(c.Arguments)
			if c.Freeform {
				text = c.Input
			}
			c.Arguments = nil
			c.Input = ""
			start.ToolCall = &c
		}
		if !send(neutral.Event{Type: neutral.EventPartStart, Index: i, Part: &start}) {
			return
		}
		for _, s := range chunks(text, pc.pieces) {
			if pc.pace > 0 {
				time.Sleep(pc.pace)
			}
			if !send(neutral.Event{Type: neutral.EventDelta, Index: i, Delta: &neutral.Delta{Text: s}}) {
				return
			}
		}
		if p.Signature != "" {
			if !send(neutral.Event{Type: neutral.EventDelta, Index: i, Delta: &neutral.Delta{Signature: p.Signature}}) {
				return
			}
		}
		if !send(neutral.Event{Type: neutral.EventPartEnd, Index: i, Part: &p}) {
			return
		}
	}
	if pc.cut {
		return
	}
	if !send(neutral.Event{Type: neutral.EventEnd, Response: resp}) {
		return
	}
	_ = sw.Close()
	w.(http.Flusher).Flush()
}

func decodeReply(api *chatAPI, body []byte) (*neutral.Response, error) {
	return api.ReadResponse(&http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(body))})
}
