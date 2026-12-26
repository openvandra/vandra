package app

import (
	"cmp"
	"context"
	"slices"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// CommandPortReporter reports only TCP listeners attributed to a session's
// named background commands. Agents without that evidence omit them.
type CommandPortReporter interface {
	CommandPorts(ctx context.Context, s SessionRef, tasks []string) ([]*apppb.CommandPort, error)
}

const maxCommandPorts = 64

// Keep the reporting generation with its process, including an old one
// that is still serving a turn. Read all session references together.
func (a *App) commandPorts(ctx context.Context, rows map[string]*apppb.AgentProcess, agents map[string]Agent) error {
	type query struct {
		reporter CommandPortReporter
		ref      SessionRef
		tasks    []string
	}
	queries := map[string]*query{}
	for id := range rows {
		reporter, ok := as[CommandPortReporter](agents[id])
		if !ok {
			continue
		}
		background, _, _ := a.transcripts.tasks(id)
		q := &query{reporter: reporter}
		for _, b := range background {
			if b.GetKind() == apppb.ToolKind_TOOL_KIND_EXECUTE && taskName.MatchString(b.GetTask()) {
				q.tasks = append(q.tasks, b.GetTask())
			}
		}
		if len(q.tasks) > 0 {
			queries[id] = q
		}
	}
	if len(queries) == 0 {
		return nil
	}
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		for id, q := range queries {
			s, err := loadSession(tx, id)
			if isNotFound(err) {
				delete(queries, id)
				continue
			}
			if err != nil {
				return err
			}
			q.ref = transcriptRef(s)
		}
		return nil
	}); err != nil {
		return err
	}
	for id, q := range queries {
		ports, err := q.reporter.CommandPorts(ctx, q.ref, q.tasks)
		if err != nil {
			return err
		}
		rows[id].CommandPorts = commandPortsFor(q.tasks, ports)
	}
	return ctx.Err()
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
