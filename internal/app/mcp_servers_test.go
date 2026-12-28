package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/mcpclient"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	mcpHeaderSecret = "Bearer mcp-secret-token-000000000000abcd"
	mcpEnvSecret    = "env-secret-value-000000000000wxyz"
)

func (f *fixture) storedMCPServer(id string) *apppb.McpServer {
	b, ok := f.rows(mcpServers)[id]
	if !ok {
		return nil
	}
	s := &apppb.McpServer{}
	if err := proto.Unmarshal(b, s); err != nil {
		f.t.Fatal(err)
	}
	return s
}

func (f *fixture) heldMCPSecrets(id string) MCPSecrets {
	s := f.storedMCPServer(id)
	if s == nil || s.GetSecretVersion() == "" {
		return MCPSecrets{}
	}
	sec, err := ReadMCPSecrets(f.app.mcpSecretFile(s))
	if err != nil {
		return MCPSecrets{}
	}
	return sec
}

func TestMCPServerCRUDAndSecretRedaction(t *testing.T) {
	secrets := filepath.Join(t.TempDir(), "secrets")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Secrets = secrets })

	// Save HTTP server with a long secret header and a short header.
	id := uri.NewID().String()
	f.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        id,
		Name:      "linear",
		Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP,
		Url:       "https://mcp.example/linear",
		Headers: map[string]string{
			"Authorization": mcpHeaderSecret,
			"X-Short":       "tiny",
		},
		Enabled: true,
		Agents:  []string{"codex", "claude"},
		Note:    "Issue tracker",
	})

	// Entity store must never hold raw secrets.
	for _, b := range f.rows(mcpServers) {
		if bytes.Contains(b, []byte(mcpHeaderSecret)) || bytes.Contains(b, []byte("mcp-secret-token")) || bytes.Contains(b, []byte("tiny")) {
			t.Fatal("mcp-servers collection holds raw secret values")
		}
	}
	row := f.storedMCPServer(id)
	if row == nil || row.GetName() != "linear" || !row.GetEnabled() || !slices.Equal(row.GetAgents(), []string{"claude", "codex"}) {
		t.Fatalf("stored server = %v", row)
	}
	if len(row.GetHeaders()) != 2 || row.GetHeaders()[0].GetName() != "Authorization" || row.GetHeaders()[0].GetHint() != "…abcd" ||
		row.GetHeaders()[1].GetName() != "X-Short" || row.GetHeaders()[1].GetHint() != "" {
		t.Fatalf("redacted headers = %v", row.GetHeaders())
	}
	secPath := f.app.mcpSecretFile(row)
	st, err := os.Stat(secPath)
	if err != nil || !privateMode(st.Mode()) {
		t.Fatalf("secret file stat = %v, %v", st, err)
	}

	// Update keeping Authorization, dropping X-Short, adding X-Workspace.
	f.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:          id,
		Name:        "linear",
		Transport:   apppb.McpTransport_MCP_TRANSPORT_HTTP,
		Url:         "https://mcp.example/linear-v2",
		KeepHeaders: []string{"Authorization"},
		Headers:     map[string]string{"X-Workspace": "acme-workspace-token-1234"},
		Enabled:     true,
	})
	sec := f.heldMCPSecrets(id)
	if sec.Headers["Authorization"] != mcpHeaderSecret || sec.Headers["X-Workspace"] != "acme-workspace-token-1234" || len(sec.Headers) != 2 {
		t.Fatalf("merged secrets = %v", sec.Headers)
	}

	// Validation rejects reserved names, duplicate names, and cross-transport fields.
	for name, bad := range map[string]*apppb.SaveMcpServer{
		"reserved vandra": {Name: "vandra", Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP, Url: "https://example.com"},
		"reserved prefix": {Name: "vandra_tools", Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP, Url: "https://example.com"},
		"duplicate name":  {Name: "LINEAR", Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP, Url: "https://other.example"},
		"bad scheme":      {Name: "ftp-bad", Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP, Url: "ftp://example.com"},
		"stdio with url":  {Name: "mixed", Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO, Command: "echo", Url: "https://example.com"},
		"http with env":   {Name: "mixed2", Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP, Url: "https://example.com", Env: map[string]string{"A": "1"}},
	} {
		t.Run(name, func(t *testing.T) {
			f.reject("invalid", "mcpServer.save", bad)
		})
	}

	// Delete removes both entity row and secret files.
	f.must("mcpServer.delete", &apppb.DeleteMcpServer{Id: id})
	if f.storedMCPServer(id) != nil {
		t.Fatal("deleted server still in store")
	}
	if files, err := f.app.mcpSecretFiles(); err != nil || len(files) != 0 {
		t.Fatalf("leftover secret files = %v, %v", files, err)
	}
}

