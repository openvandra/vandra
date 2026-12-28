package app

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"slices"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	mcpSettingsCol      = "mcp-settings"
	mcpSettingsID       = "network"
	projectMCPOverrides = "project-mcp-overrides"
	maxProjectOverrides = 200
	maxDisabledTools    = 256
	maxToolName         = 128

	mcpServerBuiltinQuery    = "mcpServer.builtin"
	mcpSettingsGetQuery      = "mcpSettings.get"
	mcpSettingsSharedQuery   = "mcpSettings.shared"
	mcpSettingsChangedQuery  = "mcpSettings.changed"
	projectListOverridesName = "project.listMcpOverrides"
)

func hubOnDemand(s *apppb.McpSettings) bool {
	if s == nil || s.HubToolsOnDemand == nil {
		return true
	}
	return s.GetHubToolsOnDemand()
}

func loadMCPSettings(tx state.Tx) (*apppb.McpSettings, error) {
	s := &apppb.McpSettings{}
	b, ok, err := tx.Get(mcpSettingsCol, mcpSettingsID)
	if err != nil || !ok {
		return s, err
	}
	return s, proto.Unmarshal(b, s)
}

func cleanToolNames(in []string) ([]string, error) {
	if len(in) > maxDisabledTools {
		return nil, invalid("at most 256 disabled tools")
	}
	var out []string
	for _, n := range in {
		n = strings.TrimSpace(n)
		if n == "" || len(n) > maxToolName || !printable(n) {
			return nil, invalid("invalid tool name")
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out, nil
}

func cleanMCPSettings(s *apppb.McpSettings) error {
	if s.GetChangedMs() < 0 {
		return invalid("malformed time")
	}
	disabled, err := cleanToolNames(s.GetBuiltinDisabledTools())
	if err != nil {
		return err
	}
	s.BuiltinDisabledTools = disabled
	return nil
}

func mcpSettingsSum(s *apppb.McpSettings) [32]byte {
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(s)
	return sha256.Sum256(b)
}

func mcpSettingsNewer(x, y *apppb.McpSettings) bool {
	if x.GetChangedMs() != y.GetChangedMs() {
		return x.GetChangedMs() > y.GetChangedMs()
	}
	xs, ys := mcpSettingsSum(x), mcpSettingsSum(y)
	return bytes.Compare(xs[:], ys[:]) > 0
}

func (a *App) saveMCPSettings(tx state.Tx, m *apppb.SaveMcpSettings) error {
	next := proto.CloneOf(m.GetSettings())
	if next == nil {
		next = &apppb.McpSettings{}
	}
	if err := cleanMCPSettings(next); err != nil {
		return err
	}
	held, err := loadMCPSettings(tx)
	if err != nil {
		return err
	}
	next.ChangedMs = max(time.Now().UnixMilli(), held.GetChangedMs()+1)
	if err := putMessage(tx, mcpSettingsCol, mcpSettingsID, next); err != nil {
		return err
	}
	signal(a.mcpSettingsChanged)
	if !next.GetHubEnabled() && a.mcpHub != nil {
		a.mcpHub.stopBackends()
	}
	return nil
}

func takeMCPSettings(tx state.Tx, theirs *apppb.McpSettings) (bool, error) {
	if err := cleanMCPSettings(theirs); err != nil {
		return false, err
	}
	held, err := loadMCPSettings(tx)
	if err != nil || !mcpSettingsNewer(theirs, held) {
		return false, err
	}
	return true, putMessage(tx, mcpSettingsCol, mcpSettingsID, theirs)
}

type mcpSettingsGetter struct{ a *App }

func (q mcpSettingsGetter) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.GetMcpSettings{}) != nil {
		return nil, invalid("malformed query")
	}
	var out *apppb.McpSettings
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		out, err = loadMCPSettings(tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

type mcpSettingsSharer struct{ a *App }

func (q mcpSettingsSharer) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.GetSharedMcpSettings{}) != nil {
		return nil, invalid("malformed query")
	}
	var out *apppb.McpSettings
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		out, err = loadMCPSettings(tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

type mcpSettingsTold struct{ a *App }

func (q mcpSettingsTold) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.McpSettingsChanged{}) != nil {
		return nil, invalid("malformed query")
	}
	signal(q.a.mcpSettingsPull)
	return nil, nil
}

func (a *App) mcpSettingsSyncLoop(ctx context.Context) {
	if a.Nodes == nil {
		return
	}
	tick := time.NewTicker(syncEvery)
	defer tick.Stop()
	a.pullAllMCPSettings(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.pullAllMCPSettings(ctx)
		case <-a.mcpSettingsPull:
			a.pullAllMCPSettings(ctx)
		case <-a.mcpSettingsChanged:
			select {
			case <-ctx.Done():
				return
			case <-time.After(syncSettle):
			}
			a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
				_, _ = cl.Query(ctx, mcpSettingsChangedQuery, nil)
			})
		}
	}
}

func (a *App) pullAllMCPSettings(ctx context.Context) {
	a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
		b, err := cl.Query(ctx, mcpSettingsSharedQuery, nil)
		if err != nil {
			return
		}
		theirs := &apppb.McpSettings{}
		if proto.Unmarshal(b, theirs) != nil || theirs.GetChangedMs() == 0 {
			return
		}
		_ = a.srv.Update(ctx, func(tx state.Tx) error {
			changed, err := takeMCPSettings(tx, theirs)
			if err == nil && changed && !theirs.GetHubEnabled() && a.mcpHub != nil {
				a.mcpHub.stopBackends()
			}
			return err
		})
	})
}

