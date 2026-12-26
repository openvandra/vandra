package app

import (
	"context"
	"path/filepath"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// partyQuery is how another Node learns what a session of this one is, to
// show whom a message went to.
const partyQuery = "message.party"

// party is session id of this Node as messages show it, without the Node's
// name: the Node a message reaches names the one it came from.
func (a *App) party(tx state.Tx, id string) (*apppb.MessageParty, error) {
	s, err := loadSession(tx, id)
	if err != nil {
		return nil, err
	}
	return a.sessionParty(s), nil
}

func (a *App) sessionParty(s *apppb.Session) *apppb.MessageParty {
	p := &apppb.MessageParty{Uri: a.sessionURI(s.GetId()), Title: s.GetTitle(), Agent: s.GetAgent()}
	if s.GetCwd() != "" && !s.GetScratch() {
		p.Project = filepath.Base(s.GetCwd())
	}
	return p
}

type partyLookup struct{ a *App }

func (q partyLookup) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var in apppb.GetMessageParty
	if proto.Unmarshal(args, &in) != nil {
		return nil, invalid("malformed party lookup")
	}
	var p *apppb.MessageParty
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		p, err = q.a.party(tx, in.GetSession())
		return err
	})
	if err != nil {
		return nil, err
	}
	return proto.Marshal(p)
}

// partyArgs asks for the party of session id.
func partyArgs(id string) []byte {
	b, _ := proto.Marshal(&apppb.GetMessageParty{Session: id})
	return b
}