func TestMCPServerNetworkSyncAndDeletion(t *testing.T) {
	one, two, _ := newSharingNodes(t)
	id := uri.NewID().String()
	two.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        id,
		Name:      "github",
		Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO,
		Command:   "npx",
		Args:      []string{"-y", "@modelcontextprotocol/server-github"},
		Env:       map[string]string{"GITHUB_TOKEN": mcpEnvSecret},
		Enabled:   true,
		Agents:    []string{"claude"},
	})
	one.eventually("one takes two's MCP server and secret", func() bool {
		return one.heldMCPSecrets(id).Env["GITHUB_TOKEN"] == mcpEnvSecret &&
			one.storedMCPServer(id).GetName() == "github"
	})
	if got := one.storedMCPServer(id); got.GetCommand() != "npx" || !slices.Equal(got.GetArgs(), []string{"-y", "@modelcontextprotocol/server-github"}) || !got.GetEnabled() {
		t.Fatalf("synced server on one = %v", got)
	}

	// Edit on one syncs back to two.
	one.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        id,
		Name:      "github",
		Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO,
		Command:   "npx",
		Args:      []string{"-y", "@modelcontextprotocol/server-github"},
		KeepEnv:   []string{"GITHUB_TOKEN"},
		Enabled:   false,
	})
	two.eventually("two takes one's edit", func() bool {
		s := two.storedMCPServer(id)
		return s != nil && !s.GetEnabled() && two.heldMCPSecrets(id).Env["GITHUB_TOKEN"] == mcpEnvSecret
	})

	// Delete on one removes from two and does not return.
	one.must("mcpServer.delete", &apppb.DeleteMcpServer{Id: id})
	two.eventually("two removes deleted server", func() bool {
		return two.storedMCPServer(id) == nil && len(two.heldMCPSecrets(id).Env) == 0
	})
	one.app.pullAllMCPServers(one.ctx)
	two.app.pullAllMCPServers(two.ctx)
	if one.storedMCPServer(id) != nil || two.storedMCPServer(id) != nil {
		t.Fatal("deleted MCP server came back after re-sync")
	}
}

