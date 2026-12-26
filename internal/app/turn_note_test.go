package app_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
)

const secretSchedule = "59 23 31 12 *"

func secretNote() *apppb.TurnOutcome {
	return &apppb.TurnOutcome{Status: apppb.TurnStatus_TURN_STATUS_COMPLETED, Note: &apppb.TurnNote{AtMs: 7, Kind: &apppb.TurnNote_WakeupsStopped{
		WakeupsStopped: &apppb.WakeupsStopped{Reason: apppb.WakeupsStopReason_WAKEUPS_STOP_REASON_MEMORY,
			Wakeups: []*apppb.ScheduledWakeup{{Kind: apppb.WakeupKind_WAKEUP_KIND_RECURRING, Schedule: secretSchedule}}}}}}
}

// No guest is given what the Node tells of a session, at any level.
func TestGuestsAreNotGivenATurnsNote(t *testing.T) {
	f := sharing(t)
	writeTranscript(t, f, "{\"id\":\"u1\",\"role\":\"user\",\"text\":\"one\"}\n")
	s := &apppb.Session{}
	must(t, f.Get(f.ctx, "sessions", sessionID, s))
	s.LastTurn = secretNote()
	must(t, f.Put(f.ctx, "sessions", sessionID, s))
	for _, level := range []apppb.ShareLevel{
		apppb.ShareLevel_SHARE_LEVEL_VIEW,
		apppb.ShareLevel_SHARE_LEVEL_MESSAGE,
		apppb.ShareLevel_SHARE_LEVEL_APPROVE,
		apppb.ShareLevel_SHARE_LEVEL_MANAGE,
	} {
		q := whole(level)
		q.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
		_, p := f.invite(t, q)
		log, err := f.ReadGuestLog(f.ctx, p, prefix(p)+"/transcript", 0, 8, 1<<20)
		must(t, err)
		end := uint64(1)
		must(t, f.Put(f.ctx, "turns/"+sessionID, "0000000000000001", &apppb.Turn{
			Id: "0000000000000001", Epoch: log.Epoch[:], End: &end, StartedMs: 1, EndedMs: 2, Outcome: secretNote(),
		}))
		for _, from := range []string{prefix(p), prefix(p) + "/turns"} {
			page, err := f.ReadGuestEntities(f.ctx, p, from, 0, 100, 1<<20)
			must(t, err)
			if len(page.Rows) != 1 {
				t.Fatalf("%s: %d rows of %s", level, len(page.Rows), from)
			}
			if bytes.Contains(page.Rows[0].Data, []byte(secretSchedule)) {
				t.Errorf("%s: %s tells of what was scheduled", level, from)
			}
		}
	}
}

// An earlier Node on the same data does not know the note: it keeps it
// through a rewrite, and leaves it out of JSON without failing.
func TestAnEarlierNodeKeepsATurnsNote(t *testing.T) {
	file := protodesc.ToFileDescriptorProto(apppb.File_vandra_app_v1_app_proto)
	for _, m := range file.MessageType {
		if m.GetName() == "TurnOutcome" {
			m.Field = m.Field[:len(m.Field)-1]
		}
	}
	earlier, err := protodesc.NewFile(file, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	turn := &apppb.Turn{Id: "0000000000000001", Outcome: secretNote()}
	b, err := proto.Marshal(turn)
	if err != nil {
		t.Fatal(err)
	}
	old := dynamicpb.NewMessage(earlier.Messages().ByName("Turn"))
	if err := proto.Unmarshal(b, old); err != nil {
		t.Fatal(err)
	}
	fields := old.Descriptor().Fields()
	if fields.ByName("outcome").Message().Fields().ByName("note") != nil {
		t.Fatal("the earlier Node knows the note")
	}
	old.Set(fields.ByName("ended_ms"), protoreflect.ValueOfInt64(9))
	if b, err = proto.Marshal(old); err != nil {
		t.Fatal(err)
	}
	got := &apppb.Turn{}
	if err := proto.Unmarshal(b, got); err != nil {
		t.Fatal(err)
	}
	if turn.EndedMs = 9; !proto.Equal(got, turn) {
		t.Fatalf("rewritten as %v", got)
	}
	if b, err = protojson.Marshal(old); err != nil || bytes.Contains(b, []byte(secretSchedule)) {
		t.Fatalf("as JSON %s, %v", b, err)
	}
}
