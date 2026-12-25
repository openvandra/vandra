package app

import (
	"context"

	"github.com/openvandra/keywire/go/state"
)

// publishTitles gives sessions the titles their agents named them with in
// their transcripts, as last indexed, but those a person named.
func (a *App) publishTitles(ctx context.Context) error {
	titles := a.transcripts.titles()
	if len(titles) == 0 {
		return nil
	}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		for id, title := range titles {
			s, err := loadSession(tx, id)
			if err != nil {
				// Gone since: nothing to name.
				continue
			}
			if s.GetNamed() || s.GetTitle() == *title {
				continue
			}
			s.Title = *title
			if err := saveSession(tx, s); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for id, title := range titles {
		a.transcripts.tookTitle(id, title)
	}
	return nil
}