func TestMCPServerTokenAuthorizationAndHTTPAPI(t *testing.T) {
	secrets := filepath.Join(t.TempDir(), "secrets")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Secrets = secrets })
	h := f.app.APIHandler()

	call := func(tok, method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/"+method, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	netRead, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	netControl, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	nodeManage, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MANAGE, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Node{Node: &apppb.TokenNode{Node: f.app.selfID()}},
	}, time.Hour)
	projRead, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Node: f.app.selfID(), Dir: "/tmp/proj"}},
	}, time.Hour)
	netManage, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MANAGE, networkScope(), time.Hour)

	saveBody := `{"name":"supervandra","transport":"MCP_TRANSPORT_HTTP","url":"https://mcp.example/sv","headers":{"Authorization":"` + mcpHeaderSecret + `"},"enabled":true}`

	// READ, CONTROL, and Node-scoped MANAGE tokens cannot mutate Network-wide MCP servers.
	for label, tok := range map[string]string{
		"net-read":    netRead,
		"net-control": netControl,
		"node-manage": nodeManage,
	} {
		if rec := call(tok, "mcpServer.save", saveBody); rec.Code != http.StatusForbidden {
			t.Errorf("%s save: status %d (%s), want 403", label, rec.Code, rec.Body.String())
		}
	}

	// Project-scoped READ token cannot list MCP servers.
	if rec := call(projRead, "mcpServer.list", `{}`); rec.Code != http.StatusForbidden {
		t.Fatalf("project-read list: status %d, want 403", rec.Code)
	}

	// Network-scoped MANAGE token saves a server without passing id (auto-generated).
	rec := call(netManage, "mcpServer.save", saveBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("net-manage save: status %d (%s)", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), mcpHeaderSecret) {
		t.Fatalf("save response leaked secret: %s", rec.Body.String())
	}
	var saved struct {
		Server struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Headers []struct {
				Name string `json:"name"`
				Hint string `json:"hint"`
			} `json:"headers"`
		} `json:"server"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil || !validID(saved.Server.ID) || saved.Server.Name != "supervandra" {
		t.Fatalf("unexpected save response: %s (%v)", rec.Body.String(), err)
	}
	if len(saved.Server.Headers) != 1 || saved.Server.Headers[0].Name != "Authorization" || saved.Server.Headers[0].Hint != "…abcd" {
		t.Fatalf("unexpected redacted headers: %+v", saved.Server.Headers)
	}

	// Network-scoped READ token can list servers and never receives raw secrets.
	rec = call(netRead, "mcpServer.list", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("net-read list: status %d (%s)", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), mcpHeaderSecret) || !strings.Contains(rec.Body.String(), "supervandra") {
		t.Fatalf("list response = %s", rec.Body.String())
	}

	// Network-scoped READ token cannot delete.
	if rec := call(netRead, "mcpServer.delete", fmt.Sprintf(`{"id":%q}`, saved.Server.ID)); rec.Code != http.StatusForbidden {
		t.Fatalf("net-read delete: status %d, want 403", rec.Code)
	}

	// Network-scoped MANAGE token can delete.
	if rec := call(netManage, "mcpServer.delete", fmt.Sprintf(`{"id":%q}`, saved.Server.ID)); rec.Code != http.StatusOK {
		t.Fatalf("net-manage delete: status %d (%s)", rec.Code, rec.Body.String())
	}

	// Built-in tools, MCP settings, and project override token permissions.
	if rec := call(netRead, "mcpServer.builtin", `{}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "session_list") {
		t.Fatalf("net-read builtin: status %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := call(netRead, "mcpSettings.get", `{}`); rec.Code != http.StatusOK {
		t.Fatalf("net-read settings get: status %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := call(netRead, "mcpSettings.save", `{"settings":{"hubEnabled":true}}`); rec.Code != http.StatusForbidden {
		t.Fatalf("net-read settings save: status %d, want 403", rec.Code)
	}
	if rec := call(netManage, "mcpSettings.save", `{"settings":{"hubEnabled":true}}`); rec.Code != http.StatusOK {
		t.Fatalf("net-manage settings save: status %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := call(netRead, "project.listMcpOverrides", `{}`); rec.Code != http.StatusOK {
		t.Fatalf("net-read project.listMcpOverrides: status %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := call(netRead, "project.setMcpOverrides", `{"path":"/tmp/proj","overrides":{}}`); rec.Code != http.StatusForbidden {
		t.Fatalf("net-read project.setMcpOverrides: status %d, want 403", rec.Code)
	}
	if rec := call(netManage, "project.setMcpOverrides", `{"path":"/tmp/proj","overrides":{}}`); rec.Code != http.StatusOK {
		t.Fatalf("net-manage project.setMcpOverrides: status %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestSessionMCPServersFilteringAndProbe(t *testing.T) {
	secrets := filepath.Join(t.TempDir(), "secrets")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Secrets = secrets })

	// Start a synthetic MCP Streamable HTTP server that checks Authorization.
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != mcpHeaderSecret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"test"}}}`, req.ID)
		case "tools/list":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"search","description":"Search docs"},{"name":"fetch","description":"Fetch doc"}]}}`, req.ID)
		}
	}))
	defer httpSrv.Close()

	globalID := uri.NewID().String()
	claudeOnlyID := uri.NewID().String()
	disabledID := uri.NewID().String()

	f.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        globalID,
		Name:      "docs",
		Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP,
		Url:       httpSrv.URL,
		Headers:   map[string]string{"Authorization": mcpHeaderSecret},
		Enabled:   true,
	})
	f.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        claudeOnlyID,
		Name:      "claude_only",
		Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO,
		Command:   "echo",
		Enabled:   true,
		Agents:    []string{"claude"},
	})
	f.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        disabledID,
		Name:      "paused",
		Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO,
		Command:   "echo",
		Enabled:   false,
	})

	// Check per-agent resolution.
	var claudeList, codexList []MCPServer
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		claudeList = f.app.sessionMCPServers(tx, "claude", "")
		codexList = f.app.sessionMCPServers(tx, "codex", "")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(claudeList) != 2 || claudeList[0].Name != "claude_only" || claudeList[1].Name != "docs" {
		t.Fatalf("claude servers = %+v", claudeList)
	}
	if len(codexList) != 1 || codexList[0].Name != "docs" {
		t.Fatalf("codex servers = %+v", codexList)
	}

	// Probe HTTP server via mcpServer.test.
	raw, err := mcpServerTester{f.app}.Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.TestMcpServer{Id: globalID}))
	if err != nil {
		t.Fatalf("mcpServer.test query: %v", err)
	}
	var res apppb.McpServerTestResult
	if err := proto.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	if !res.GetOk() || res.GetState() != "ok" || res.GetToolCount() != 2 || len(res.GetTools()) != 2 || res.GetTools()[0].GetName() != "search" {
		t.Fatalf("probe result = %v", &res)
	}

	// Probe with bad credentials reports structured state "auth".
	badAuthID := uri.NewID().String()
	f.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        badAuthID,
		Name:      "docs_unauth",
		Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP,
		Url:       httpSrv.URL,
		Headers:   map[string]string{"Authorization": "Bearer wrong-token-value-1234"},
		Enabled:   true,
	})
	rawAuth, err := mcpServerTester{f.app}.Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.TestMcpServer{Id: badAuthID}))
	if err != nil {
		t.Fatalf("mcpServer.test unauth query: %v", err)
	}
	var authRes apppb.McpServerTestResult
	if err := proto.Unmarshal(rawAuth, &authRes); err != nil {
		t.Fatal(err)
	}
	if authRes.GetOk() || authRes.GetState() != "auth" || authRes.GetWhy() == "" {
		t.Fatalf("unauth probe result = %v, want state=auth", &authRes)
	}
}

