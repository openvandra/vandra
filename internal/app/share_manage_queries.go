package app

import (
	"context"
	"path/filepath"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type manageQuery struct {
	a    *App
	name string
}

func (h manageQuery) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	envelope := &apppb.ShareCommand{}
	if proto.Unmarshal(args, envelope) != nil {
		return nil, invalid("malformed share query")
	}
	var g *apppb.Grant
	var session *apppb.Session
	err := h.a.srv.Update(ctx, func(tx state.Tx) error {
		_, grant, err := h.a.guestGrant(tx, peer, envelope.GetShare())
		if err != nil {
			return err
		}
		if grant.GetLevel() != apppb.ShareLevel_SHARE_LEVEL_MANAGE {
			return forbidden()
		}
		g = grant
		session, err = loadSession(tx, g.GetSession())
		return err
	})
	if err != nil {
		return nil, err
	}
	switch h.name {
	case "share.files":
		return h.a.manageFiles(ctx, peer, g, session.GetCwd(), envelope.GetCommand())
	case "share.changes":
		return h.a.manageChanges(ctx, peer, g, session.GetCwd(), envelope.GetCommand())
	}
	return nil, forbidden()
}

func (a *App) manageFiles(ctx context.Context, peer keywire.Peer, g *apppb.Grant, cwd string, args []byte) ([]byte, error) {
	q := &apppb.FindFiles{}
	if proto.Unmarshal(args, q) != nil {
		return nil, invalid("malformed files query")
	}
	if err := confinedPath(cwd, q.GetCwd()); err != nil {
		return nil, err
	}
	if err := confinedPath(cwd, q.GetText()); err != nil {
		return nil, err
	}
	q.SessionId, q.Cwd = g.GetSession(), ""
	payload, err := proto.Marshal(q)
	if err != nil {
		return nil, err
	}
	data, err := (filer{a}).Query(ctx, peer, payload)
	if err != nil {
		return nil, err
	}
	result := &apppb.FoundFiles{}
	if err := proto.Unmarshal(data, result); err != nil {
		return nil, err
	}
	for _, file := range result.GetFiles() {
		if err := confinedPath(cwd, file.GetPath()); err != nil {
			return nil, err
		}
	}
	return data, nil
}

func (a *App) manageChanges(ctx context.Context, peer keywire.Peer, g *apppb.Grant, cwd string, args []byte) ([]byte, error) {
	q := &apppb.ListChanges{}
	if proto.Unmarshal(args, q) != nil {
		return nil, invalid("malformed changes query")
	}
	if err := localSharePath(q.GetPath()); err != nil {
		return nil, err
	}
	top, err := gitLine(ctx, cwd, "rev-parse", "--show-toplevel")
	// A directory without git has no changes; the device handler owns that result.
	if err == nil {
		top, err = filepath.EvalSymlinks(top)
		if err != nil {
			return nil, err
		}
		path, err := repositoryPath(cwd, top, q.GetPath())
		if err != nil {
			return nil, err
		}
		q.Path = path
	} else if err := confinedPath(cwd, q.GetPath()); err != nil {
		return nil, err
	}
	q.SessionId = g.GetSession()
	payload, err := proto.Marshal(q)
	if err != nil {
		return nil, err
	}
	data, err := (changeLister{a}).Query(ctx, peer, payload)
	if err != nil {
		return nil, err
	}
	result := &apppb.Changes{}
	if err := proto.Unmarshal(data, result); err != nil {
		return nil, err
	}
	realCwd, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return nil, err
	}
	for _, file := range result.GetFiles() {
		for _, path := range []string{file.GetPath(), file.GetOldPath()} {
			if path == "" {
				continue
			}
			relative, err := filepath.Rel(realCwd, filepath.Join(top, filepath.FromSlash(path)))
			if err != nil {
				return nil, err
			}
			if err := confinedPath(cwd, relative); err != nil {
				return nil, err
			}
		}
	}
	return data, nil
}
