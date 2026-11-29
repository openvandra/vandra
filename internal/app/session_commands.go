package app

import (
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (o *output) Commands(list []*apppb.Command) error {
	next := &apppb.SessionCommands{Commands: boundedCommands(list)}
	return o.a.srv.Update(o.t.ctx, func(tx state.Tx) error {
		b, ok, err := tx.Get(commands, o.id)
		if err != nil {
			return err
		}
		if ok {
			cur := &apppb.SessionCommands{}
			if err := proto.Unmarshal(b, cur); err != nil {
				return err
			}
			if proto.Equal(cur, next) {
				return nil
			}
		}
		b, err = proto.Marshal(next)
		if err != nil {
			return err
		}
		return tx.Put(commands, o.id, b)
	})
}
