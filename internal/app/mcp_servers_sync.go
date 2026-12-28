package app

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"slices"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// The Nodes of a Network share their external MCP servers, secret header
// and environment values included, following the same stamp/pull/tombstone
// protocol as shared providers.
const (
	mcpServerRemoved = "mcp_server_removed"
	mcpStampsQuery   = "mcpServer.stamps"
	mcpPullQuery     = "mcpServer.pull"
	mcpChangedQuery  = "mcpServer.changed"
)

func putMCPServerRemoved(tx state.Tx, id string, at int64) error {
	if !validProviderTime(at) {
		return invalid("MCP server revision is out of range")
	}
	b, err := proto.Marshal(&apppb.McpServerRemoved{Id: id, AtMs: at})
	if err != nil {
		return err
	}
	return tx.Put(mcpServerRemoved, id, b)
}

func loadMCPServerRemoved(tx state.Tx, id string) (*apppb.McpServerRemoved, error) {
	b, ok, err := tx.Get(mcpServerRemoved, id)
	if err != nil || !ok {
		return nil, err
	}
	r := &apppb.McpServerRemoved{}
	return r, proto.Unmarshal(b, r)
}

func mcpServerSum(s *apppb.McpServer, sec MCPSecrets) []byte {
	c := redactedMCPServer(s)
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(c)
	h := sha256.New()
	h.Write(b)
	writeMap := func(m map[string]string) {
		h.Write([]byte{0})
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			h.Write([]byte(k))
			h.Write([]byte{1})
			h.Write([]byte(m[k]))
			h.Write([]byte{2})
		}
	}
	writeMap(sec.Env)
	writeMap(sec.Headers)
	return h.Sum(nil)[:16]
}

func newerMCPStamp(x, y *apppb.McpServerStamp) bool {
	return x.GetAtMs() > y.GetAtMs() || x.GetAtMs() == y.GetAtMs() && bytes.Compare(x.GetSum(), y.GetSum()) > 0
}

func (a *App) sharedMCPServers(ctx context.Context) (map[string]*apppb.SharedMcpServer, []*apppb.McpServerRemoved, error) {
	var ids []string
	err := a.eachEntity(ctx, mcpServers, func(b []byte) {
		s := &apppb.McpServer{}
		if proto.Unmarshal(b, s) == nil && networkSharedMCP(s) {
			ids = append(ids, s.GetId())
		}
	})
	if err != nil {
		return nil, nil, err
	}
	held := map[string]*apppb.SharedMcpServer{}
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		for _, id := range ids {
			s, err := loadMCPServer(tx, id)
			if isNotFound(err) || (err == nil && !networkSharedMCP(s)) {
				continue
			}
			if err != nil {
				return err
			}
			var sec MCPSecrets
			if s.GetSecretVersion() != "" {
				sec, err = ReadMCPSecrets(a.mcpSecretFile(s))
				if err != nil {
					continue
				}
			}
			held[id] = &apppb.SharedMcpServer{
				Server:  redactedMCPServer(s),
				Env:     sec.Env,
				Headers: sec.Headers,
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	var removed []*apppb.McpServerRemoved
	err = a.eachEntity(ctx, mcpServerRemoved, func(b []byte) {
		r := &apppb.McpServerRemoved{}
		if proto.Unmarshal(b, r) == nil {
			removed = append(removed, r)
		}
	})
	return held, removed, err
}

func (a *App) mcpServerStamps(ctx context.Context) (map[string]*apppb.McpServerStamp, error) {
	held, removed, err := a.sharedMCPServers(ctx)
	if err != nil {
		return nil, err
	}
	stamps := map[string]*apppb.McpServerStamp{}
	for _, r := range removed {
		stamps[r.GetId()] = &apppb.McpServerStamp{Id: r.GetId(), AtMs: r.GetAtMs(), Removed: true}
	}
	for id, sh := range held {
		sec := MCPSecrets{Env: sh.GetEnv(), Headers: sh.GetHeaders()}
		stamps[id] = &apppb.McpServerStamp{
			Id:   id,
			AtMs: sh.GetServer().GetUpdatedMs(),
			Sum:  mcpServerSum(sh.GetServer(), sec),
		}
	}
	return stamps, nil
}

type mcpServerStamper struct{ a *App }

func (q mcpServerStamper) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.ListMcpServerStamps{}) != nil {
		return nil, invalid("malformed query")
	}
	stamps, err := q.a.mcpServerStamps(ctx)
	if err != nil {
		return nil, err
	}
	out := &apppb.McpServerStamps{}
	for _, s := range stamps {
		out.Stamps = append(out.Stamps, s)
	}
	return proto.Marshal(out)
}

