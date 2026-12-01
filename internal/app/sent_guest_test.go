package app_test

import (
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestGuestSentOutcomeUsesAuthenticatedDevice(t *testing.T) {
	f := sharing(t)
	_, peer := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	const id = "sentfirstaaaaaaaaaaaaaaaaa"
	must(t, f.command(peer, "share.send", &apppb.SendMessage{Text: "guest message", SentId: id}))
	if got := f.starting(t); got.GetSender() != peer.Key.String() || got.GetSentId() != id {
		t.Fatalf("guest sender %v", got)
	}
	for _, row := range f.rows(t, "queue/"+sessionID) {
		if row.ID != "index" {
			continue
		}
		index := &apppb.QueueIndex{}
		must(t, proto.Unmarshal(row.Data, index))
		sent := index.GetSent()
		if len(sent) != 1 || sent[0].GetSender() != peer.Key.String() || sent[0].GetSentId() != id {
			t.Fatalf("guest outcome %v", sent)
		}
		return
	}
	t.Fatal("no guest outcome")
}