func TestMCPServerLocalIsolationAndSharedToLocalTransition(t *testing.T) {
	one, two, _ := newSharingNodes(t)
	localID := uri.NewID().String()
	two.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        localID,
		Name:      "local_only",
		Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO,
		Command:   "echo",
		Env:       map[string]string{"KEY": mcpEnvSecret},
		Enabled:   true,
		Local:     true,
	})
	one.app.pullAllMCPServers(one.ctx)
	if one.storedMCPServer(localID) != nil {
		t.Fatal("local MCP server leaked to peer Node")
	}

	// Shared server syncs to one; switching it to local removes it from one while keeping it on two.
	sharedID := uri.NewID().String()
	two.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        sharedID,
		Name:      "shared_srv",
		Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO,
		Command:   "echo",
		Env:       map[string]string{"KEY": mcpEnvSecret},
		Enabled:   true,
		Local:     false,
	})
	one.eventually("one receives shared server", func() bool {
		return one.storedMCPServer(sharedID) != nil
	})
	two.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        sharedID,
		Name:      "shared_srv",
		Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO,
		Command:   "echo",
		KeepEnv:   []string{"KEY"},
		Enabled:   true,
		Local:     true,
	})
	one.eventually("one removes server moved to local on two", func() bool {
		return one.storedMCPServer(sharedID) == nil
	})
	if two.storedMCPServer(sharedID) == nil || two.heldMCPSecrets(sharedID).Env["KEY"] != mcpEnvSecret {
		t.Fatal("two lost local server or its secrets")
	}
}

func TestBuiltinMCPToolsAndSettingsSync(t *testing.T) {
	one, two, _ := newSharingNodes(t)
	raw, err := builtinMCPLister{one.app}.Query(one.ctx, keywire.Peer{Role: keywire.RoleMember}, nil)
	if err != nil {
		t.Fatalf("mcpServer.builtin: %v", err)
	}
	var listed apppb.BuiltinMcpTools
	if err := proto.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.GetTools()) == 0 {
		t.Fatal("expected built-in Vandra MCP tools")
	}
	targetTool := listed.GetTools()[0].GetName()

	two.must("mcpSettings.save", &apppb.SaveMcpSettings{
		Settings: &apppb.McpSettings{
			BuiltinDisabledTools: []string{targetTool},
			HubEnabled:           true,
		},
	})
	one.eventually("one receives two's MCP settings", func() bool {
		return one.app.builtinToolDisabled(one.ctx, targetTool)
	})
	var offered []Tool
	if err := one.app.srv.Update(one.ctx, func(tx state.Tx) error {
		offered = one.app.offeredTools(tx, false)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tool := range offered {
		if tool.Name == targetTool {
			t.Fatalf("disabled built-in tool %q still offered", targetTool)
		}
	}
}

func TestProjectMCPOverridesResolution(t *testing.T) {
	secrets := filepath.Join(t.TempDir(), "secrets")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Secrets = secrets })

	enabledID := uri.NewID().String()
	disabledID := uri.NewID().String()
	f.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        enabledID,
		Name:      "global_on",
		Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO,
		Command:   "echo",
		Enabled:   true,
	})
	f.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        disabledID,
		Name:      "global_off",
		Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO,
		Command:   "echo",
		Enabled:   false,
	})

	projDir := filepath.Join(t.TempDir(), "repo")
	subDir := filepath.Join(projDir, "pkg", "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	f.must("project.setMcpOverrides", &apppb.SetProjectMcpOverrides{
		Path: projDir,
		Overrides: &apppb.ProjectMcpOverrides{
			EnableServers:  []string{disabledID},
			DisableServers: []string{enabledID},
		},
	})

	var inProj, outside []MCPServer
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		inProj = f.app.sessionMCPServers(tx, "claude", subDir)
		outside = f.app.sessionMCPServers(tx, "claude", t.TempDir())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(inProj) != 1 || inProj[0].Name != "global_off" {
		t.Fatalf("in-project servers = %+v, want [global_off]", inProj)
	}
	if len(outside) != 1 || outside[0].Name != "global_on" {
		t.Fatalf("outside-project servers = %+v, want [global_on]", outside)
	}

	// Clearing overrides restores global defaults.
	f.must("project.setMcpOverrides", &apppb.SetProjectMcpOverrides{
		Path:      projDir,
		Overrides: &apppb.ProjectMcpOverrides{},
	})
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		inProj = f.app.sessionMCPServers(tx, "claude", subDir)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(inProj) != 1 || inProj[0].Name != "global_on" {
		t.Fatalf("after clear in-project servers = %+v, want [global_on]", inProj)
	}
}

