package app

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	maxCommands           = 256
	maxCommandName        = 64
	maxCommandDescription = 512
	maxCommandHint        = 128
)

func boundedCommands(list []*apppb.Command) []*apppb.Command {
	bounded := make([]*apppb.Command, 0, min(len(list), maxCommands))
	seen := make(map[string]struct{}, cap(bounded))
	for _, c := range list {
		name := c.GetName()
		if name == "" || len(name) > maxCommandName || !utf8.ValidString(name) || strings.ContainsFunc(name, func(r rune) bool {
			return r == '/' || unicode.IsSpace(r) || unicode.IsControl(r)
		}) {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		bounded = append(bounded, &apppb.Command{
			Name: name, Description: truncate(c.GetDescription(), maxCommandDescription), ArgumentHint: truncate(c.GetArgumentHint(), maxCommandHint),
		})
		if len(bounded) == maxCommands {
			break
		}
	}
	return bounded
}