type mcpServerPuller struct{ a *App }

func (q mcpServerPuller) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m := &apppb.PullMcpServers{}
	if proto.Unmarshal(args, m) != nil || len(m.GetIds()) > maxMCPServers {
		return nil, invalid("malformed query")
	}
	held, _, err := q.a.sharedMCPServers(ctx)
	if err != nil {
		return nil, err
	}
	out := &apppb.SharedMcpServers{}
	for _, id := range m.GetIds() {
		if sh, ok := held[id]; ok {
			out.Servers = append(out.Servers, sh)
		}
	}
	return proto.Marshal(out)
}

type mcpServersTold struct{ a *App }

func (q mcpServersTold) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.McpServersChanged{}) != nil {
		return nil, invalid("malformed query")
	}
	signal(q.a.mcpServersPull)
	return nil, nil
}

func (a *App) mcpServerSyncLoop(ctx context.Context) {
	if a.Nodes == nil {
		return
	}
	tick := time.NewTicker(syncEvery)
	defer tick.Stop()
	a.pullAllMCPServers(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			_ = a.pruneMCPServerRemoved(ctx)
			a.pullAllMCPServers(ctx)
		case <-a.mcpServersPull:
			a.pullAllMCPServers(ctx)
		case <-a.mcpServersChanged:
			select {
			case <-ctx.Done():
				return
			case <-time.After(syncSettle):
			}
			a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
				_, _ = cl.Query(ctx, mcpChangedQuery, nil)
			})
		}
	}
}

func (a *App) pullAllMCPServers(ctx context.Context) {
	a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
		_ = a.pullMCPServers(ctx, cl)
	})
}

func (a *App) pullMCPServers(ctx context.Context, cl *state.Client) error {
	b, err := cl.Query(ctx, mcpStampsQuery, nil)
	if err != nil {
		return err
	}
	theirs := &apppb.McpServerStamps{}
	if err := proto.Unmarshal(b, theirs); err != nil {
		return err
	}
	if len(theirs.GetStamps()) > maxMCPServers+maxRemoved {
		return invalid("too many MCP servers")
	}
	ours, err := a.mcpServerStamps(ctx)
	if err != nil {
		return err
	}
	local, err := a.localMCPServers(ctx)
	if err != nil {
		return err
	}
	var want []string
	wanted := map[string]*apppb.McpServerStamp{}
	for _, t := range theirs.GetStamps() {
		if !validID(t.GetId()) || !validProviderTime(t.GetAtMs()) {
			continue
		}
		o := ours[t.GetId()]
		switch {
		case local[t.GetId()]:
			if !t.GetRemoved() && (o == nil || t.GetAtMs() > o.GetAtMs()) {
				_ = a.srv.Update(ctx, func(tx state.Tx) error { return a.keepLocalMCPServer(tx, t.GetId(), t.GetAtMs()) })
			}
		case t.GetRemoved():
			if o == nil || !o.GetRemoved() && t.GetAtMs() >= o.GetAtMs() || o.GetRemoved() && t.GetAtMs() > o.GetAtMs() {
				_ = a.srv.Update(ctx, func(tx state.Tx) error { return a.takeMCPServerRemoved(tx, t.GetId(), t.GetAtMs()) })
			}
		case o == nil || o.GetRemoved() && t.GetAtMs() > o.GetAtMs() || !o.GetRemoved() && newerMCPStamp(t, o):
			if len(want) < maxMCPServers {
				want = append(want, t.GetId())
				wanted[t.GetId()] = t
			}
		}
	}
	if len(want) == 0 {
		return nil
	}
	if b, err = cl.Query(ctx, mcpPullQuery, mustMarshal(&apppb.PullMcpServers{Ids: want})); err != nil {
		return err
	}
	got := &apppb.SharedMcpServers{}
	if err := proto.Unmarshal(b, got); err != nil {
		return err
	}
	for _, sh := range got.GetServers() {
		if wanted[sh.GetServer().GetId()] == nil {
			continue
		}
		_ = a.srv.Update(ctx, func(tx state.Tx) error { return a.takeMCPServer(tx, sh) })
	}
	return nil
}

func (a *App) localMCPServers(ctx context.Context) (map[string]bool, error) {
	out := map[string]bool{}
	err := a.eachEntity(ctx, mcpServers, func(b []byte) {
		s := &apppb.McpServer{}
		if proto.Unmarshal(b, s) == nil && !networkSharedMCP(s) {
			out[s.GetId()] = true
		}
	})
	return out, err
}

func (a *App) keepLocalMCPServer(tx state.Tx, id string, at int64) error {
	s, err := loadMCPServer(tx, id)
	if isNotFound(err) || err != nil || networkSharedMCP(s) {
		return err
	}
	if err := putMCPServerRemoved(tx, id, at); err != nil {
		return err
	}
	signal(a.mcpServersChanged)
	return nil
}