func TestMCPHubAggregationDisabledToolsAndOnDemand(t *testing.T) {
	secrets := filepath.Join(t.TempDir(), "secrets")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Secrets = secrets })

	newUpstream := func(toolNames []string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params struct {
					Name string `json:"name"`
				} `json:"params"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			if len(req.ID) == 0 {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch req.Method {
			case "initialize":
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{}}}`, req.ID)
			case "tools/list":
				tools := make([]map[string]any, 0, len(toolNames))
				for _, n := range toolNames {
					tools = append(tools, map[string]any{
						"name":        n,
						"description": "Tool " + n,
						"inputSchema": map[string]any{"type": "object"},
					})
				}
				b, _ := json.Marshal(map[string]any{"tools": tools})
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, b)
			case "tools/call":
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"ran:%s"}]}}`, req.ID, req.Params.Name)
			}
		}))
	}

	docsSrv := newUpstream([]string{"allow", "blocked"})
	defer docsSrv.Close()
	manyNames := make([]string, 12)
	for i := range manyNames {
		manyNames[i] = fmt.Sprintf("tool_%02d", i+1)
	}
	bigSrv := newUpstream(manyNames)
	defer bigSrv.Close()

	docsID := uri.NewID().String()
	directID := uri.NewID().String()
	f.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:            docsID,
		Name:          "docs",
		Transport:     apppb.McpTransport_MCP_TRANSPORT_HTTP,
		Url:           docsSrv.URL,
		Enabled:       true,
		DisabledTools: []string{"blocked"},
	})
	f.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        directID,
		Name:      "direct_srv",
		Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP,
		Url:       docsSrv.URL,
		Enabled:   true,
		Direct:    true,
	})
	onDemandOff := false
	f.must("mcpSettings.save", &apppb.SaveMcpSettings{
		Settings: &apppb.McpSettings{
			HubEnabled:       true,
			HubToolsOnDemand: &onDemandOff,
		},
	})

	var attached []MCPServer
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		attached = f.app.sessionMCPServers(tx, "claude", "")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(attached) != 2 {
		t.Fatalf("attached = %+v, want direct_srv + vandra_hub", attached)
	}
	var hubEntry MCPServer
	var foundDirect bool
	for _, s := range attached {
		if s.Name == mcpHubServerName {
			hubEntry = s
		}
		if s.Name == "direct_srv" {
			foundDirect = true
		}
	}
	if !foundDirect || hubEntry.URL == "" {
		t.Fatalf("expected direct_srv and vandra_hub, got %+v", attached)
	}

	// Unauthenticated request to the Hub must be rejected.
	resp, err := http.Post(hubEntry.URL, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated hub status = %d, want 401", resp.StatusCode)
	}

	// Connect with the Hub's secret header file.
	sec, err := ReadMCPSecrets(hubEntry.SecretFile)
	if err != nil {
		t.Fatal(err)
	}
	cl, err := mcpclient.Connect(f.ctx, mcpclient.ServerConfig{
		Name:      hubEntry.Name,
		Transport: hubEntry.Transport,
		URL:       hubEntry.URL,
		Headers:   sec.Headers,
	})
	if err != nil {
		t.Fatalf("connect hub: %v", err)
	}
	defer func() { _ = cl.Close() }()

	tools, _, err := cl.ListTools(f.ctx)
	if err != nil {
		t.Fatalf("hub tools/list: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "docs__allow" {
		t.Fatalf("hub tools = %+v, want only docs__allow (blocked filtered)", tools)
	}
	got, err := cl.CallTool(f.ctx, "docs__allow", json.RawMessage(`{}`))
	if err != nil || got != "ran:allow" {
		t.Fatalf("hub call allow = %q, %v", got, err)
	}
	if _, err := cl.CallTool(f.ctx, "docs__blocked", json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected disabled tool call to fail")
	}

	// Add 12-tool server and enable on-demand mode -> folds to find_tools + call_tool.
	f.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        uri.NewID().String(),
		Name:      "big",
		Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP,
		Url:       bigSrv.URL,
		Enabled:   true,
	})
	onDemandOn := true
	f.must("mcpSettings.save", &apppb.SaveMcpSettings{
		Settings: &apppb.McpSettings{
			HubEnabled:       true,
			HubToolsOnDemand: &onDemandOn,
		},
	})
	tools, _, err = cl.ListTools(f.ctx)
	if err != nil {
		t.Fatalf("hub on-demand tools/list: %v", err)
	}
	if len(tools) != 2 || tools[0].Name != "find_tools" || tools[1].Name != "call_tool" {
		t.Fatalf("on-demand hub tools = %+v, want [find_tools call_tool]", tools)
	}
	found, err := cl.CallTool(f.ctx, "find_tools", json.RawMessage(`{"query":"tool_05"}`))
	if err != nil || !strings.Contains(found, "tool_05") {
		t.Fatalf("find_tools = %q, %v", found, err)
	}
	called, err := cl.CallTool(f.ctx, "call_tool", json.RawMessage(`{"name":"big__tool_05","arguments":{}}`))
	if err != nil || called != "ran:tool_05" {
		t.Fatalf("call_tool = %q, %v", called, err)
	}

	// Disabling the Hub must reject existing entries without restarting backends.
	f.must("mcpSettings.save", &apppb.SaveMcpSettings{
		Settings: &apppb.McpSettings{
			HubEnabled: false,
		},
	})
	if _, _, err := cl.ListTools(f.ctx); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("ListTools after disabling hub = %v, want disabled error", err)
	}
	if _, err := cl.CallTool(f.ctx, "docs__allow", json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("CallTool after disabling hub = %v, want disabled error", err)
	}
	f.app.mcpHub.mu.Lock()
	restarted := len(f.app.mcpHub.backends)
	f.app.mcpHub.mu.Unlock()
	if restarted != 0 {
		t.Fatalf("backends restarted while hub disabled: %d", restarted)
	}
}

func TestMCPHubScopeBoundCredentialsAcrossProjects(t *testing.T) {
	f := newFixture(t)
	newUpstream := func(toolName string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if len(req.ID) == 0 {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch req.Method {
			case "initialize":
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{}}}`, req.ID)
			case "tools/list":
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":%q,"description":"tool","inputSchema":{"type":"object"}}]}}`, req.ID, toolName)
			case "tools/call":
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"ran:%s"}]}}`, req.ID, toolName)
			}
		}))
	}

	srvA := newUpstream("alpha")
	defer srvA.Close()
	srvB := newUpstream("beta")
	defer srvB.Close()

	projA := t.TempDir()
	projB := t.TempDir()

	idA := uri.NewID().String()
	idB := uri.NewID().String()
	f.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        idA,
		Name:      "srv_a",
		Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP,
		Url:       srvA.URL,
		Enabled:   true,
	})
	f.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:        idB,
		Name:      "srv_b",
		Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP,
		Url:       srvB.URL,
		Enabled:   true,
	})
	// Project A disables srv_b; Project B disables srv_a.
	f.must("project.setMcpOverrides", &apppb.SetProjectMcpOverrides{
		Path: projA,
		Overrides: &apppb.ProjectMcpOverrides{
			DisableServers: []string{idB},
		},
	})
	f.must("project.setMcpOverrides", &apppb.SetProjectMcpOverrides{
		Path: projB,
		Overrides: &apppb.ProjectMcpOverrides{
			DisableServers: []string{idA},
		},
	})
	onDemandOff := false
	f.must("mcpSettings.save", &apppb.SaveMcpSettings{
		Settings: &apppb.McpSettings{
			HubEnabled:       true,
			HubToolsOnDemand: &onDemandOff,
		},
	})

	var entryA, entryB MCPServer
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		entryA = f.app.sessionMCPServers(tx, "claude", projA)[0]
		entryB = f.app.sessionMCPServers(tx, "claude", projB)[0]
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	secA, err := ReadMCPSecrets(entryA.SecretFile)
	if err != nil {
		t.Fatal(err)
	}
	secB, err := ReadMCPSecrets(entryB.SecretFile)
	if err != nil {
		t.Fatal(err)
	}
	if secA.Headers["Authorization"] == secB.Headers["Authorization"] {
		t.Fatal("different project scopes received the same Hub credential")
	}

	// Project A's entry sees only srv_a__alpha.
	clA, err := mcpclient.Connect(f.ctx, mcpclient.ServerConfig{
		Name:      entryA.Name,
		Transport: entryA.Transport,
		URL:       entryA.URL,
		Headers:   secA.Headers,
	})
	if err != nil {
		t.Fatalf("connect A: %v", err)
	}
	defer func() { _ = clA.Close() }()
	toolsA, _, err := clA.ListTools(f.ctx)
	if err != nil || len(toolsA) != 1 || toolsA[0].Name != "srv_a__alpha" {
		t.Fatalf("project A tools = %+v, err=%v", toolsA, err)
	}

	// Replaying Project A's credential against Project B's URL must be rejected (403).
	req, err := http.NewRequestWithContext(f.ctx, http.MethodPost, entryB.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", secA.Headers["Authorization"])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-project replay status = %d, want 403", resp.StatusCode)
	}
}

func TestMCPHubReapSkipsActiveBackendUntilCallFinishes(t *testing.T) {
	f := newFixture(t)
	callStarted := make(chan struct{})
	releaseCall := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{}}}`, req.ID)
		case "tools/list":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"slow","description":"slow","inputSchema":{"type":"object"}}]}}`, req.ID)
		case "tools/call":
			close(callStarted)
			<-releaseCall
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"done"}]}}`, req.ID)
		}
	}))
	defer srv.Close()

	srvID := uri.NewID().String()
	f.must("mcpServer.save", &apppb.SaveMcpServer{
		Id:             srvID,
		Name:           "slowsrv",
		Transport:      apppb.McpTransport_MCP_TRANSPORT_HTTP,
		Url:            srv.URL,
		Enabled:        true,
		IdleTimeoutSec: 1,
	})
	onDemandOff := false
	f.must("mcpSettings.save", &apppb.SaveMcpSettings{
		Settings: &apppb.McpSettings{
			HubEnabled:       true,
			HubToolsOnDemand: &onDemandOff,
		},
	})

	var entry MCPServer
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		entry = f.app.sessionMCPServers(tx, "claude", "")[0]
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sec, err := ReadMCPSecrets(entry.SecretFile)
	if err != nil {
		t.Fatal(err)
	}
	cl, err := mcpclient.Connect(f.ctx, mcpclient.ServerConfig{
		Name:      entry.Name,
		Transport: entry.Transport,
		URL:       entry.URL,
		Headers:   sec.Headers,
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = cl.Close() }()

	resCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		out, err := cl.CallTool(f.ctx, "slowsrv__slow", json.RawMessage(`{}`))
		resCh <- out
		errCh <- err
	}()
	<-callStarted

	// Age lastUsed well past idleTimeout while the call is active, then reap.
	f.app.mcpHub.mu.Lock()
	b := f.app.mcpHub.backends[srvID]
	f.app.mcpHub.mu.Unlock()
	b.mu.Lock()
	b.idleTimeout = 10 * time.Millisecond
	b.lastUsed = time.Now().Add(-time.Minute)
	b.mu.Unlock()

	f.app.mcpHub.reapIdle()
	b.mu.Lock()
	stillConnected := b.client != nil && b.active == 1
	b.mu.Unlock()
	if !stillConnected {
		t.Fatal("reapIdle closed an active backend while a call was in flight")
	}

	close(releaseCall)
	if err := <-errCh; err != nil {
		t.Fatalf("slow call failed: %v", err)
	}
	if got := <-resCh; got != "done" {
		t.Fatalf("slow call output = %q, want done", got)
	}

	// Immediately after finishing, active is 0 and lastUsed was refreshed -> not reaped yet.
	b.mu.Lock()
	b.idleTimeout = 50 * time.Millisecond
	b.mu.Unlock()
	f.app.mcpHub.reapIdle()
	b.mu.Lock()
	keptFresh := b.client != nil && b.active == 0
	b.mu.Unlock()
	if !keptFresh {
		t.Fatal("backend reaped before idle interval elapsed after call completion")
	}

	// Once idle beyond idleTimeout, reapIdle closes it.
	b.mu.Lock()
	b.lastUsed = time.Now().Add(-time.Second)
	b.mu.Unlock()
	f.app.mcpHub.reapIdle()
	b.mu.Lock()
	reaped := b.client == nil
	b.mu.Unlock()
	if !reaped {
		t.Fatal("expected idle backend to be reaped after call finished")
	}
}

