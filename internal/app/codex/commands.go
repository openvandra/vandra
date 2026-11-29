package codex

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// maxSkills bounds the skills kept from one skills/list response, whose
// encoded size is already bounded by maxFrame.
const maxSkills = 1024

type nativeSkill struct {
	Name             string `json:"name"`
	Description      string `json:"description"`
	ShortDescription string `json:"shortDescription"`
	Interface        struct {
		ShortDescription string `json:"shortDescription"`
	} `json:"interface"`
	Path    string `json:"path"`
	Scope   string `json:"scope"`
	Enabled bool   `json:"enabled"`
}

func listSkills(ctx context.Context, r *rpc, cwd string) ([]nativeSkill, error) {
	var got struct {
		Data []struct {
			Cwd    string        `json:"cwd"`
			Skills []nativeSkill `json:"skills"`
		} `json:"data"`
	}
	if err := r.call(ctx, "skills/list", map[string]any{"cwds": []string{cwd}}, &got); err != nil {
		return nil, err
	}
	var list []nativeSkill
	for _, entry := range got.Data {
		if entry.Cwd != cwd {
			continue
		}
		for i, skill := range entry.Skills {
			if i >= maxSkills {
				break
			}
			if skill.Enabled && skill.Name != "" && !strings.ContainsFunc(skill.Name, unicode.IsSpace) {
				list = append(list, skill)
			}
		}
		break
	}
	return list, nil
}

func skillCommands(list []nativeSkill) []*apppb.Command {
	var out []*apppb.Command
	for _, skill := range list {
		out = append(out, &apppb.Command{Name: skill.Name,
			Description: cmp.Or(skill.Interface.ShortDescription, skill.ShortDescription, skill.Description)})
	}
	return out
}

// Commands lists the skills Codex offers independently of a session.
func (a *Agent) Commands(ctx context.Context) ([]*apppb.Command, error) {
	r, err := a.connect(ctx)
	if err != nil {
		return nil, err
	}
	list, err := listSkills(ctx, r, a.Home)
	if err != nil {
		return nil, err
	}
	list = slices.DeleteFunc(list, func(s nativeSkill) bool { return s.Scope == "repo" })
	return skillCommands(list), nil
}

func reportSkills(ctx context.Context, r *rpc, cwd string, out app.Output) ([]nativeSkill, error) {
	list, err := listSkills(ctx, r, cwd)
	if err != nil {
		// Unreadable skills leave the prompt as text.
		return nil, nil
	}
	return list, out.Commands(skillCommands(list))
}

var _ app.Commanded = (*Agent)(nil)
