package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestCallerNativeRequestsOnlyNeededBytes(t *testing.T) {
	for _, mode := range []string{"live", "restart", "missing", "repeated", "after_answer"} {
		t.Run(mode, func(t *testing.T) {
			a := &App{BridgesAddr: filepath.Join(t.TempDir(), "bridges.addr")}
			p := &apppb.Provider{ExitId: "synthetic-exit", Engine: "claude"}
			turn := &apppb.BridgeTurn{Conversation: "synthetic-conversation", Model: "synthetic-model"}
			conversation, target := nativeKeys(p, "synthetic-session", turn)
			blob := &apppb.BridgeNative{Data: []byte("synthetic checkpoint"), Binding: []byte("opaque binding"), Mac: make([]byte, 32)}
			if err := a.nativeStore().save(nativeRecord{Conversation: conversation, Target: target, Used: time.Now(), Native: blob}); err != nil {
				t.Fatal(err)
			}
			attempts, forwarded := 0, 0
			needed := &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_NativeNeeded{NativeNeeded: &apppb.BridgeNativeNeeded{}}}
			err := a.answerNative(p, "synthetic-session", turn, func(e *apppb.BridgeEvent) error {
				if e.GetNativeNeeded() != nil {
					t.Fatal("checkpoint request reached the agent")
				}
				forwarded++
				return nil
			}, func(sent *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
				attempts++
				if attempts > 2 {
					t.Fatal("unbounded checkpoint resends")
				}
				if attempts == 1 {
					if len(sent.GetNative().GetData()) != 0 || sent.GetNative().GetSize() != uint64(len(blob.Data)) {
						t.Fatal("first request carried checkpoint bytes")
					}
					if sent.Model != turn.Model || sent.Conversation != turn.Conversation {
						t.Fatal("request changed")
					}
					if mode == "missing" {
						if err := os.Remove(a.nativeStore().path(conversation, target)); err != nil {
							t.Fatal(err)
						}
					}
					if mode == "live" {
						return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END}}})
					}
					if mode == "after_answer" {
						if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: "answer"}}); err != nil {
							return err
						}
					}
					return send(needed)
				}
				if mode == "missing" {
					if sent.Native != nil {
						t.Fatal("missing checkpoint was sent")
					}
				} else if !proto.Equal(sent.Native, blob) {
					t.Fatal("wrong checkpoint resent")
				}
				if mode == "repeated" {
					return send(needed)
				}
				return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END}}})
			})
			bad := mode == "repeated" || mode == "after_answer"
			if (err != nil) != bad {
				t.Fatalf("error: %v", err)
			}
			want := 2
			if mode == "live" || mode == "after_answer" {
				want = 1
			}
			if attempts != want {
				t.Fatalf("attempts: %d", attempts)
			}
			if !bad && forwarded != 1 {
				t.Fatalf("forwarded events: %d", forwarded)
			}
		})
	}
}