func (a *App) takeMCPServer(tx state.Tx, sh *apppb.SharedMcpServer) error {
	s := sh.GetServer()
	if !validProviderTime(s.GetUpdatedMs()) {
		return invalid("MCP server revision is out of range")
	}
	if !networkSharedMCP(s) {
		return invalid("local MCP servers are not shared")
	}
	env, err := mergeSecrets(sh.GetEnv(), nil, nil, validEnvKey, "env")
	if err != nil {
		return err
	}
	headers, err := mergeSecrets(sh.GetHeaders(), nil, nil, validHeaderKey, "header")
	if err != nil {
		return err
	}
	sec := MCPSecrets{Env: env, Headers: headers}
	theirs := &apppb.McpServerStamp{AtMs: s.GetUpdatedMs(), Sum: mcpServerSum(s, sec)}
	if r, err := loadMCPServerRemoved(tx, s.GetId()); err != nil || r != nil && r.GetAtMs() >= theirs.GetAtMs() {
		return err
	}
	old, err := loadMCPServer(tx, s.GetId())
	switch {
	case isNotFound(err):
	case err != nil:
		return err
	case !networkSharedMCP(old):
		return nil
	default:
		var oldSec MCPSecrets
		if old.GetSecretVersion() != "" {
			oldSec, err = ReadMCPSecrets(a.mcpSecretFile(old))
		}
		if err == nil {
			ours := &apppb.McpServerStamp{AtMs: old.GetUpdatedMs(), Sum: mcpServerSum(old, oldSec)}
			if !newerMCPStamp(theirs, ours) {
				return nil
			}
		}
	}
	m := &apppb.SaveMcpServer{
		Id:                s.GetId(),
		Name:              s.GetName(),
		Transport:         s.GetTransport(),
		Command:           s.GetCommand(),
		Args:              s.GetArgs(),
		Url:               s.GetUrl(),
		Enabled:           s.GetEnabled(),
		Agents:            s.GetAgents(),
		Note:              s.GetNote(),
		DisabledTools:     s.GetDisabledTools(),
		StartupTimeoutSec: s.GetStartupTimeoutSec(),
		CallTimeoutSec:    s.GetCallTimeoutSec(),
		IdleTimeoutSec:    s.GetIdleTimeoutSec(),
		KeepAlive:         s.GetKeepAlive(),
		Direct:            s.GetDirect(),
	}
	_, err = a.saveMCPServerAt(tx, m, sec, s.GetUpdatedMs(), false)
	return err
}

func (a *App) takeMCPServerRemoved(tx state.Tx, id string, at int64) error {
	if r, err := loadMCPServerRemoved(tx, id); err != nil || r != nil && r.GetAtMs() >= at {
		return err
	}
	old, err := loadMCPServer(tx, id)
	switch {
	case isNotFound(err):
		return putMCPServerRemoved(tx, id, at)
	case err != nil:
		return err
	case !networkSharedMCP(old) || old.GetUpdatedMs() > at:
		return nil
	}
	if err := putMCPServerRemoved(tx, id, at); err != nil {
		return err
	}
	if err := a.dropMCPSecrets(id); err != nil {
		return err
	}
	if err := tx.Delete(mcpServers, id); err != nil {
		return err
	}
	if err := removeMCPServerID(tx, id); err != nil {
		return err
	}
	if a.mcpHub != nil {
		a.mcpHub.invalidateServer(id)
	}
	signal(a.mcpServersChanged)
	return nil
}

func (a *App) pruneMCPServerRemoved(ctx context.Context) error {
	cutoff := time.Now().Add(-keepRemoved).UnixMilli()
	var list []*apppb.McpServerRemoved
	err := a.eachEntity(ctx, mcpServerRemoved, func(b []byte) {
		r := &apppb.McpServerRemoved{}
		if proto.Unmarshal(b, r) == nil {
			list = append(list, r)
		}
	})
	if err != nil {
		return err
	}
	slices.SortFunc(list, func(x, y *apppb.McpServerRemoved) int { return cmp.Compare(y.GetAtMs(), x.GetAtMs()) })
	var drop []string
	for i, r := range list {
		if i >= maxRemoved || r.GetAtMs() < cutoff {
			drop = append(drop, r.GetId())
		}
	}
	if len(drop) == 0 {
		return nil
	}
	return a.srv.Update(ctx, func(tx state.Tx) error {
		for _, id := range drop {
			if err := tx.Delete(mcpServerRemoved, id); err != nil {
				return err
			}
		}
		return nil
	})
}
