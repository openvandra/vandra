package app

import (
	"context"
	"slices"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Unrelated writes wake guest views too. Read one committed snapshot
// outside the global writer and look up all parts in memory.
func (a *App) guestDisplayCopies(ctx context.Context, session string) ([]*apppb.TranslationCopy, error) {
	// Room for the queue, 1,024 blocks, metadata and 10,000 tombstones.
	page, err := a.srv.Read(ctx, queueCollection(session), 0, 16<<10, 2*hardQueueBytes)
	if err != nil {
		return nil, err
	}
	if page.More {
		return nil, busy()
	}
	rows := make(map[string][]byte)
	for _, row := range page.Rows {
		if !row.Deleted && (row.ID == translationOrder || strings.HasPrefix(row.ID, "translation:")) {
			rows[row.ID] = row.Data
		}
	}
	get := copyReader(func(id string) ([]byte, bool, error) {
		data, ok := rows[id]
		return data, ok, nil
	})
	return get.displayCopies("")
}

// Check against what this guest can actually read. In particular, a
// snapshot, a rewind or a replaced live item can exclude a cached reply.
// Never infer visibility of the user's draft from a matching string alone.
func (a *App) guestTranslations(ctx context.Context, peer keywire.Peer, g *apppb.Grant, view *apppb.SharedSession) {
	if len(view.Translations) == 0 {
		return
	}
	candidates := view.Translations
	view.Translations = nil
	whole := g.GetScope().GetSnapshot() == "" && g.GetScope().GetFrom() == ""
	// An outstanding steer may never appear in the transcript. Only
	// its author can see the notice, without any routing information.
	if whole {
		for _, v := range candidates {
			if v.Outgoing && (v.Uncertain || v.Delivering) && ownsGuest(v.Guest, peer) {
				view.Translations = append(view.Translations, &apppb.TranslationCopy{Outgoing: true, Steer: true, Text: v.Text, Entry: v.Entry, Uncertain: v.Uncertain, Delivering: v.Delivering})
			}
		}
	}
	name := sharePrefix(peer) + "transcript"
	page, err := a.ReadLog(ctx, peer, name, 0, 1, 1<<20)
	if err != nil {
		return
	}
	start := page.Head - min(page.Head, 1024)
	// Only retain items that could carry a display copy.
	items, sources := map[string]bool{}, map[string]bool{}
	for _, v := range candidates {
		if v.Outgoing {
			sources[v.Source] = true
		} else {
			items[v.Item] = true
		}
	}
	visible := map[string]string{}
	prompts := map[uint64]string{}
	for at := start; at < page.Head; {
		p, err := a.ReadLog(ctx, peer, name, at, 256, 2<<20)
		if err != nil || p.Epoch != page.Epoch || len(p.Entries) == 0 {
			return
		}
		for _, b := range p.Entries {
			var it apppb.Item
			if proto.Unmarshal(b, &it) == nil {
				if it.GetAgent() != nil && items[it.Id] {
					visible[it.Id] = truncate(it.GetAgent().Text, maxPrompt)
				}
				if it.GetUser() != nil && sources[it.GetUser().Text] {
					prompts[at] = it.GetUser().Text
				}
			}
			at++
		}
	}
	if g.GetScope().GetSnapshot() == "" {
		for _, it := range a.liveLogs.held(g.Session) {
			if _, ok := visible[it.Id]; !ok && items[it.Id] && it.GetAgent() != nil {
				visible[it.Id] = it.GetAgent().Text
			}
		}
	}
	var shown []*apppb.TranslationCopy
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		for _, v := range candidates {
			if !v.Outgoing {
				if v.Source != "" && strings.HasPrefix(visible[v.Item], v.Source) {
					shown = append(shown, v)
				}
				continue
			}
			if !whole || v.Uncertain || v.Delivering || v.Guest != nil {
				continue
			}
			t, ok, err := loadTurn(tx, g.Session, v.Turn)
			if err != nil {
				return err
			}
			if !ok || t.Rewound || !(len(t.Epoch) == 0 && t.Start == 0) && !slices.Equal(t.Epoch, page.Epoch[:]) {
				continue
			}
			for offset, body := range prompts {
				if offset >= t.Start && (t.End == nil || offset < t.GetEnd()) && body == v.Source {
					shown = append(shown, v)
					break
				}
			}
		}
		return nil
	})
	if err == nil {
		view.Translations = append(shown, view.Translations...)
	}
}

func guestTranslationSettings(s *apppb.TranslationSettings) *apppb.TranslationSettings {
	if s == nil {
		return nil
	}
	return &apppb.TranslationSettings{Mine: s.Mine, Ai: s.Ai, Name: s.Name, Model: s.Model}
}
