package app

import (
	"context"
	"slices"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) manageView(ctx context.Context, view *apppb.SharedSession) error {
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		b, _, err := tx.Get(agents, view.GetSession().GetAgent())
		if err != nil {
			return err
		}
		agent := &apppb.Agent{}
		if err := proto.Unmarshal(b, agent); err != nil {
			return err
		}
		// A guest is offered no level it may not choose.
		levels := slices.DeleteFunc(agent.GetPermissions(), func(l *apppb.PermissionLevel) bool { return l.GetId() == dangerous })
		view.Agent = &apppb.Agent{
			Id:                  agent.GetId(),
			Name:                agent.GetName(),
			Permissions:         levels,
			Models:              agent.GetModels(),
			ProviderDialects:    agent.GetProviderDialects(),
			ClaudeAccount:       agent.GetClaudeAccount(),
			Commands:            agent.GetCommands(),
			Compact:             agent.GetCompact(),
			CompactInstructions: agent.GetCompactInstructions(),
			InlineFiles:         agent.GetInlineFiles(),
			Steer:               agent.GetSteer(),
			LivePermission:      agent.GetLivePermission(),
		}
		return nil
	})
	if err != nil {
		return err
	}
	rows, err := a.guestRows(ctx, providers, func(state.Row) bool { return true })
	if err != nil {
		return err
	}
	for _, row := range rows {
		provider := &apppb.Provider{}
		if err := proto.Unmarshal(row.Data, provider); err != nil {
			return err
		}
		if _, ok := a.dialectFor(view.GetSession().GetAgent(), provider); ok {
			view.Providers = append(view.Providers, &apppb.Provider{Id: provider.GetId(), Name: provider.GetName()})
		}
	}
	return nil
}
