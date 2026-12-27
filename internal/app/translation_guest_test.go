package app_test

import (
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestTranslationGuestOwnsOnlyTheirFailure(t *testing.T) {
	f := sharing(t)
	_, peer := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	other := peer
	other.Key = keywire.Key{9}
	refused(t, "forbidden", f.command(peer, "session.translation", &apppb.SetTranslation{Disable: true}))
	collection := "queue/" + sessionID
	q := &apppb.QueueIndex{Translation: &apppb.TranslationSettings{Mine: "zh", Ai: "en", Provider: "private", Name: "Local", Model: "small", Revision: 2}}
	must(t, f.Put(f.ctx, collection, "index", q))
	must(t, f.command(peer, "session.send", &apppb.SendMessage{Text: "你好"}))
	must(t, f.Get(f.ctx, collection, "index", q))
	draft := q.GetStarting().GetTranslation()
	if draft.GetAttempt() == "" {
		t.Fatal("guest send skipped translation")
	}
	draft.Failed = true
	putCopy := func(v *apppb.TranslationCopy) {
		must(t, f.Put(f.ctx, collection, "translation:test", v))
		must(t, f.Put(f.ctx, collection, "translations", &apppb.TranslationCache{Slots: []*apppb.TranslationSlot{{Key: "translation:test"}}}))
	}
	putCopy(&apppb.TranslationCopy{Source: "Earlier", Text: "private text", Item: "hidden", Turn: "1"})
	must(t, f.Put(f.ctx, collection, "index", q))
	view := func(p keywire.Peer) *apppb.SharedSession {
		page, err := f.ReadGuestEntities(f.ctx, p, prefix(p), 0, 10, 1<<20)
		must(t, err)
		s := new(apppb.SharedSession)
		must(t, proto.Unmarshal(page.Rows[0].Data, s))
		if len(s.Translations) != 0 || s.Translation.Provider != "" || s.Translation.Name != "Local" {
			t.Fatal("shared out-of-scope details")
		}
		return s
	}
	if v := view(other); len(v.TranslationFailures) > 0 || v.Starting != nil {
		t.Fatal("other guest saw a draft")
	}
	own := view(peer)
	if len(own.TranslationFailures) != 1 || own.Starting.Text != "你好" || own.Starting.Translation.Settings.Provider != "" {
		t.Fatal("missing or unsanitized draft")
	}
	resolution := own.TranslationFailures[0]
	resolution.Original = true
	refused(t, "forbidden", f.command(other, "queue.translate", resolution))
	must(t, f.command(peer, "queue.translate", resolution))
	refused(t, "conflict", f.command(peer, "queue.translate", resolution))
	if f.starting(t).Translation != nil {
		t.Fatal("original choice was not applied")
	}
	for _, lost := range []bool{false, true} {
		putCopy(&apppb.TranslationCopy{Outgoing: true, Entry: 2, Steer: true, Text: "继续", Source: "Continue", Guest: q.Starting.Guest, Delivering: !lost, Uncertain: lost})
		must(t, f.Put(f.ctx, collection, "index", q))
		view(other)
		page, err := f.ReadGuestEntities(f.ctx, peer, prefix(peer), 0, 10, 1<<20)
		must(t, err)
		var shared apppb.SharedSession
		must(t, proto.Unmarshal(page.Rows[0].Data, &shared))
		if len(shared.Translations) != 1 {
			t.Fatal("author lost delivery notice")
		}
		v := shared.Translations[0]
		if v.Text != "继续" || v.Uncertain != lost || v.Delivering == lost || v.Guest != nil || v.Source != "" {
			t.Fatal("incorrect or unsanitized delivery notice")
		}
	}
}
