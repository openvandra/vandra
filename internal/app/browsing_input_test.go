package app

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestInputCoalescingPreservesEdgesAndWheelTotals(t *testing.T) {
	move := func(x float64, buttons int32) *apppb.BrowserInput {
		return &apppb.BrowserInput{Kind: &apppb.BrowserInput_Pointer{Pointer: &apppb.BrowserPointer{Type: "move", X: x, Buttons: buttons}}}
	}
	first := move(1, 1)
	if !mergeBrowserInput(first, move(20, 1)) || first.GetPointer().GetX() != 20 {
		t.Fatal("drag did not converge on latest position")
	}
	if mergeBrowserInput(first, move(30, 0)) {
		t.Fatal("release boundary lost")
	}
	down := &apppb.BrowserInput{Kind: &apppb.BrowserInput_Pointer{Pointer: &apppb.BrowserPointer{Type: "down", Buttons: 1}}}
	if mergeBrowserInput(down, move(40, 1)) || mergeBrowserInput(first, down) {
		t.Fatal("button edge lost")
	}
	wheel := func(x, dx, dy float64) *apppb.BrowserInput {
		return &apppb.BrowserInput{Kind: &apppb.BrowserInput_Wheel{Wheel: &apppb.BrowserWheel{X: x, DeltaX: dx, DeltaY: dy}}}
	}
	scroll := wheel(10, 0, 20)
	if !mergeBrowserInput(scroll, wheel(10, 2, 30)) || scroll.GetWheel().GetDeltaY() != 50 || scroll.GetWheel().GetDeltaX() != 2 {
		t.Fatal("wheel distance lost")
	}
	if mergeBrowserInput(scroll, wheel(20, 0, 1)) {
		t.Fatal("scroll target boundary lost")
	}
	key := &apppb.BrowserInput{Kind: &apppb.BrowserInput_Key{Key: &apppb.BrowserKey{Type: "down", Key: "a"}}}
	if mergeBrowserInput(key, key) || mergeBrowserInput(first, key) {
		t.Fatal("key boundary lost")
	}
}

func TestInputReadAheadIsBoundedAndStopsWithTheView(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := newPipeChannel()
	inputs := receiveBrowserInputs(ctx, ch.server(), maxBrowserInputs)
	encoded, _ := proto.Marshal(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Text{Text: "x"}})
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		for range maxBrowserInputs * 2 {
			select {
			case ch.toServer <- encoded:
			case <-ctx.Done():
				return
			}
		}
	}()
	select {
	case batch := <-inputs:
		if len(batch) != maxBrowserInputs {
			t.Fatalf("read %d inputs", len(batch))
		}
	case <-time.After(time.Second):
		t.Fatal("input batch did not reach its bound")
	}
	select {
	case <-sent:
		t.Fatal("receiver read past its bound")
	default:
	}
	cancel()
	select {
	case <-sent:
	case <-time.After(time.Second):
		t.Fatal("sender did not stop")
	}
	// A terminal receive error survives read-ahead.
	done := newPipeChannel()
	close(done.toServer)
	result := <-receiveBrowserInputs(context.Background(), done.server(), maxBrowserInputs)
	if len(result) != 1 || result[0].err != io.EOF {
		t.Fatalf("terminal input error: %v", result)
	}
}

// Ending a read-ahead window must retain a button release it just read.
type cancellingInputChannel struct {
	state.Channel
	cancel context.CancelFunc
}

func (c cancellingInputChannel) Recv(ctx context.Context) ([]byte, error) {
	data, err := c.Channel.Recv(ctx)
	c.cancel()
	return data, err
}
func TestReadAheadRetainsAnEdgeRacingCancellation(t *testing.T) {
	for _, malformed := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		ch := newPipeChannel()
		data, _ := proto.Marshal(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Pointer{Pointer: &apppb.BrowserPointer{Type: "up"}}})
		if malformed {
			data = []byte{0xff}
		}
		go func() { ch.toServer <- data }()
		batch := <-receiveBrowserInputs(ctx, cancellingInputChannel{Channel: ch.server(), cancel: cancel}, maxBrowserInputs)
		cancel()
		if len(batch) != 1 {
			t.Fatalf("accepted input lost on cancellation: %v", batch)
		}
		if malformed {
			refusedAs(t, "invalid", batch[0].err)
		} else if batch[0].input.GetPointer().GetType() != "up" {
			t.Fatal("button release lost")
		}
	}
}