// --- Built-in Vandra MCP tools listing & enforcement ---

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

type builtinMCPLister struct{ a *App }

func (q builtinMCPLister) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.ListBuiltinMcpTools{}) != nil {
		return nil, invalid("malformed query")
	}
	var settings *apppb.McpSettings
	if err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		settings, err = loadMCPSettings(tx)
		return err
	}); err != nil {
		return nil, err
	}
	var tools []*apppb.McpServerTool
	for _, m := range api.Node.Methods() {
		if _, ok := q.a.toolSchemas[m.Name]; !ok || !m.Callers.Has(api.BySession) {
			continue
		}
		tools = append(tools, &apppb.McpServerTool{
			Name:        m.Tool(),
			Description: firstLine(m.Description),
		})
	}
	slices.SortFunc(tools, func(x, y *apppb.McpServerTool) int {
		return cmp.Compare(x.GetName(), y.GetName())
	})
	return proto.Marshal(&apppb.BuiltinMcpTools{
		Tools:         tools,
		DisabledTools: slices.Clone(settings.GetBuiltinDisabledTools()),
	})
}

func (a *App) builtinToolDisabled(ctx context.Context, toolName string) bool {
	var disabled bool
	_ = a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadMCPSettings(tx)
		if err != nil {
			return err
		}
		disabled = slices.Contains(s.GetBuiltinDisabledTools(), toolName)
		return nil
	})
	return disabled
}

// --- Per-project external MCP overrides ---

func cleanServerIDList(in []string) ([]string, error) {
	if len(in) > maxMCPServers {
		return nil, invalid("at most 64 MCP servers per project override")
	}
	var out []string
	for _, id := range in {
		id = strings.TrimSpace(id)
		if !validID(id) {
			return nil, invalid("MCP server id must be 26 lowercase base32 characters")
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out, nil
}

func loadProjectMCPOverride(tx state.Tx, dir string) (*apppb.ProjectMcpOverrides, error) {
	o := &apppb.ProjectMcpOverrides{}
	b, ok, err := tx.Get(projectMCPOverrides, dir)
	if err != nil || !ok {
		return o, err
	}
	return o, proto.Unmarshal(b, o)
}

func (a *App) setProjectMCPOverrides(tx state.Tx, m *apppb.SetProjectMcpOverrides) error {
	path := m.GetPath()
	if cleanAbs(path) {
		path = realDir(path)
	}
	if !cleanAbs(path) || len(path) > maxProjectPath {
		return invalid("path must be an absolute, clean path of at most 256 bytes")
	}
	next := proto.CloneOf(m.GetOverrides())
	if next == nil {
		next = &apppb.ProjectMcpOverrides{}
	}
	en, err := cleanServerIDList(next.GetEnableServers())
	if err != nil {
		return err
	}
	dis, err := cleanServerIDList(next.GetDisableServers())
	if err != nil {
		return err
	}
	// A server cannot be both enabled and disabled in the same project.
	for _, id := range en {
		if slices.Contains(dis, id) {
			return invalid("an MCP server cannot be both enabled and disabled in the same project")
		}
	}
	next.EnableServers, next.DisableServers = en, dis
	all, err := ids(tx, projectMCPOverrides)
	if err != nil {
		return err
	}
	if len(en) == 0 && len(dis) == 0 {
		if err := tx.Delete(projectMCPOverrides, path); err != nil {
			return err
		}
		return saveIDs(tx, projectMCPOverrides, slices.DeleteFunc(all, func(x string) bool { return x == path }))
	}
	if !slices.Contains(all, path) {
		if len(all) >= maxProjectOverrides {
			return &state.Rejection{Code: "limit", Message: "at most 200 projects may hold MCP overrides"}
		}
		all = append(all, path)
	}
	next.ChangedMs = time.Now().UnixMilli()
	if err := putMessage(tx, projectMCPOverrides, path, next); err != nil {
		return err
	}
	return saveIDs(tx, projectMCPOverrides, all)
}

// projectOverrideFor returns the most specific project override matching cwd
// (exact match or deepest ancestor directory), or nil if none applies.
func projectOverrideFor(tx state.Tx, cwd string) *apppb.ProjectMcpOverrides {
	if cwd == "" {
		return nil
	}
	if cleanAbs(cwd) {
		cwd = realDir(cwd)
	}
	all, err := ids(tx, projectMCPOverrides)
	if err != nil || len(all) == 0 {
		return nil
	}
	best := ""
	for _, dir := range all {
		if within(dir, cwd) && len(dir) > len(best) {
			best = dir
		}
	}
	if best == "" {
		return nil
	}
	o, err := loadProjectMCPOverride(tx, best)
	if err != nil {
		return nil
	}
	return o
}

type projectMCPOverridesLister struct{ a *App }

func (q projectMCPOverridesLister) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.ListProjectMcpOverrides{}) != nil {
		return nil, invalid("malformed query")
	}
	out := &apppb.ListedProjectMcpOverrides{Overrides: map[string]*apppb.ProjectMcpOverrides{}}
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		all, err := ids(tx, projectMCPOverrides)
		if err != nil {
			return err
		}
		for _, dir := range all {
			o, err := loadProjectMCPOverride(tx, dir)
			if err != nil {
				return err
			}
			if len(o.GetEnableServers()) > 0 || len(o.GetDisableServers()) > 0 {
				out.Overrides[dir] = o
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}
