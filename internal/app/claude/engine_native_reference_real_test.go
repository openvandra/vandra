//go:build bridgereal

package claude

import (
	"context"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestRealNativeReferenceHandshake(t *testing.T) {
	model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
	})
	a := nativeRealEngine(t, model.URL())
	turn := &apppb.BridgeTurn{Conversation: "reference", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: []*apppb.BridgeItem{user("NATIVE_REFERENCE first")}}
	var checkpoint *apppb.BridgeNative
	exchanges := 0
	run := func(attachment *apppb.BridgeNative) (bool, answer) {
		t.Helper()
		exchanges++
		sent := proto.CloneOf(turn)
		sent.Native = attachment
		data := append([]byte(nil), checkpoint.GetData()...)
		before := len(model.Requests())
		needed, started := false, false
		var got answer
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err := a.Serve(ctx, callerA, nil, sent, func(e *apppb.BridgeEvent) error {
			if e.GetNativeNeeded() != nil {
				if started || len(model.Requests()) != before {
					t.Fatal("checkpoint requested after answering began")
				}
				needed = true
				return nil
			}
			if needed {
				t.Fatal("answer followed a checkpoint request")
			}
			started = true
			if d := e.GetNative(); d != nil {
				if d.Offset == 0 {
					data = nil
				}
				if d.Offset != uint64(len(data)) {
					t.Fatal("reference lost the append offset")
				}
				data = append(data, d.Data...)
				if len(d.Mac) != 0 {
					checkpoint = &apppb.BridgeNative{Data: append([]byte(nil), data...), Binding: d.Binding, Mac: d.Mac}
				}
			}
			got.text += e.GetText()
			if e.GetError() != nil {
				t.Fatalf("answer error: %v", e.GetError())
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return needed, got
	}
	reference := func() *apppb.BridgeNative {
		return &apppb.BridgeNative{Size: uint64(len(checkpoint.Data)), Binding: checkpoint.Binding, Mac: checkpoint.Mac}
	}
	if needed, got := run(nil); needed || got.text != "ok" {
		t.Fatalf("first answer: %+v", got)
	}
	turn.Items = append(turn.Items, assistant("ok"), user("second"))
	if needed, got := run(reference()); needed || got.text != "ok" {
		t.Fatalf("live answer: %+v", got)
	}
	if exchanges != 2 {
		t.Fatal("live request had an extra round trip")
	}
	live := modelReads(t, model, "NATIVE_REFERENCE")[1]
	var original string
	for id := range a.kept {
		original = id
	}
	a.Close()
	a = &Agent{Command: a.Command, Projects: a.Projects, Engine: a.Engine}
	t.Cleanup(a.Close)
	setNativeAccount(a, "synthetic@example.invalid")
	turn.Items = append(turn.Items, assistant("ok"), user("third"))
	if needed, _ := run(reference()); !needed {
		t.Fatal("restart did not request its checkpoint")
	}
	if needed, got := run(checkpoint); needed || got.text != "ok" {
		t.Fatalf("resumed answer: %+v", got)
	}
	if exchanges != 4 || a.kept[original] == nil {
		t.Fatal("restart did not resume in exactly one resend")
	}
	reads := modelReads(t, model, "NATIVE_REFERENCE")
	assertCachedPrefix(t, live, reads[2], len(live.messages))
	for _, failure := range []string{"missing", "tampered"} {
		if err := a.Release(context.Background(), callerA.Session, true); err != nil {
			t.Fatal(err)
		}
		turn.Items = append(turn.Items, assistant("ok"), user(failure))
		if needed, _ := run(reference()); !needed {
			t.Fatal("missing run did not request its checkpoint")
		}
		var attachment *apppb.BridgeNative
		if failure == "tampered" {
			attachment = proto.CloneOf(checkpoint)
			attachment.Data[0] ^= 1
		}
		if needed, got := run(attachment); needed || got.text != "ok" {
			t.Fatalf("%s fallback: %+v", failure, got)
		}
	}
	if exchanges != 8 || len(model.Requests()) != 5 {
		t.Fatalf("exchanges=%d model requests=%d", exchanges, len(model.Requests()))
	}
}
