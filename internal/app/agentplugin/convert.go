package agentplugin

import (
	"encoding/json"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// providerOut is p for the wire, nil for the agent's own sign-in.
func providerOut(p *app.Provider) *apppb.PluginProvider {
	if p == nil {
		return nil
	}
	return &apppb.PluginProvider{
		Id: p.ID, Name: p.Name, Kind: p.Kind, Dialect: p.Dialect, BaseUrl: p.BaseURL,
		SecretFile: p.SecretFile, Models: p.Models, ContextWindow: p.ContextWindow, Bridged: p.Bridged,
	}
}

// providerIn is the provider p names, nil for the agent's own sign-in.
func providerIn(p *apppb.PluginProvider) *app.Provider {
	if p == nil {
		return nil
	}
	return &app.Provider{
		ID: p.GetId(), Name: p.GetName(), Kind: p.GetKind(), Dialect: p.GetDialect(), BaseURL: p.GetBaseUrl(),
		SecretFile: p.GetSecretFile(), Models: p.GetModels(), ContextWindow: p.GetContextWindow(), Bridged: p.GetBridged(),
	}
}

func sessionOut(s app.SessionRef) *apppb.PluginSessionRef {
	out := &apppb.PluginSessionRef{
		Id: s.ID, Cwd: s.Cwd, Native: s.Native, ForkFrom: s.ForkFrom, ForkAt: s.ForkAt, Rewinds: s.Rewinds,
		Permission: s.Permission, Model: s.Model, Effort: s.Effort, ClaudeAutoMemory: s.ClaudeAutoMemory, Turn: s.Turn, NativeTurn: s.NativeTurn,
		CustomModel: s.CustomModel, ResetEffort: s.ResetEffort,
		IdleCompact: s.IdleCompact, IdleCompactThreshold: s.IdleCompactThreshold, Receipt: s.Receipt, Provider: providerOut(s.Provider),
	}
	for _, t := range s.Tools {
		out.Tools = append(out.Tools, &apppb.PluginTool{Name: t.Name, Description: t.Description, Schema: string(t.Schema)})
	}
	for _, m := range s.MCPServers {
		out.McpServers = append(out.McpServers, &apppb.PluginMcpServer{
			Id: m.ID, Name: m.Name, Transport: m.Transport, Command: m.Command, Args: m.Args, Url: m.URL,
			SecretFile: m.SecretFile, SecretVersion: m.SecretVersion,
			DisabledTools: m.DisabledTools, StartupTimeoutSec: m.StartupTimeoutSec, CallTimeoutSec: m.CallTimeoutSec,
		})
	}
	return out
}

func sessionIn(s *apppb.PluginSessionRef) app.SessionRef {
	out := app.SessionRef{
		ID: s.GetId(), Cwd: s.GetCwd(), Native: s.GetNative(), ForkFrom: s.GetForkFrom(), ForkAt: s.GetForkAt(), Rewinds: s.GetRewinds(),
		Permission: s.GetPermission(), Model: s.GetModel(), Effort: s.GetEffort(), ClaudeAutoMemory: s.GetClaudeAutoMemory(), Turn: s.GetTurn(), NativeTurn: s.GetNativeTurn(),
		CustomModel: s.GetCustomModel(), ResetEffort: s.GetResetEffort(),
		IdleCompact: s.GetIdleCompact(), IdleCompactThreshold: s.GetIdleCompactThreshold(), Receipt: s.GetReceipt(),
	}
	out.Provider = providerIn(s.GetProvider())
	for _, t := range s.GetTools() {
		out.Tools = append(out.Tools, app.Tool{Name: t.GetName(), Description: t.GetDescription(), Schema: json.RawMessage(t.GetSchema())})
	}
	for _, m := range s.GetMcpServers() {
		out.MCPServers = append(out.MCPServers, app.MCPServer{
			ID: m.GetId(), Name: m.GetName(), Transport: m.GetTransport(), Command: m.GetCommand(), Args: m.GetArgs(), URL: m.GetUrl(),
			SecretFile: m.GetSecretFile(), SecretVersion: m.GetSecretVersion(),
			DisabledTools: m.GetDisabledTools(), StartupTimeoutSec: m.GetStartupTimeoutSec(), CallTimeoutSec: m.GetCallTimeoutSec(),
		})
	}
	return out
}

func promptOut(p app.Prompt) *apppb.PluginPrompt {
	out := &apppb.PluginPrompt{Text: p.Text}
	for _, f := range p.Files {
		out.Files = append(out.Files, &apppb.PluginFile{Name: f.Name, MediaType: f.MediaType, Size: f.Size, Path: f.Path, At: uint32(f.At)})
	}
	return out
}

func promptIn(p *apppb.PluginPrompt) app.Prompt {
	out := app.Prompt{Text: p.GetText()}
	for _, f := range p.GetFiles() {
		out.Files = append(out.Files, app.File{Name: f.GetName(), MediaType: f.GetMediaType(), Size: f.GetSize(), Path: f.GetPath(), At: int(f.GetAt())})
	}
	return out
}

func transcriptOut(t app.Transcript) *apppb.PluginTranscript {
	out := &apppb.PluginTranscript{Path: t.Path}
	for _, p := range t.Copied {
		out.Copied = append(out.Copied, &apppb.PluginTranscriptPart{Path: p.Path, Size: p.Size})
	}
	return out
}

func transcriptIn(t *apppb.PluginTranscript) app.Transcript {
	out := app.Transcript{Path: t.GetPath()}
	for _, p := range t.GetCopied() {
		out.Copied = append(out.Copied, app.Part{Path: p.GetPath(), Size: p.GetSize()})
	}
	return out
}

func pastOut(p app.Past) *apppb.PluginPast {
	var ms int64
	if !p.Updated.IsZero() {
		ms = p.Updated.UnixMilli()
	}
	return &apppb.PluginPast{Native: p.Native, Cwd: p.Cwd, Title: p.Title, UpdatedMs: ms, Branch: p.Branch}
}

func pastIn(p *apppb.PluginPast) app.Past {
	var at time.Time
	if p.GetUpdatedMs() != 0 {
		at = time.UnixMilli(p.GetUpdatedMs())
	}
	return app.Past{Native: p.GetNative(), Cwd: p.GetCwd(), Title: p.GetTitle(), Updated: at, Branch: p.GetBranch()}
}

func usageOut(u app.Usage) *apppb.PluginUsage {
	var ms int64
	if !u.At.IsZero() {
		ms = u.At.UnixMilli()
	}
	t := u.Tokens
	return &apppb.PluginUsage{
		Id: u.ID, AtMs: ms, Provider: u.Provider, Through: u.Through, Model: u.Model, Cwd: u.Cwd,
		Tokens: &apppb.PluginTokens{
			Input: t.Input, CacheRead: t.CacheRead, CacheWrite: t.CacheWrite,
			CacheWriteHour: t.CacheWriteHour, CacheWriteUnstated: t.CacheWriteUnstated, Output: t.Output,
		},
		Unpriced: u.Unpriced, Subagent: u.Subagent, Window: u.Window, Context: u.Context, Compacted: u.Compacted, Boundary: u.Boundary,
	}
}

func usageIn(u *apppb.PluginUsage) app.Usage {
	var at time.Time
	if u.GetAtMs() != 0 {
		at = time.UnixMilli(u.GetAtMs())
	}
	t := u.GetTokens()
	return app.Usage{
		ID: u.GetId(), At: at, Provider: u.GetProvider(), Through: u.GetThrough(), Model: u.GetModel(), Cwd: u.GetCwd(),
		Tokens: app.Tokens{
			Input: t.GetInput(), CacheRead: t.GetCacheRead(), CacheWrite: t.GetCacheWrite(),
			CacheWriteHour: t.GetCacheWriteHour(), CacheWriteUnstated: t.GetCacheWriteUnstated(), Output: t.GetOutput(),
		},
		Unpriced: u.GetUnpriced(), Subagent: u.GetSubagent(), Window: u.GetWindow(), Context: u.GetContext(), Compacted: u.GetCompacted(), Boundary: u.GetBoundary(),
	}
}

func outsideOut(list []app.Outside) *apppb.PluginOutside {
	out := &apppb.PluginOutside{}
	for _, o := range list {
		out.Sessions = append(out.Sessions, &apppb.PluginOutsideSession{Native: o.Native, Busy: o.Busy, Terminal: o.Terminal})
	}
	return out
}

func outsideIn(o *apppb.PluginOutside) []app.Outside {
	out := make([]app.Outside, 0, len(o.GetSessions()))
	for _, s := range o.GetSessions() {
		out = append(out, app.Outside{Native: s.GetNative(), Busy: s.GetBusy(), Terminal: s.GetTerminal()})
	}
	return out
}

func liveOut(live map[string]time.Time) *apppb.PluginLiveSessions {
	out := &apppb.PluginLiveSessions{}
	for native, at := range live {
		var ms int64
		if !at.IsZero() {
			ms = at.UnixMilli()
		}
		out.Sessions = append(out.Sessions, &apppb.PluginLiveSession{Native: native, SinceMs: ms})
	}
	return out
}

func liveIn(l *apppb.PluginLiveSessions) map[string]time.Time {
	out := make(map[string]time.Time, len(l.GetSessions()))
	for _, s := range l.GetSessions() {
		var at time.Time
		if s.GetSinceMs() != 0 {
			at = time.UnixMilli(s.GetSinceMs())
		}
		out[s.GetNative()] = at
	}
	return out
}
