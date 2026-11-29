package fakeagent

import (
	"context"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func (Agent) Commands(context.Context) ([]*apppb.Command, error) {
	return []*apppb.Command{
		{Name: "tidy", Description: "Tidy the rows", ArgumentHint: "<row>"},
		{Name: "count", Description: "Count the trees"},
	}, nil
}
