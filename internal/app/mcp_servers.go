package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	mcpServers          = "mcp-servers"
	mcpSecretPrefix     = "mcp-"
	maxMCPServers       = 64
	maxMCPServerName    = 64
	maxMCPCommand       = 1024
	maxMCPArgs          = 64
	maxMCPArg           = 1024
	maxMCPURL           = 2048
	maxMCPSecretEntries = 64
	maxMCPKeyName       = 128
	maxMCPSecretValue   = 8 << 10
	maxMCPAgents        = 32
	maxMCPNote          = 256
	maxMCPSecretFile    = 1 << 20
	maxMCPTimeoutSec    = 600
	maxMCPIdleSec       = 3600
)

var mcpServerNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

// MCPServer is an external MCP server resolved for an agent session.
type MCPServer struct {
	ID                string
	Name              string
	Transport         apppb.McpTransport
	Command           string
	Args              []string
	URL               string
	SecretFile        string
	SecretVersion     string
	DisabledTools     []string
	StartupTimeoutSec uint32
	CallTimeoutSec    uint32
}

// MCPSecrets holds the private environment variables and HTTP headers of an
// external MCP server, kept in a mode-0600 file under App.Secrets.
type MCPSecrets struct {
	Env     map[string]string `json:"env,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

func (s MCPSecrets) empty() bool { return len(s.Env) == 0 && len(s.Headers) == 0 }

func (s MCPSecrets) equal(o MCPSecrets) bool {
	return maps.Equal(s.Env, o.Env) && maps.Equal(s.Headers, o.Headers)
}

// ReadMCPSecrets reads an external MCP server's secret file; an empty path
// returns empty maps.
func ReadMCPSecrets(path string) (MCPSecrets, error) {
	if path == "" {
		return MCPSecrets{}, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return MCPSecrets{}, err
	}
	if len(b) > maxMCPSecretFile {
		return MCPSecrets{}, errors.New("MCP secret file exceeds size limit")
	}
	var out MCPSecrets
	if err := json.Unmarshal(b, &out); err != nil {
		return MCPSecrets{}, err
	}
	return out, nil
}

// MCPServersKey returns a deterministic digest of the external MCP servers
// attached to a session, so agent plugins can detect when an idle session
// must restart or reopen with updated MCP servers.
func MCPServersKey(servers []MCPServer) string {
	if len(servers) == 0 {
		return ""
	}
	h := sha256.New()
	for _, s := range servers {
		h.Write([]byte(s.ID))
		h.Write([]byte{0})
		h.Write([]byte(s.Name))
		h.Write([]byte{0})
		h.Write([]byte(s.Transport.String()))
		h.Write([]byte{0})
		h.Write([]byte(s.Command))
		h.Write([]byte{0})
		for _, arg := range s.Args {
			h.Write([]byte(arg))
			h.Write([]byte{1})
		}
		h.Write([]byte{0})
		h.Write([]byte(s.URL))
		h.Write([]byte{0})
		h.Write([]byte(s.SecretVersion))
		h.Write([]byte{0})
		for _, dt := range s.DisabledTools {
			h.Write([]byte(dt))
			h.Write([]byte{1})
		}
		h.Write([]byte{byte(s.StartupTimeoutSec >> 8), byte(s.StartupTimeoutSec), byte(s.CallTimeoutSec >> 8), byte(s.CallTimeoutSec)})
		h.Write([]byte{2})
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func networkSharedMCP(s *apppb.McpServer) bool { return !s.GetLocal() }

func (a *App) mcpSecretFile(s *apppb.McpServer) string {
	if a.Secrets == "" || s.GetSecretVersion() == "" {
		return ""
	}
	return filepath.Join(a.Secrets, mcpSecretPrefix+s.GetId()+"."+s.GetSecretVersion())
}

func (a *App) writeMCPSecret(id, version string, sec MCPSecrets) error {
	if err := os.MkdirAll(a.Secrets, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(sec)
	if err != nil {
		return err
	}
	name := mcpSecretPrefix + id + "." + version
	path := filepath.Join(a.Secrets, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

func (a *App) mcpSecretFiles() (map[string]string, error) {
	if a.Secrets == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(a.Secrets)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		rest, ok := strings.CutPrefix(e.Name(), mcpSecretPrefix)
		if !ok {
			continue
		}
		id, _, ok := strings.Cut(rest, ".")
		if ok && validID(id) {
			files[e.Name()] = id
		}
	}
	return files, nil
}

func (a *App) dropMCPSecrets(id string) error {
	files, err := a.mcpSecretFiles()
	if err != nil {
		return err
	}
	for name, of := range files {
		if of != id {
			continue
		}
		if err := os.Remove(filepath.Join(a.Secrets, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (a *App) dropUnnamedMCPSecrets(ctx context.Context) error {
	if a.Secrets == "" {
		return nil
	}
	return a.srv.Update(ctx, func(tx state.Tx) error {
		files, err := a.mcpSecretFiles()
		if err != nil {
			return err
		}
		for name, id := range files {
			s, err := loadMCPServer(tx, id)
			switch {
			case err == nil && s.GetSecretVersion() != "" && filepath.Base(a.mcpSecretFile(s)) == name:
				continue
			case err != nil && !isNotFound(err):
				return err
			}
			if err := os.Remove(filepath.Join(a.Secrets, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return nil
	})
}

func (a *App) mcpSecretsLoop(ctx context.Context) {
	for {
		if err := a.dropUnnamedMCPSecrets(ctx); err != nil && ctx.Err() == nil {
			slog.Info("removing replaced MCP server secrets failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-a.mcpSecretsChanged:
		}
	}
}

func loadMCPServer(tx state.Tx, id string) (*apppb.McpServer, error) {
	b, ok, err := tx.Get(mcpServers, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &state.Rejection{Code: "not_found", Message: "no MCP server " + id}
	}
	s := &apppb.McpServer{}
	return s, proto.Unmarshal(b, s)
}

func allMCPServersTx(tx state.Tx) ([]*apppb.McpServer, error) {
	all, err := ids(tx, mcpServers)
	if err != nil {
		return nil, err
	}
	out := make([]*apppb.McpServer, 0, len(all))
	for _, id := range all {
		s, err := loadMCPServer(tx, id)
		if isNotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func addMCPServerID(tx state.Tx, id string) error {
	all, err := ids(tx, mcpServers)
	if err != nil {
		return err
	}
	if slices.Contains(all, id) {
		return nil
	}
	return saveIDs(tx, mcpServers, append(all, id))
}

func removeMCPServerID(tx state.Tx, id string) error {
	all, err := ids(tx, mcpServers)
	if err != nil {
		return err
	}
	next := slices.DeleteFunc(all, func(x string) bool { return x == id })
	return saveIDs(tx, mcpServers, next)
}

func redactedMCPServer(s *apppb.McpServer) *apppb.McpServer {
	c := proto.CloneOf(s)
	c.SecretVersion = ""
	return c
}

func secretHint(v string) string {
	if len(v) < hintFrom {
		return ""
	}
	return "…" + v[len(v)-4:]
}

func redactedEntries(m map[string]string) []*apppb.McpSecretEntry {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]*apppb.McpSecretEntry, 0, len(keys))
	for _, k := range keys {
		out = append(out, &apppb.McpSecretEntry{Name: k, Hint: secretHint(m[k])})
	}
	return out
}

func validMCPServerName(name string) bool {
	if !mcpServerNameRe.MatchString(name) {
		return false
	}
	lower := strings.ToLower(name)
	return lower != "vandra" && !strings.HasPrefix(lower, "vandra_")
}

func validEnvKey(k string) bool {
	if k == "" || len(k) > maxMCPKeyName {
		return false
	}
	return !strings.ContainsFunc(k, func(r rune) bool {
		return r == '=' || r == 0 || r > 0x7f || unicode.IsControl(r) || unicode.IsSpace(r)
	})
}

func validHeaderKey(k string) bool {
	if k == "" || len(k) > maxMCPKeyName {
		return false
	}
	return !strings.ContainsFunc(k, func(r rune) bool {
		return r <= 0x20 || r >= 0x7f || r == ':'
	})
}

func validSecretValue(v string) bool {
	return len(v) <= maxMCPSecretValue && !strings.ContainsFunc(v, unicode.IsControl)
}

func cleanMCPAgents(in []string) ([]string, error) {
	if len(in) > maxMCPAgents {
		return nil, invalid("an MCP server lists at most 32 agents")
	}
	var out []string
	for _, id := range in {
		id = strings.TrimSpace(id)
		if !validAgentID(id) {
			return nil, invalid("invalid agent id " + id)
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out, nil
}

func mergeSecrets(given map[string]string, keep []string, prev map[string]string, validKey func(string) bool, kind string) (map[string]string, error) {
	out := map[string]string{}
	for _, k := range keep {
		k = strings.TrimSpace(k)
		if !validKey(k) {
			return nil, invalid("invalid " + kind + " name")
		}
		if v, ok := prev[k]; ok {
			out[k] = v
		}
	}
	for k, v := range given {
		k = strings.TrimSpace(k)
		if !validKey(k) {
			return nil, invalid("invalid " + kind + " name")
		}
		if !validSecretValue(v) {
			return nil, invalid("a " + kind + " value must be one line of at most 8 KiB")
		}
		out[k] = v
	}
	if len(out) > maxMCPSecretEntries {
		return nil, invalid("an MCP server has at most 64 " + kind + " entries")
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func (a *App) saveMCPServerCmd(_ context.Context, c state.Call) error {
	m := &apppb.SaveMcpServer{}
	if err := proto.Unmarshal(c.Payload, m); err != nil {
		return invalid("malformed payload")
	}
	saved, err := a.saveMCPServer(c.Tx, m)
	if err != nil {
		return err
	}
	out, err := proto.Marshal(&apppb.SavedMcpServer{Server: redactedMCPServer(saved)})
	if err != nil {
		return err
	}
	return setCallResult(c, out)
}

func (a *App) saveMCPServer(tx state.Tx, m *apppb.SaveMcpServer) (*apppb.McpServer, error) {
	if m.GetId() == "" {
		m = proto.CloneOf(m)
		m.Id = uri.NewID().String()
	}
	if !validID(m.GetId()) {
		return nil, invalid("MCP server id must be 26 lowercase base32 characters")
	}
	at := time.Now().UnixMilli()
	var newest int64
	old, err := loadMCPServer(tx, m.GetId())
	switch {
	case err == nil:
		newest = old.GetUpdatedMs()
	case !isNotFound(err):
		return nil, err
	default:
		old = nil
	}
	r, err := loadMCPServerRemoved(tx, m.GetId())
	if err != nil {
		return nil, err
	}
	if r != nil {
		newest = max(newest, r.GetAtMs())
	}
	if newest == math.MaxInt64 {
		return nil, invalid("MCP server revision is out of range")
	}
	var prev MCPSecrets
	if old != nil && old.GetSecretVersion() != "" {
		prev, _ = ReadMCPSecrets(a.mcpSecretFile(old))
	}
	var env, headers map[string]string
	switch m.GetTransport() {
	case apppb.McpTransport_MCP_TRANSPORT_STDIO:
		if len(m.GetHeaders()) > 0 || len(m.GetKeepHeaders()) > 0 {
			return nil, invalid("a stdio MCP server takes no HTTP headers")
		}
		if env, err = mergeSecrets(m.GetEnv(), m.GetKeepEnv(), prev.Env, validEnvKey, "env"); err != nil {
			return nil, err
		}
	case apppb.McpTransport_MCP_TRANSPORT_HTTP, apppb.McpTransport_MCP_TRANSPORT_SSE:
		if len(m.GetEnv()) > 0 || len(m.GetKeepEnv()) > 0 {
			return nil, invalid("a remote MCP server takes no environment variables")
		}
		if headers, err = mergeSecrets(m.GetHeaders(), m.GetKeepHeaders(), prev.Headers, validHeaderKey, "header"); err != nil {
			return nil, err
		}
	default:
		return nil, invalid("unknown MCP transport")
	}
	return a.saveMCPServerAt(tx, m, MCPSecrets{Env: env, Headers: headers}, max(at, newest+1), true)
}

func (a *App) saveMCPServerAt(tx state.Tx, m *apppb.SaveMcpServer, sec MCPSecrets, at int64, checkUniqueName bool) (*apppb.McpServer, error) {
	if !validProviderTime(at) {
		return nil, invalid("MCP server revision is out of range")
	}
	if !validID(m.GetId()) {
		return nil, invalid("MCP server id must be 26 lowercase base32 characters")
	}
	name := strings.TrimSpace(m.GetName())
	if !validMCPServerName(name) {
		return nil, invalid("MCP server name must be 1..64 letters, digits, - or _, and not \"vandra\"")
	}
	note := strings.TrimSpace(m.GetNote())
	if len(note) > maxMCPNote || !printable(note) {
		return nil, invalid("note must be one line of at most 256 bytes")
	}
	agents, err := cleanMCPAgents(m.GetAgents())
	if err != nil {
		return nil, err
	}
	disabledTools, err := cleanToolNames(m.GetDisabledTools())
	if err != nil {
		return nil, err
	}
	if m.GetStartupTimeoutSec() > maxMCPTimeoutSec {
		return nil, invalid("startup timeout must be at most 600 seconds")
	}
	if m.GetCallTimeoutSec() > maxMCPTimeoutSec {
		return nil, invalid("call timeout must be at most 600 seconds")
	}
	if m.GetIdleTimeoutSec() > maxMCPIdleSec {
		return nil, invalid("idle timeout must be at most 3600 seconds")
	}
	var cmd string
	var args []string
	var rawURL string
	switch m.GetTransport() {
	case apppb.McpTransport_MCP_TRANSPORT_STDIO:
		cmd = strings.TrimSpace(m.GetCommand())
		if cmd == "" || len(cmd) > maxMCPCommand || !printable(cmd) {
			return nil, invalid("a stdio MCP server needs a command of at most 1024 bytes")
		}
		if strings.TrimSpace(m.GetUrl()) != "" {
			return nil, invalid("a stdio MCP server takes no URL")
		}
		if len(m.GetArgs()) > maxMCPArgs {
			return nil, invalid("a stdio MCP server takes at most 64 arguments")
		}
		for _, arg := range m.GetArgs() {
			if len(arg) > maxMCPArg || strings.ContainsRune(arg, 0) {
				return nil, invalid("an argument must be at most 1024 bytes without NUL")
			}
			args = append(args, arg)
		}
		sec.Headers = nil
	case apppb.McpTransport_MCP_TRANSPORT_HTTP, apppb.McpTransport_MCP_TRANSPORT_SSE:
		rawURL = strings.TrimSpace(m.GetUrl())
		if rawURL == "" || len(rawURL) > maxMCPURL || !printable(rawURL) {
			return nil, invalid("a remote MCP server needs a URL of at most 2048 bytes")
		}
		u, err := url.Parse(rawURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, invalid("URL must start with http:// or https://")
		}
		if strings.TrimSpace(m.GetCommand()) != "" || len(m.GetArgs()) > 0 {
			return nil, invalid("a remote MCP server takes no command or arguments")
		}
		sec.Env = nil
	default:
		return nil, invalid("unknown MCP transport")
	}

	existing, err := allMCPServersTx(tx)
	if err != nil {
		return nil, err
	}
	var old *apppb.McpServer
	for _, s := range existing {
		if s.GetId() == m.GetId() {
			old = s
			continue
		}
		if checkUniqueName && strings.EqualFold(s.GetName(), name) {
			return nil, invalid("an MCP server named " + name + " already exists")
		}
	}
	if old == nil && len(existing) >= maxMCPServers {
		return nil, invalid("a Network keeps at most 64 external MCP servers")
	}

	version := ""
	if !sec.empty() {
		if a.Secrets == "" {
			return nil, invalid("this Node keeps no secrets")
		}
		same := false
		if old != nil && old.GetSecretVersion() != "" {
			if was, err := ReadMCPSecrets(a.mcpSecretFile(old)); err == nil && sec.equal(was) {
				same = true
				version = old.GetSecretVersion()
			}
		}
		if !same {
			version = newKeyVersion()
			if err := a.writeMCPSecret(m.GetId(), version, sec); err != nil {
				return nil, err
			}
			signal(a.mcpSecretsChanged)
		}
	} else if old != nil && old.GetSecretVersion() != "" {
		signal(a.mcpSecretsChanged)
	}

	row := &apppb.McpServer{
		Id:                m.GetId(),
		Name:              name,
		Transport:         m.GetTransport(),
		Command:           cmd,
		Args:              args,
		Env:               redactedEntries(sec.Env),
		Url:               rawURL,
		Headers:           redactedEntries(sec.Headers),
		Enabled:           m.GetEnabled(),
		Agents:            agents,
		Note:              note,
		UpdatedMs:         at,
		SecretVersion:     version,
		DisabledTools:     disabledTools,
		StartupTimeoutSec: m.GetStartupTimeoutSec(),
		CallTimeoutSec:    m.GetCallTimeoutSec(),
		IdleTimeoutSec:    m.GetIdleTimeoutSec(),
		KeepAlive:         m.GetKeepAlive(),
		Local:             m.GetLocal(),
		Direct:            m.GetDirect(),
	}
	b, err := proto.Marshal(row)
	if err != nil {
		return nil, err
	}
	switch {
	case networkSharedMCP(row):
		if err := tx.Delete(mcpServerRemoved, m.GetId()); err != nil {
			return nil, err
		}
		signal(a.mcpServersChanged)
	case old != nil && networkSharedMCP(old):
		// Turning a shared server local acts as a removal for peer Nodes while
		// preserving the server locally on this Node.
		if err := putMCPServerRemoved(tx, m.GetId(), max(at, old.GetUpdatedMs())); err != nil {
			return nil, err
		}
		signal(a.mcpServersChanged)
	}
	if err := tx.Put(mcpServers, m.GetId(), b); err != nil {
		return nil, err
	}
	if err := addMCPServerID(tx, m.GetId()); err != nil {
		return nil, err
	}
	if a.mcpHub != nil {
		a.mcpHub.invalidateServer(m.GetId())
	}
	return row, nil
}

func (a *App) deleteMCPServer(tx state.Tx, m *apppb.DeleteMcpServer) error {
	if !validID(m.GetId()) {
		return invalid("MCP server id must be 26 lowercase base32 characters")
	}
	s, err := loadMCPServer(tx, m.GetId())
	if err != nil {
		return err
	}
	if networkSharedMCP(s) {
		at := max(time.Now().UnixMilli(), s.GetUpdatedMs())
		if err := putMCPServerRemoved(tx, m.GetId(), at); err != nil {
			return err
		}
		signal(a.mcpServersChanged)
	}
	if err := a.dropMCPSecrets(m.GetId()); err != nil {
		return err
	}
	if err := tx.Delete(mcpServers, m.GetId()); err != nil {
		return err
	}
	if err := removeMCPServerID(tx, m.GetId()); err != nil {
		return err
	}
	if a.mcpHub != nil {
		a.mcpHub.invalidateServer(m.GetId())
	}
	return nil
}

// resolvedMCPServers returns the matching external MCP servers for agentID
// and cwd after applying enabled flags, agent filters, and per-project
// overrides, deduplicated by lowercase name and sorted deterministically.
func (a *App) resolvedMCPServers(tx state.Tx, agentID, cwd string) []*apppb.McpServer {
	list, err := allMCPServersTx(tx)
	if err != nil || len(list) == 0 {
		return nil
	}
	override := projectOverrideFor(tx, cwd)
	byName := map[string]*apppb.McpServer{}
	for _, s := range list {
		if len(s.GetAgents()) > 0 && !slices.Contains(s.GetAgents(), agentID) {
			continue
		}
		enabled := s.GetEnabled()
		if override != nil {
			if slices.Contains(override.GetDisableServers(), s.GetId()) {
				enabled = false
			} else if slices.Contains(override.GetEnableServers(), s.GetId()) {
				enabled = true
			}
		}
		if !enabled {
			continue
		}
		key := strings.ToLower(s.GetName())
		if cur := byName[key]; cur != nil {
			if cur.GetUpdatedMs() > s.GetUpdatedMs() || (cur.GetUpdatedMs() == s.GetUpdatedMs() && cur.GetId() > s.GetId()) {
				continue
			}
		}
		byName[key] = s
	}
	if len(byName) == 0 {
		return nil
	}
	chosen := make([]*apppb.McpServer, 0, len(byName))
	for _, s := range byName {
		chosen = append(chosen, s)
	}
	slices.SortFunc(chosen, func(x, y *apppb.McpServer) int {
		if c := cmp.Compare(strings.ToLower(x.GetName()), strings.ToLower(y.GetName())); c != 0 {
			return c
		}
		return cmp.Compare(x.GetId(), y.GetId())
	})
	return chosen
}

func (a *App) toRuntimeMCP(s *apppb.McpServer) MCPServer {
	return MCPServer{
		ID:                s.GetId(),
		Name:              s.GetName(),
		Transport:         s.GetTransport(),
		Command:           s.GetCommand(),
		Args:              slices.Clone(s.GetArgs()),
		URL:               s.GetUrl(),
		SecretFile:        a.mcpSecretFile(s),
		SecretVersion:     s.GetSecretVersion(),
		DisabledTools:     slices.Clone(s.GetDisabledTools()),
		StartupTimeoutSec: s.GetStartupTimeoutSec(),
		CallTimeoutSec:    s.GetCallTimeoutSec(),
	}
}

// sessionMCPServers resolves external MCP servers for a session turn on
// agentID in cwd. When the Network MCP Hub is enabled and non-direct servers
// exist, non-direct servers are aggregated behind one local Hub entry while
// direct servers stay attached directly.
func (a *App) sessionMCPServers(tx state.Tx, agentID, cwd string) []MCPServer {
	chosen := a.resolvedMCPServers(tx, agentID, cwd)
	if len(chosen) == 0 {
		return nil
	}
	settings, _ := loadMCPSettings(tx)
	if settings.GetHubEnabled() && a.mcpHub != nil {
		var direct []MCPServer
		var routed []*apppb.McpServer
		for _, s := range chosen {
			if s.GetDirect() {
				direct = append(direct, a.toRuntimeMCP(s))
			} else {
				routed = append(routed, s)
			}
		}
		if len(routed) > 0 {
			if hubSrv, ok := a.mcpHub.entry(agentID, cwd, routed, hubOnDemand(settings)); ok {
				return append([]MCPServer{hubSrv}, direct...)
			}
		}
		return direct
	}
	out := make([]MCPServer, 0, len(chosen))
	for _, s := range chosen {
		out = append(out, a.toRuntimeMCP(s))
	}
	return out
}

const (
	mcpServerListQuery = "mcpServer.list"
	mcpServerTestQuery = "mcpServer.test"
)

type mcpServerLister struct{ a *App }

func (q mcpServerLister) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.ListMcpServers{}) != nil {
		return nil, invalid("malformed query")
	}
	var list []*apppb.McpServer
	err := q.a.eachEntity(ctx, mcpServers, func(b []byte) {
		s := &apppb.McpServer{}
		if proto.Unmarshal(b, s) == nil {
			list = append(list, redactedMCPServer(s))
		}
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(list, func(x, y *apppb.McpServer) int {
		if c := cmp.Compare(strings.ToLower(x.GetName()), strings.ToLower(y.GetName())); c != 0 {
			return c
		}
		return cmp.Compare(x.GetId(), y.GetId())
	})
	return proto.Marshal(&apppb.ListedMcpServers{Servers: list})
}