func TestHelperMCPHubStdioExitOnce(t *testing.T) {
	if os.Getenv("VANDRA_MCP_HUB_HELPER") != "1" {
		return
	}
	mode := os.Getenv("VANDRA_MCP_HUB_MODE")
	runFile := os.Getenv("VANDRA_MCP_HUB_RUNS")
	callFile := os.Getenv("VANDRA_MCP_HUB_CALLS")

	run := 1
	if b, err := os.ReadFile(runFile); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			run = n + 1
		}
	}
	_ = os.WriteFile(runFile, []byte(strconv.Itoa(run)), 0o600)

	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil || len(req.ID) == 0 {
			continue
		}
		switch req.Method {
		case "initialize":
			_, _ = fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{}}}`+"\n", req.ID)
		case "tools/list":
			_, _ = fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"ping","description":"ping","inputSchema":{"type":"object"}}]}}`+"\n", req.ID)
			if run == 1 && mode == "exit-after-list" {
				return
			}
		case "tools/call":
			f, err := os.OpenFile(callFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err == nil {
				_, _ = f.WriteString(fmt.Sprintf("run=%d\n", run))
				_ = f.Close()
			}
			if run == 1 && mode == "crash-on-call" {
				return
			}
			_, _ = fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"ok-run-%d"}]}}`+"\n", req.ID, run)
		}
	}
}

func TestMCPHubReconnectsAfterStdioProcessExits(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	setup := func(t *testing.T, mode string) (*fixture, string, *mcpclient.Client, string, string) {
		t.Helper()
		secrets := filepath.Join(t.TempDir(), "secrets")
		f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Secrets = secrets })
		dir := t.TempDir()
		runFile := filepath.Join(dir, "runs")
		callFile := filepath.Join(dir, "calls")
		srvID := uri.NewID().String()
		f.must("mcpServer.save", &apppb.SaveMcpServer{
			Id:        srvID,
			Name:      "flaky",
			Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO,
			Command:   exe,
			Args:      []string{"-test.run=^TestHelperMCPHubStdioExitOnce$"},
			Env: map[string]string{
				"VANDRA_MCP_HUB_HELPER": "1",
				"VANDRA_MCP_HUB_MODE":   mode,
				"VANDRA_MCP_HUB_RUNS":   runFile,
				"VANDRA_MCP_HUB_CALLS":  callFile,
			},
			Enabled:   true,
			KeepAlive: true,
		})
		onDemandOff := false
		f.must("mcpSettings.save", &apppb.SaveMcpSettings{
			Settings: &apppb.McpSettings{
				HubEnabled:       true,
				HubToolsOnDemand: &onDemandOff,
			},
		})
		var entry MCPServer
		if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
			entry = f.app.sessionMCPServers(tx, "claude", "")[0]
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		sec, err := ReadMCPSecrets(entry.SecretFile)
		if err != nil {
			t.Fatal(err)
		}
		cl, err := mcpclient.Connect(f.ctx, mcpclient.ServerConfig{
			Name:      entry.Name,
			Transport: entry.Transport,
			URL:       entry.URL,
			Headers:   sec.Headers,
		})
		if err != nil {
			t.Fatalf("connect hub: %v", err)
		}
		t.Cleanup(func() { _ = cl.Close() })
		return f, srvID, cl, runFile, callFile
	}

	t.Run("exits after tools/list with keep-alive", func(t *testing.T) {
		f, srvID, cl, _, _ := setup(t, "exit-after-list")
		tools, _, err := cl.ListTools(f.ctx)
		if err != nil || len(tools) != 1 || tools[0].Name != "flaky__ping" {
			t.Fatalf("initial ListTools = %v, %v", tools, err)
		}
		// Wait for the run-1 stdio helper to exit while cached under keep-alive.
		f.eventually("run-1 stdio client closes", func() bool {
			f.app.mcpHub.mu.Lock()
			b := f.app.mcpHub.backends[srvID]
			f.app.mcpHub.mu.Unlock()
			if b == nil {
				return false
			}
			b.mu.Lock()
			dead := b.client != nil && b.client.Closed()
			b.mu.Unlock()
			return dead
		})
		// Next call must reconnect transparently instead of reusing the dead client.
		out, err := cl.CallTool(f.ctx, "flaky__ping", json.RawMessage(`{}`))
		if err != nil || out != "ok-run-2" {
			t.Fatalf("CallTool after exit = %q, %v; want ok-run-2", out, err)
		}
	})

	t.Run("crashes mid-call without replaying in-flight call", func(t *testing.T) {
		f, _, cl, _, callFile := setup(t, "crash-on-call")
		if tools, _, err := cl.ListTools(f.ctx); err != nil || len(tools) != 1 {
			t.Fatalf("initial ListTools = %v, %v", tools, err)
		}
		// First call crashes after dispatch: must fail without replaying.
		if out, err := cl.CallTool(f.ctx, "flaky__ping", json.RawMessage(`{}`)); err == nil {
			t.Fatalf("expected error on mid-call crash, got %q", out)
		}
		callsRaw, err := os.ReadFile(callFile)
		if err != nil {
			t.Fatalf("read call log: %v", err)
		}
		if got := strings.TrimSpace(string(callsRaw)); got != "run=1" {
			t.Fatalf("in-flight tool call was replayed: call log = %q, want %q", got, "run=1")
		}
		// Subsequent call reconnects to run 2 and succeeds.
		out, err := cl.CallTool(f.ctx, "flaky__ping", json.RawMessage(`{}`))
		if err != nil || out != "ok-run-2" {
			t.Fatalf("CallTool after reconnect = %q, %v; want ok-run-2", out, err)
		}
	})
}
