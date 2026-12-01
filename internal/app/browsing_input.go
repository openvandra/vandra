package app

import (
	"context"
	"errors"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/browser"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Read ahead while the source applies input, so consecutive moves can
// converge on the latest position rather than replaying a stale path.
// Button, key and composition boundaries always retain their order.
const maxBrowserInputs = 32

type browserInputResult struct {
	input *apppb.BrowserInput
	err   error
}

func readBrowserInput(ctx context.Context, ch state.Channel) browserInputResult {
	data, err := ch.Recv(ctx)
	var in apppb.BrowserInput
	if err == nil && proto.Unmarshal(data, &in) != nil {
		err = invalid("malformed browser input")
	}
	return browserInputResult{input: &in, err: err}
}

// Read only while motion is being applied. A cancelled read still retains
// any input it already consumed; keys and button edges cannot be dropped.
func receiveBrowserInputs(ctx context.Context, ch state.Channel, limit int) <-chan []browserInputResult {
	done := make(chan []browserInputResult, 1)
	go func() {
		inputs := make([]browserInputResult, 0, limit)
		for len(inputs) < limit && ctx.Err() == nil {
			next := readBrowserInput(ctx, ch)
			if next.err != nil && errors.Is(next.err, ctx.Err()) {
				break
			}
			inputs = append(inputs, next)
			if next.err != nil {
				break
			}
		}
		done <- inputs
	}()
	return done
}

// mergeBrowserInput combines only adjacent interchangeable input. Wheel
// totals survive coalescing, and a changed target or modifier is a boundary.
func mergeBrowserInput(previous, next *apppb.BrowserInput) bool {
	if p, n := previous.GetPointer(), next.GetPointer(); p != nil && n != nil && p.GetType() == "move" && n.GetType() == "move" && p.GetButtons() == n.GetButtons() && p.GetModifiers() == n.GetModifiers() {
		previous.Kind = next.Kind
		return true
	}
	if p, n := previous.GetWheel(), next.GetWheel(); p != nil && n != nil && p.GetX() == n.GetX() && p.GetY() == n.GetY() && p.GetModifiers() == n.GetModifiers() {
		p.DeltaX += n.GetDeltaX()
		p.DeltaY += n.GetDeltaY()
		return true
	}
	return false
}

// take passes viewer v's input to the page, in order, until it ends.
func (t *tab) take(ctx context.Context, v *viewer, ch state.Channel) error {
	var pending []browserInputResult
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var next browserInputResult
		if len(pending) == 0 {
			// An isolated event uses the original synchronous path.
			next = readBrowserInput(ctx, ch)
		} else {
			next = pending[0]
			pending[0] = browserInputResult{}
			pending = pending[1:]
		}
		if next.err != nil {
			return next.err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		in := next.input
		for len(pending) > 0 && pending[0].err == nil && mergeBrowserInput(in, pending[0].input) {
			pending[0] = browserInputResult{}
			pending = pending[1:]
		}
		var ahead <-chan []browserInputResult
		var stopReading context.CancelFunc
		if p := in.GetPointer(); (in.GetWheel() != nil || p != nil && p.GetType() == "move") && len(pending) < maxBrowserInputs {
			reading, stop := context.WithCancel(ctx)
			stopReading = stop
			ahead = receiveBrowserInputs(reading, ch, maxBrowserInputs-len(pending))
		}
		cctx, stop := context.WithTimeout(ctx, browserCall)
		err := t.input(cctx, v, in)
		stop()
		if ahead != nil {
			stopReading()
			pending = append(pending, (<-ahead)...)
		}
		if err != nil && ctx.Err() == nil {
			var refused *browser.Error
			if !errors.As(err, &refused) {
				return err
			}
		}
	}
}
