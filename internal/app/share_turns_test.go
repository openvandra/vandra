package app_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A guest hears how the turns within its scope ran, at the offsets of the
// transcript it reads, but not what started them, who did, or why one
// failed; a fixed copy hears of none.
func TestGuestTurnsBoundary(t *testing.T) {
	for _, level := range []apppb.ShareLevel{apppb.ShareLevel_SHARE_LEVEL_VIEW, apppb.ShareLevel_SHARE_LEVEL_MANAGE} {
		t.Run(level.String(), func(t *testing.T) {
			f := sharing(t)
			invite := func() *apppb.CreateInvite {
				q := whole(level)
				q.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
				return q
			}
			writeTranscript(t, f, "{\"id\":\"u1\",\"role\":\"user\",\"text\":\"one\"}\n{\"id\":\"a1\",\"role\":\"agent\",\"text\":\"done\"}\n"+
				"{\"id\":\"u2\",\"role\":\"user\",\"text\":\"two\"}\n{\"id\":\"a2\",\"role\":\"agent\",\"text\":\"done\"}\n")
			_, all := f.invite(t, invite())
			page, err := f.ReadGuestLog(f.ctx, all, prefix(all)+"/transcript", 0, 8, 1<<20)
			must(t, err)
			end1, end2 := uint64(2), uint64(4)
			must(t, f.Put(f.ctx, "turns/"+sessionID, "0000000000000001", &apppb.Turn{
				Id: "0000000000000001", Epoch: page.Epoch[:], Start: 0, End: &end1, StartedMs: 1, EndedMs: 2,
				Prompt: "secret prompt", Messages: []string{"secret-message"},
				Attachments: []*apppb.Attachment{{Blob: "upload/secret-blob", Name: "secret.txt"}},
				Guest:       &apppb.Guest{Name: "secret guest"},
				Outcome:     &apppb.TurnOutcome{Status: apppb.TurnStatus_TURN_STATUS_FAILED, Error: "secret failure"},
			}))
			must(t, f.Put(f.ctx, "turns/"+sessionID, "x0000000000000002", &apppb.Turn{
				Id: "x0000000000000002", Epoch: page.Epoch[:], Start: 2, End: &end2, StartedMs: 3, EndedMs: 9, External: true,
				Usage: &apppb.TurnUsage{Requests: 1, Output: 5},
			}))
			turns := func(p keywire.Peer) ([]*apppb.Turn, []byte) {
				t.Helper()
				page, err := f.ReadGuestEntities(f.ctx, p, prefix(p)+"/turns", 0, 100, 1<<20)
				must(t, err)
				var out []*apppb.Turn
				var raw []byte
				for _, e := range page.Rows {
					r := &apppb.Turn{}
					must(t, proto.Unmarshal(e.Data, r))
					out = append(out, r)
					raw = append(raw, e.Data...)
				}
				return out, raw
			}

			got, raw := turns(all)
			if len(got) != 2 || got[0].GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED || got[1].GetEndedMs() != 9 || got[1].GetUsage().GetOutput() != 5 {
				t.Fatalf("whole guest heard %v", got)
			}
			for _, secret := range []string{"secret prompt", "secret-message", "secret-blob", "secret guest", "secret failure"} {
				if bytes.Contains(raw, []byte(secret)) {
					t.Fatalf("guest was told %q", secret)
				}
			}
			if level != apppb.ShareLevel_SHARE_LEVEL_VIEW {
				// Only a whole session is shared at higher levels.
				return
			}

			q := invite()
			q.Scope = &apppb.CreateInvite_From{From: "u2"}
			_, from := f.invite(t, q)
			got, _ = turns(from)
			if len(got) != 1 || got[0].GetId() != "x0000000000000002" || got[0].GetStart() != 0 || got[0].GetEnd() != 2 {
				t.Fatalf("guest from u2 heard %v", got)
			}

			q = invite()
			q.Scope = &apppb.CreateInvite_Range{Range: &apppb.ItemRange{First: "u1", Last: "a1"}}
			_, frozen := f.invite(t, q)
			if got, _ := turns(frozen); len(got) != 0 {
				t.Fatalf("fixed copy heard %v", got)
			}
		})
	}
}
