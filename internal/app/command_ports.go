package app

import (
	"cmp"
	"context"
	"slices"

	"github.com/Bowl42/vandra/internal/apppb"
)

// CommandPortReporter reports only TCP listeners attributed to a session's
// named background commands. Agents without that evidence omit them.
type CommandPortReporter interface {
	CommandPorts(ctx context.Context, s SessionRef, tasks []string) ([]*apppb.CommandPort, error)
}

const maxCommandPorts = 64

func (a *App) commandPorts(ctx context.Context, id string) []*apppb.CommandPort {
	background, _, _ := a.transcripts.tasks(id)
	var tasks []string
	for _, b := range background {
		if b.GetKind() == apppb.ToolKind_TOOL_KIND_EXECUTE && taskName.MatchString(b.GetTask()) {
			tasks = append(tasks, b.GetTask())
		}
	}
	if len(tasks) == 0 {
		return nil
	}
	s, agent, ok, err := a.lookup(ctx, id)
	if err != nil || !ok {
		return nil
	}
	reporter, ok := as[CommandPortReporter](agent)
	if !ok {
		return nil
	}
	ports, err := reporter.CommandPorts(ctx, s, tasks)
	if err != nil {
		return nil
	}
	return commandPortsFor(tasks, ports)
}

func commandPortsFor(tasks []string, ports []*apppb.CommandPort) []*apppb.CommandPort {
	if len(ports) > maxCommandPorts {
		return nil
	}
	for _, p := range ports {
		if p.GetPort() == 0 || p.GetPort() > 65535 || !slices.Contains(tasks, p.GetTask()) {
			return nil
		}
	}
	slices.SortFunc(ports, func(a, b *apppb.CommandPort) int {
		if n := cmp.Compare(a.Task, b.Task); n != 0 {
			return n
		}
		return cmp.Compare(a.Port, b.Port)
	})
	return slices.CompactFunc(ports, sameCommandPort)
}

func sameCommandPort(a, b *apppb.CommandPort) bool {
	return a.Task == b.Task && a.Port == b.Port
}
