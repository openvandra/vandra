package codex

import (
	"context"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// historyPage bounds one thread/list reply.
const historyPage = 100

// interactive are the sources of threads a person drove, leaving out
// subagents'.
var interactive = []string{"cli", "vscode", "exec", "appServer"}

type listed struct {
	Data []struct {
		ID        string  `json:"id"`
		Cwd       string  `json:"cwd"`
		Name      *string `json:"name"`
		Preview   string  `json:"preview"`
		UpdatedAt int64   `json:"updatedAt"`
		Ephemeral bool    `json:"ephemeral"`
		// GitInfo is what Codex recorded of the cwd's checkout when the
		// thread started.
		GitInfo *struct {
			Branch *string `json:"branch"`
		} `json:"gitInfo"`
	} `json:"data"`
	NextCursor *string `json:"nextCursor"`
}

// History lists Codex's threads, newest first, with thread/list.
func (a *Agent) History(ctx context.Context, limit int) ([]app.Past, error) {
	r, err := a.connect(ctx)
	if err != nil {
		return nil, err
	}
	var past []app.Past
	var cursor *string
	for len(past) < limit {
		var page listed
		err := r.call(ctx, "thread/list", map[string]any{
			"limit":          min(historyPage, limit-len(past)),
			"cursor":         cursor,
			"sortKey":        "updated_at",
			"sourceKinds":    interactive,
			"modelProviders": []string{},
		}, &page)
		if err != nil {
			return nil, err
		}
		for _, t := range page.Data {
			if t.Ephemeral || t.ID == "" {
				continue
			}
			title := t.Preview
			if t.Name != nil && *t.Name != "" {
				title = *t.Name
			}
			p := app.Past{Native: t.ID, Cwd: t.Cwd, Title: title, Updated: time.Unix(t.UpdatedAt, 0)}
			if t.GitInfo != nil && t.GitInfo.Branch != nil {
				p.Branch = *t.GitInfo.Branch
			}
			past = append(past, p)
		}
		if page.NextCursor == nil || len(page.Data) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return past[:min(len(past), limit)], nil
}
