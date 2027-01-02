package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestAPINodeList(t *testing.T) {
	one, two, oneNodes, _ := newNodeFixtures(t)
	netTok, netMsg := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	nodeTok, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Node{Node: &apppb.TokenNode{}},
	})
	dir := realDir(t.TempDir())
	projTok, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: dir}},
	})
	sessTok, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Session{Session: sidA},
	})

	// Network-scoped token sees both Nodes with minimal safe fields.
	code, out := one.api(loopback, netTok, "node.list", "{}")
	if code != http.StatusOK {
		t.Fatalf("node.list: %d %v", code, out)
	}
	nodes, _ := out["nodes"].([]any)
	if len(nodes) != 2 {
		t.Fatalf("node.list returned %d nodes, want 2: %v", len(nodes), out)
	}
	byName := map[string]map[string]any{}
	for _, raw := range nodes {
		item := raw.(map[string]any)
		for k := range item {
			if !slices.Contains([]string{"id", "name", "uri", "self", "online"}, k) {
				t.Fatalf("node.list leaked unexpected field %q: %v", k, item)
			}
		}
		byName[item["name"].(string)] = item
	}
	_, oneID := one.app.self()
	_, twoID := two.app.self()
	if got := byName["one"]; got["id"] != uri.ID(oneID).String() || got["uri"] != one.app.nodeURI() || got["self"] != true || got["online"] != true {
		t.Fatalf("unexpected self node entry: %v", got)
	}
	if got := byName["two"]; got["id"] != uri.ID(twoID).String() || got["uri"] != two.app.nodeURI() || got["self"] != false || got["online"] != true {
		t.Fatalf("unexpected peer node entry: %v", got)
	}

	// Peer reachability reflects offline status explicitly.
	oneNodes.setDown(true)
	code, out = one.api(loopback, netTok, "node.list", "{}")
	oneNodes.setDown(false)
	if code != http.StatusOK {
		t.Fatalf("node.list while peer down: %d %v", code, out)
	}
	for _, raw := range out["nodes"].([]any) {
		item := raw.(map[string]any)
		if item["name"] == "two" && item["online"] != false {
			t.Fatalf("offline peer should report online=false: %v", item)
		}
	}

	// Single-node, project, and session scopes see only their Node, wherever presented.
	for _, tc := range []struct {
		name     string
		at       *fixture
		token    string
		wantSelf bool
	}{
		{"node scope at own node", one, nodeTok, true},
		{"node scope at other node", two, nodeTok, false},
		{"project scope at own node", one, projTok, true},
		{"project scope at other node", two, projTok, false},
		{"session scope at own node", one, sessTok, true},
		{"session scope at other node", two, sessTok, false},
	} {
		code, out := tc.at.api(loopback, tc.token, "node.list", "{}")
		if code != http.StatusOK {
			t.Fatalf("%s: %d %v", tc.name, code, out)
		}
		list, _ := out["nodes"].([]any)
		if len(list) != 1 {
			t.Fatalf("%s: got %d nodes, want 1: %v", tc.name, len(list), out)
		}
		item := list[0].(map[string]any)
		if item["id"] != uri.ID(oneID).String() || item["uri"] != one.app.nodeURI() || item["self"] != tc.wantSelf {
			t.Fatalf("%s: got %v", tc.name, item)
		}
	}

	// Revoking the token rejects node.list.
	one.must("token.revoke", &apppb.RevokeToken{Id: netMsg.GetId()})
	if code, _ := one.api(loopback, netTok, "node.list", "{}"); code != http.StatusUnauthorized {
		t.Fatalf("node.list after revoke = %d, want 401", code)
	}
}

func TestAPIProjectList(t *testing.T) {
	one, two, oneNodes, _ := newNodeFixtures(t)
	mkproj := func(name string) string {
		d := filepath.Join(t.TempDir(), name)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		return realDir(d)
	}
	projA := mkproj("alpha")
	projB := mkproj("beta")
	projHidden := mkproj("hidden")
	projC := mkproj("gamma")
	one.must("project.add", &apppb.AddProject{Path: projA})
	one.must("project.add", &apppb.AddProject{Path: projB})
	one.must("project.add", &apppb.AddProject{Path: projHidden})
	one.must("project.remove", &apppb.RemoveProject{Path: projHidden})
	two.must("project.add", &apppb.AddProject{Path: projC})

	sessInA := uri.NewID().String()
	one.must("session.create", &apppb.CreateSession{Id: sessInA, Cwd: projA, Agent: "gate"})

	netTok, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	nodeTok, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Node{Node: &apppb.TokenNode{}},
	})
	projTok, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: projA}},
	})
	sessTok, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Session{Session: sessInA},
	})

	projectCWDs := func(out map[string]any) map[string]map[string]any {
		res := map[string]map[string]any{}
		for _, raw := range out["projects"].([]any) {
			p := raw.(map[string]any)
			res[p["cwd"].(string)] = p
		}
		return res
	}

	// Network-scoped fan-out lists registered, non-hidden projects across both Nodes.
	code, out := one.api(loopback, netTok, "project.list", "{}")
	if code != http.StatusOK {
		t.Fatalf("project.list fan-out: %d %v", code, out)
	}
	got := projectCWDs(out)
	if len(got) != 3 {
		t.Fatalf("fan-out projects = %v, want 3", got)
	}
	if p := got[projA]; p["name"] != "alpha" || p["node"] != one.app.nodeURI() {
		t.Fatalf("unexpected projA: %v", p)
	}
	if p := got[projB]; p["name"] != "beta" || p["node"] != one.app.nodeURI() {
		t.Fatalf("unexpected projB: %v", p)
	}
	if p := got[projC]; p["name"] != "gamma" || p["node"] != two.app.nodeURI() {
		t.Fatalf("unexpected projC: %v", p)
	}
	if _, leaked := got[projHidden]; leaked {
		t.Fatalf("hidden project was listed: %v", got)
	}

	// Targeting a specific node returns only that Node's projects.
	code, out = one.api(loopback, netTok, "project.list", `{"node":"two"}`)
	if code != http.StatusOK {
		t.Fatalf("project.list node=two: %d %v", code, out)
	}
	got = projectCWDs(out)
	if len(got) != 1 || got[projC] == nil {
		t.Fatalf("project.list node=two = %v, want only projC", got)
	}

	// Fan-out reports unreachable peer Nodes without failing.
	oneNodes.setDown(true)
	code, out = one.api(loopback, netTok, "project.list", "{}")
	oneNodes.setDown(false)
	if code != http.StatusOK {
		t.Fatalf("project.list with down peer: %d %v", code, out)
	}
	if unreach, _ := out["unreachable"].([]any); len(unreach) != 1 || unreach[0] != "two" {
		t.Fatalf("unreachable = %v, want [two]", out["unreachable"])
	}
	if len(projectCWDs(out)) != 2 {
		t.Fatalf("expected 2 local projects while peer down: %v", out)
	}

	// Node-scoped token lists only its own Node even when presented at two, and cannot target two.
	code, out = two.api(loopback, nodeTok, "project.list", "{}")
	if code != http.StatusOK {
		t.Fatalf("node token project.list at two: %d %v", code, out)
	}
	got = projectCWDs(out)
	if len(got) != 2 || got[projA] == nil || got[projB] == nil {
		t.Fatalf("node token projects = %v, want projA & projB", got)
	}
	if code, out := two.api(loopback, nodeTok, "project.list", `{"node":"two"}`); code != http.StatusForbidden {
		t.Fatalf("node token targeting other node: %d %v, want 403", code, out)
	}

	// Project-scoped token sees only its project, and cannot target another Node.
	for _, at := range []*fixture{one, two} {
		code, out := at.api(loopback, projTok, "project.list", "{}")
		if code != http.StatusOK {
			t.Fatalf("project token project.list: %d %v", code, out)
		}
		got := projectCWDs(out)
		if len(got) != 1 || got[projA] == nil {
			t.Fatalf("project token projects = %v, want only projA", got)
		}
	}
	if code, out := one.api(loopback, projTok, "project.list", `{"node":"one"}`); code != http.StatusOK || len(projectCWDs(out)) != 1 {
		t.Fatalf("project token targeting own node: %d %v", code, out)
	}
	if code, out := one.api(loopback, projTok, "project.list", `{"node":"two"}`); code != http.StatusForbidden {
		t.Fatalf("project token targeting other node: %d %v, want 403", code, out)
	}

	// Session-scoped token sees only the project containing its session.
	code, out = one.api(loopback, sessTok, "project.list", "{}")
	if code != http.StatusOK {
		t.Fatalf("session token project.list: %d %v", code, out)
	}
	got = projectCWDs(out)
	if len(got) != 1 || got[projA] == nil {
		t.Fatalf("session token projects = %v, want only projA", got)
	}
}

func TestAPIGitBranchAndChanges(t *testing.T) {
	was := fixtureLife
	fixtureLife = 30 * time.Second
	t.Cleanup(func() { fixtureLife = was })

	repoA := realDir(changesRepo(t))
	repoB := realDir(worktreeRepo(t))
	repoC := realDir(changesRepo(t))

	// Symlink inside repoA pointing outside to repoB must not bypass project scope.
	escapeLink := filepath.Join(repoA, "escape")
	if err := os.Symlink(repoB, escapeLink); err != nil {
		t.Fatal(err)
	}

	one, two, _, _ := newNodeFixtures(t)

	sessA := uri.NewID().String()
	sessB := uri.NewID().String()
	sessC := uri.NewID().String()
	one.must("session.create", &apppb.CreateSession{Id: sessA, Cwd: repoA, Agent: "gate"})
	one.must("session.create", &apppb.CreateSession{Id: sessB, Cwd: repoB, Agent: "gate"})
	two.must("session.create", &apppb.CreateSession{Id: sessC, Cwd: repoC, Agent: "gate"})

	netRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	nodeRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Node{Node: &apppb.TokenNode{}},
	})
	projRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: repoA}},
	})
	sessRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Session{Session: sessA},
	})

	sessAURI := one.app.sessionURI(sessA)
	sessBURI := one.app.sessionURI(sessB)
	sessCURI := two.app.sessionURI(sessC)

	// git.changes: working paths (local and remote routing) and scope rejections.
	for _, tc := range []struct {
		label, token, body string
		want               int
		wantBranch         string
	}{
		{"network reads local session changes", netRead, fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED"}`, sessAURI), 200, "feature"},
		{"network reads remote session changes", netRead, fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED"}`, sessCURI), 200, "feature"},
		{"node token reads own node session", nodeRead, fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED"}`, sessAURI), 200, "feature"},
		{"node token rejected on other node session", nodeRead, fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED"}`, sessCURI), 403, ""},
		{"project token reads in-project session", projRead, fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED"}`, sessAURI), 200, "feature"},
		{"project token rejected on other project session", projRead, fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED"}`, sessBURI), 403, ""},
		{"project token rejected on other node session", projRead, fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED"}`, sessCURI), 403, ""},
		{"session token reads own session", sessRead, fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED"}`, sessAURI), 200, "feature"},
		{"session token rejected on other session", sessRead, fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED"}`, sessBURI), 403, ""},
	} {
		code, out := one.api(loopback, tc.token, "git.changes", tc.body)
		if code != tc.want {
			t.Errorf("git.changes %s: %d %v, want %d", tc.label, code, out, tc.want)
			continue
		}
		if tc.want == 200 && (out["repository"] != true || out["branch"] != tc.wantBranch) {
			t.Errorf("git.changes %s: unexpected response %v", tc.label, out)
		}
	}

	// git.branch: working paths (local, remote routing) and scope rejections.
	for _, tc := range []struct {
		label      string
		at         *fixture
		token      string
		body       string
		want       int
		wantBranch string
	}{
		{"network reads local branch", one, netRead, fmt.Sprintf(`{"path":%q}`, repoA), 200, "feature"},
		{"network routes to remote node", one, netRead, fmt.Sprintf(`{"node":"two","path":%q}`, repoC), 200, "feature"},
		{"node token routes to its node from peer", two, nodeRead, fmt.Sprintf(`{"path":%q}`, repoA), 200, "feature"},
		{"node token rejected on other node", one, nodeRead, fmt.Sprintf(`{"node":"two","path":%q}`, repoC), 403, ""},
		{"project token reads own repo", one, projRead, fmt.Sprintf(`{"path":%q}`, repoA), 200, "feature"},
		{"project token rejected on other repo", one, projRead, fmt.Sprintf(`{"path":%q}`, repoB), 403, ""},
		{"project token rejected on symlink escape", one, projRead, fmt.Sprintf(`{"path":%q}`, escapeLink), 403, ""},
		{"project token rejected on other node", one, projRead, fmt.Sprintf(`{"node":"two","path":%q}`, repoC), 403, ""},
		{"project token rejects relative path", one, projRead, `{"path":"relative/dir"}`, 400, ""},
		{"session token reads own cwd", one, sessRead, fmt.Sprintf(`{"path":%q}`, repoA), 200, "feature"},
		{"session token rejected on other repo", one, sessRead, fmt.Sprintf(`{"path":%q}`, repoB), 403, ""},
	} {
		code, out := tc.at.api(loopback, tc.token, "git.branch", tc.body)
		if code != tc.want {
			t.Errorf("git.branch %s: %d %v, want %d", tc.label, code, out, tc.want)
			continue
		}
		if tc.want == 200 && out["name"] != tc.wantBranch {
			t.Errorf("git.branch %s: name = %v, want %q", tc.label, out["name"], tc.wantBranch)
		}
	}
}

func TestAPIWorktreeListAndAdd(t *testing.T) {
	was := fixtureLife
	fixtureLife = 30 * time.Second
	t.Cleanup(func() { fixtureLife = was })

	repoA := realDir(worktreeRepo(t))
	repoB := realDir(worktreeRepo(t))
	repoC := realDir(worktreeRepo(t))

	escapeLink := filepath.Join(repoA, "escape")
	if err := os.Symlink(repoB, escapeLink); err != nil {
		t.Fatal(err)
	}

	one, two, _, _ := newNodeFixtures(t)
	one.app.Worktrees = filepath.Join(realTempDir(t), "wt-one")
	two.app.Worktrees = filepath.Join(realTempDir(t), "wt-two")

	sessA := uri.NewID().String()
	one.must("session.create", &apppb.CreateSession{Id: sessA, Cwd: repoA, Agent: "gate"})

	netRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	netMsg, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, networkScope())
	netCtrl, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope())
	nodeCtrl, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Node{Node: &apppb.TokenNode{}},
	})
	projRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: repoA}},
	})
	projCtrl, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: repoA}},
	})
	sessCtrl, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Session{Session: sessA},
	})

	// Level enforcement: READ and MESSAGE cannot call worktree.add, READ can call worktree.list.
	if code, out := one.api(loopback, netRead, "worktree.list", fmt.Sprintf(`{"path":%q}`, repoA)); code != 200 || out["main"] != "main" {
		t.Fatalf("network READ worktree.list: %d %v", code, out)
	}
	if code, out := one.api(loopback, netRead, "worktree.list", fmt.Sprintf(`{"node":"two","path":%q}`, repoC)); code != 200 || out["main"] != "main" {
		t.Fatalf("network READ remote worktree.list: %d %v", code, out)
	}
	for _, tc := range []struct {
		label, token string
	}{
		{"network READ", netRead},
		{"network MESSAGE", netMsg},
		{"project READ", projRead},
	} {
		if code, out := one.api(loopback, tc.token, "worktree.add", fmt.Sprintf(`{"path":%q,"branch":"blocked"}`, repoA)); code != http.StatusForbidden {
			t.Errorf("%s worktree.add = %d %v, want 403", tc.label, code, out)
		}
	}

	// Project CONTROL token adds a worktree in its repo, and can inspect the linked worktree.
	code, out := one.api(loopback, projCtrl, "worktree.add", fmt.Sprintf(`{"path":%q,"branch":"proj-wt"}`, repoA))
	if code != http.StatusOK || out["branch"] != "proj-wt" {
		t.Fatalf("project CONTROL worktree.add: %d %v", code, out)
	}
	wtPath, _ := out["path"].(string)
	if !strings.HasPrefix(wtPath, one.app.Worktrees) {
		t.Fatalf("worktree path %q not under %q", wtPath, one.app.Worktrees)
	}
	if code, out := one.api(loopback, projRead, "git.branch", fmt.Sprintf(`{"path":%q}`, wtPath)); code != http.StatusOK || out["name"] != "proj-wt" {
		t.Fatalf("project READ git.branch on linked worktree: %d %v", code, out)
	}
	if code, out := one.api(loopback, projRead, "worktree.list", fmt.Sprintf(`{"path":%q}`, wtPath)); code != http.StatusOK {
		t.Fatalf("project READ worktree.list on linked worktree: %d %v", code, out)
	}

	// A forged .git file outside repoA pointing into repoA's worktrees dir must be rejected.
	forged := realDir(t.TempDir())
	forgedGitDir := filepath.Join(repoA, ".git", "worktrees", filepath.Base(wtPath))
	if err := os.WriteFile(filepath.Join(forged, ".git"), []byte("gitdir: "+forgedGitDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := one.api(loopback, projRead, "worktree.list", fmt.Sprintf(`{"path":%q}`, forged)); code != http.StatusForbidden {
		t.Fatalf("forged worktree bypass: %d %v, want 403", code, out)
	}
	if code, out := one.api(loopback, projCtrl, "worktree.add", fmt.Sprintf(`{"path":%q,"branch":"forged-wt"}`, forged)); code != http.StatusForbidden {
		t.Fatalf("forged worktree add bypass: %d %v, want 403", code, out)
	}

	// Network CONTROL token routes worktree.add to remote node two.
	if code, out := one.api(loopback, netCtrl, "worktree.add", fmt.Sprintf(`{"node":"two","path":%q,"branch":"remote-wt"}`, repoC)); code != http.StatusOK || out["branch"] != "remote-wt" {
		t.Fatalf("network CONTROL remote worktree.add: %d %v", code, out)
	}

	// Node CONTROL token works on its Node (even via peer), rejected on other Node.
	if code, out := two.api(loopback, nodeCtrl, "worktree.add", fmt.Sprintf(`{"path":%q,"branch":"node-wt"}`, repoA)); code != http.StatusOK || out["branch"] != "node-wt" {
		t.Fatalf("node CONTROL worktree.add via peer: %d %v", code, out)
	}
	for _, tc := range []struct {
		label, token, method, body string
	}{
		{"node token worktree.list other node", nodeCtrl, "worktree.list", fmt.Sprintf(`{"node":"two","path":%q}`, repoC)},
		{"node token worktree.add other node", nodeCtrl, "worktree.add", fmt.Sprintf(`{"node":"two","path":%q,"branch":"denied"}`, repoC)},
		{"project token worktree.list other repo", projCtrl, "worktree.list", fmt.Sprintf(`{"path":%q}`, repoB)},
		{"project token worktree.add other repo", projCtrl, "worktree.add", fmt.Sprintf(`{"path":%q,"branch":"denied"}`, repoB)},
		{"project token worktree.list symlink escape", projCtrl, "worktree.list", fmt.Sprintf(`{"path":%q}`, escapeLink)},
		{"project token worktree.add symlink escape", projCtrl, "worktree.add", fmt.Sprintf(`{"path":%q,"branch":"denied"}`, escapeLink)},
		{"project token worktree.add other node", projCtrl, "worktree.add", fmt.Sprintf(`{"node":"two","path":%q,"branch":"denied"}`, repoC)},
		{"session token worktree.list other repo", sessCtrl, "worktree.list", fmt.Sprintf(`{"path":%q}`, repoB)},
		{"session token worktree.add own repo", sessCtrl, "worktree.add", fmt.Sprintf(`{"path":%q,"branch":"denied"}`, repoA)},
	} {
		if code, out := one.api(loopback, tc.token, tc.method, tc.body); code != http.StatusForbidden {
			t.Errorf("%s: %d %v, want 403", tc.label, code, out)
		}
	}

	// Session token can still list worktrees in its own session directory,
	// but a session inside a linked worktree cannot list sibling worktrees
	// from the external main repository.
	if code, out := one.api(loopback, sessCtrl, "worktree.list", fmt.Sprintf(`{"path":%q}`, repoA)); code != http.StatusOK {
		t.Fatalf("session token worktree.list own repo: %d %v", code, out)
	}
	wtSess := uri.NewID().String()
	one.must("session.create", &apppb.CreateSession{Id: wtSess, Cwd: wtPath, Agent: "gate"})
	wtSessTok, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Session{Session: one.app.sessionURI(wtSess)},
	})
	if code, out := one.api(loopback, wtSessTok, "worktree.list", fmt.Sprintf(`{"path":%q}`, wtPath)); code != http.StatusForbidden {
		t.Fatalf("linked-worktree session token listed sibling worktrees: %d %v, want 403", code, out)
	}
}

func TestAPIMonorepoSubdirectoryTokenIsolation(t *testing.T) {
	was := fixtureLife
	fixtureLife = 30 * time.Second
	t.Cleanup(func() { fixtureLife = was })

	// Create a parent repository with two sibling project subdirectories.
	mono := realDir(worktreeRepo(t))
	projA := filepath.Join(mono, "apps", "projA")
	projB := filepath.Join(mono, "apps", "projB")
	for _, d := range []string{projA, projB} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(projA, "visible.txt"), []byte("a before\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projB, "sibling.txt"), []byte("b before\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mono, "root.txt"), []byte("root before\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runWorktreeGit(t, mono, "add", ".")
	runWorktreeGit(t, mono, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-m", "test: monorepo base")

	// Uncommitted edits in projA, sibling projB, and repo root.
	if err := os.WriteFile(filepath.Join(projA, "visible.txt"), []byte("a changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projA, "added.txt"), []byte("a added\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projB, "sibling.txt"), []byte("b secret change\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mono, "root.txt"), []byte("root secret change\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	one, two, _, _ := newNodeFixtures(t)
	one.app.Worktrees = filepath.Join(realTempDir(t), "wt-mono")
	sessA := uri.NewID().String()
	one.must("session.create", &apppb.CreateSession{Id: sessA, Cwd: projA, Agent: "gate"})
	sessAURI := one.app.sessionURI(sessA)

	netRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	projRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: projA}},
	})
	projCtrl, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: projA}},
	})
	sessRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Session{Session: sessA},
	})

	// Nested project and session tokens cannot list or add worktrees on the parent monorepo.
	for _, tc := range []struct {
		label, token, method, body string
	}{
		{"project READ worktree.list on monorepo subdir", projRead, "worktree.list", fmt.Sprintf(`{"path":%q}`, projA)},
		{"project CONTROL worktree.add on monorepo subdir", projCtrl, "worktree.add", fmt.Sprintf(`{"path":%q,"branch":"escape-wt"}`, projA)},
		{"session READ worktree.list on monorepo subdir", sessRead, "worktree.list", fmt.Sprintf(`{"path":%q}`, projA)},
	} {
		if code, out := one.api(loopback, tc.token, tc.method, tc.body); code != http.StatusForbidden {
			t.Errorf("%s: %d %v, want 403", tc.label, code, out)
		}
	}

	// git.changes for project and session tokens is confined to apps/projA.
	for _, tc := range []struct {
		label, token string
	}{
		{"project READ", projRead},
		{"session READ", sessRead},
	} {
		code, out := one.api(loopback, tc.token, "git.changes", fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED"}`, sessAURI))
		if code != http.StatusOK {
			t.Fatalf("%s git.changes broad: %d %v", tc.label, code, out)
		}
		if branch, _ := out["branch"].(string); branch != "" {
			t.Fatalf("%s git.changes leaked parent repository branch %q", tc.label, branch)
		}
		if base, _ := out["base"].(string); base != "" {
			t.Fatalf("%s git.changes leaked parent repository base %q", tc.label, base)
		}
		if ahead, _ := out["ahead"].(float64); ahead != 0 {
			t.Fatalf("%s git.changes leaked parent repository ahead %v", tc.label, ahead)
		}
		if behind, _ := out["behind"].(float64); behind != 0 {
			t.Fatalf("%s git.changes leaked parent repository behind %v", tc.label, behind)
		}
		diff, _ := out["diff"].(string)
		if !strings.Contains(diff, "a changed") || !strings.Contains(diff, "a added") {
			t.Fatalf("%s git.changes missing projA changes: %q", tc.label, diff)
		}
		if strings.Contains(diff, "sibling") || strings.Contains(diff, "b secret") || strings.Contains(diff, "root.txt") || strings.Contains(diff, "root secret") {
			t.Fatalf("%s git.changes leaked outside projA: %q", tc.label, diff)
		}
		files, _ := out["files"].([]any)
		if len(files) != 2 {
			t.Fatalf("%s git.changes files = %v, want 2 projA files", tc.label, files)
		}
		for _, item := range files {
			m, _ := item.(map[string]any)
			p, _ := m["path"].(string)
			if !strings.HasPrefix(p, "apps/projA/") {
				t.Fatalf("%s git.changes leaked file %q", tc.label, p)
			}
		}

		// Single-file request inside projA succeeds.
		code, out = one.api(loopback, tc.token, "git.changes", fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED","path":"apps/projA/visible.txt"}`, sessAURI))
		if code != http.StatusOK || !strings.Contains(fmt.Sprint(out["diff"]), "a changed") {
			t.Fatalf("%s git.changes single projA file: %d %v", tc.label, code, out)
		}

		// Single-file requests outside projA are rejected.
		for _, forbiddenPath := range []string{"apps/projB/sibling.txt", "root.txt", ":(top)root.txt"} {
			code, out = one.api(loopback, tc.token, "git.changes", fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED","path":%q}`, sessAURI, forbiddenPath))
			if code != http.StatusForbidden {
				t.Errorf("%s git.changes %q: %d %v, want 403", tc.label, forbiddenPath, code, out)
			}
		}
	}

	// Network token still sees full monorepo changes.
	code, out := one.api(loopback, netRead, "git.changes", fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED"}`, sessAURI))
	if code != http.StatusOK || !strings.Contains(fmt.Sprint(out["diff"]), "b secret change") || !strings.Contains(fmt.Sprint(out["diff"]), "root secret change") {
		t.Fatalf("network READ git.changes should see whole repo: %d %v", code, out)
	}

	// Symlink escape inside projA pointing outside projA is rejected for project and session tokens.
	if err := os.Symlink(filepath.Join(projB, "sibling.txt"), filepath.Join(projA, "escape.txt")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		label, token string
	}{
		{"project READ", projRead},
		{"session READ", sessRead},
	} {
		if code, out := one.api(loopback, tc.token, "git.changes", fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED","path":"apps/projA/escape.txt"}`, sessAURI)); code != http.StatusForbidden {
			t.Errorf("%s symlink single-file escape: %d %v, want 403", tc.label, code, out)
		}
		if code, out := one.api(loopback, tc.token, "git.changes", fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED"}`, sessAURI)); code != http.StatusForbidden {
			t.Errorf("%s symlink broad escape: %d %v, want 403", tc.label, code, out)
		}
	}
}

func TestAPIGitChangesLiteralPathspecBracketedRoute(t *testing.T) {
	was := fixtureLife
	fixtureLife = 30 * time.Second
	t.Cleanup(func() { fixtureLife = was })

	mono := realDir(worktreeRepo(t))
	bracketDir := filepath.Join(mono, "apps", "[id]")
	siblingDir := filepath.Join(mono, "apps", "i")
	for _, d := range []string{bracketDir, siblingDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bracketDir, "page.ts"), []byte("export const id = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(siblingDir, "page.ts"), []byte("export const i = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runWorktreeGit(t, mono, "add", ".")
	runWorktreeGit(t, mono, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-m", "test: bracketed route base")

	if err := os.WriteFile(filepath.Join(bracketDir, "page.ts"), []byte("export const id = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(siblingDir, "page.ts"), []byte("export const i = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	one, two, _, _ := newNodeFixtures(t)
	sessID := uri.NewID().String()
	one.must("session.create", &apppb.CreateSession{Id: sessID, Cwd: bracketDir, Agent: "gate"})
	sessURI := one.app.sessionURI(sessID)

	netRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	projRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: bracketDir}},
	})
	sessRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Session{Session: sessID},
	})

	checkOnlyBracket := func(label, token, body string) {
		t.Helper()
		code, out := one.api(loopback, token, "git.changes", body)
		if code != http.StatusOK {
			t.Fatalf("%s: %d %v, want 200", label, code, out)
		}
		files, _ := out["files"].([]any)
		if len(files) != 1 {
			t.Fatalf("%s: files = %v, want 1 file", label, files)
		}
		m, _ := files[0].(map[string]any)
		if m["path"] != "apps/[id]/page.ts" {
			t.Fatalf("%s: file path = %v, want apps/[id]/page.ts", label, m["path"])
		}
		diff, _ := out["diff"].(string)
		if !strings.Contains(diff, "export const id = 2") || strings.Contains(diff, "export const i = 2") {
			t.Fatalf("%s: unexpected diff %q", label, diff)
		}
	}

	singleBody := fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED","path":"apps/[id]/page.ts"}`, sessURI)
	broadBody := fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED"}`, sessURI)
	checkOnlyBracket("project READ single bracketed file", projRead, singleBody)
	checkOnlyBracket("session READ single bracketed file", sessRead, singleBody)
	checkOnlyBracket("project READ broad bracketed dir", projRead, broadBody)
	checkOnlyBracket("session READ broad bracketed dir", sessRead, broadBody)
	checkOnlyBracket("network READ single bracketed file", netRead, singleBody)
}

func TestAPIGitChangesScopedProbeErrorsAndNonRepo(t *testing.T) {
	was := fixtureLife
	fixtureLife = 30 * time.Second
	t.Cleanup(func() { fixtureLife = was })

	mono := realDir(worktreeRepo(t))
	projA := filepath.Join(mono, "apps", "projA")
	projB := filepath.Join(mono, "apps", "projB")
	for _, d := range []string{projA, projB} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(projA, "a.txt"), []byte("a0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projB, "b.txt"), []byte("b0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runWorktreeGit(t, mono, "add", ".")
	runWorktreeGit(t, mono, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-m", "test: probe base")
	if err := os.WriteFile(filepath.Join(projA, "a.txt"), []byte("a1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projB, "b.txt"), []byte("b1 secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	nonRepo := realTempDir(t)
	missingDir := filepath.Join(realTempDir(t), "gone")
	if err := os.MkdirAll(missingDir, 0o700); err != nil {
		t.Fatal(err)
	}

	one, two, _, _ := newNodeFixtures(t)
	sessRepo := uri.NewID().String()
	sessNonRepo := uri.NewID().String()
	sessMissing := uri.NewID().String()
	one.must("session.create", &apppb.CreateSession{Id: sessRepo, Cwd: projA, Agent: "gate"})
	one.must("session.create", &apppb.CreateSession{Id: sessNonRepo, Cwd: nonRepo, Agent: "gate"})
	one.must("session.create", &apppb.CreateSession{Id: sessMissing, Cwd: missingDir, Agent: "gate"})
	if err := os.RemoveAll(missingDir); err != nil {
		t.Fatal(err)
	}

	projARead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: projA}},
	})
	nonRepoRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: nonRepo}},
	})
	missingRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: missingDir}},
	})

	// Missing directory and non-repository return an empty Changes directly.
	for _, tc := range []struct {
		label, token, session string
	}{
		{"non-repository", nonRepoRead, one.app.sessionURI(sessNonRepo)},
		{"missing directory", missingRead, one.app.sessionURI(sessMissing)},
	} {
		code, out := one.api(loopback, tc.token, "git.changes", fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED"}`, tc.session))
		if code != http.StatusOK {
			t.Fatalf("%s: %d %v, want 200", tc.label, code, out)
		}
		if repo, _ := out["repository"].(bool); repo {
			t.Fatalf("%s: expected repository=false, got %v", tc.label, out)
		}
		if files, _ := out["files"].([]any); len(files) != 0 {
			t.Fatalf("%s: expected no files, got %v", tc.label, files)
		}
	}

	// A transient probe failure must propagate and never fall through to an unscoped read.
	origProbe := probeGitRepository
	var failedOnce atomic.Bool
	probeGitRepository = func(ctx context.Context, dir string) (bool, error) {
		if !failedOnce.Swap(true) {
			return false, errors.New("transient git probe error")
		}
		return origProbe(ctx, dir)
	}
	t.Cleanup(func() { probeGitRepository = origProbe })

	body := fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED"}`, one.app.sessionURI(sessRepo))
	code, out := one.api(loopback, projARead, "git.changes", body)
	if code == http.StatusOK {
		t.Fatalf("transient probe failure must not succeed unscoped: %d %v", code, out)
	}

	// Once the probe succeeds again, the scoped read remains confined to projA.
	code, out = one.api(loopback, projARead, "git.changes", body)
	if code != http.StatusOK {
		t.Fatalf("recovered scoped read: %d %v, want 200", code, out)
	}
	diff, _ := out["diff"].(string)
	if !strings.Contains(diff, "a1") || strings.Contains(diff, "b1 secret") {
		t.Fatalf("recovered scoped read leaked or missed diff: %q", diff)
	}
}

func TestAPIGitChangesLargeTokenDiffTruncatesPartial(t *testing.T) {
	was := fixtureLife
	fixtureLife = 30 * time.Second
	t.Cleanup(func() { fixtureLife = was })

	mono := realDir(worktreeRepo(t))
	projA := filepath.Join(mono, "apps", "projA")
	if err := os.MkdirAll(projA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projA, "big.txt"), []byte("start\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runWorktreeGit(t, mono, "add", ".")
	runWorktreeGit(t, mono, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-m", "test: large diff base")

	// Write a 600 KiB single-file change (fits git's 1 MiB cap, exceeds 512 KiB MaxQueryResult).
	var big strings.Builder
	line := strings.Repeat("a", 99) + "\n"
	for big.Len() < 620*1024 {
		big.WriteString(line)
	}
	if err := os.WriteFile(filepath.Join(projA, "big.txt"), []byte(big.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	one, two, _, _ := newNodeFixtures(t)
	sessID := uri.NewID().String()
	one.must("session.create", &apppb.CreateSession{Id: sessID, Cwd: projA, Agent: "gate"})
	sessURI := one.app.sessionURI(sessID)

	netRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	projRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: projA}},
	})

	body := fmt.Sprintf(`{"sessionId":%q,"scope":"CHANGE_SCOPE_UNCOMMITTED","path":"apps/projA/big.txt"}`, sessURI)
	for _, tc := range []struct {
		label string
		node  *fixture
		token string
	}{
		{"local network token", one, netRead},
		{"forwarded network token", two, netRead},
		{"local project token", one, projRead},
		{"forwarded project token", two, projRead},
	} {
		code, out := tc.node.api(loopback, tc.token, "git.changes", body)
		if code != http.StatusOK {
			t.Fatalf("%s: %d %v, want 200", tc.label, code, out)
		}
		if partial, _ := out["partial"].(bool); !partial {
			t.Fatalf("%s: expected partial=true, got %v", tc.label, out["partial"])
		}
		files, _ := out["files"].([]any)
		if len(files) != 1 {
			t.Fatalf("%s: files = %v, want 1 file preserved", tc.label, files)
		}
		m, _ := files[0].(map[string]any)
		if m["path"] != "apps/projA/big.txt" {
			t.Fatalf("%s: file path = %v, want apps/projA/big.txt", tc.label, m["path"])
		}
		diff, _ := out["diff"].(string)
		if len(diff) == 0 || len(diff) >= 512*1024 {
			t.Fatalf("%s: unexpected truncated diff len=%d", tc.label, len(diff))
		}
	}
}

func TestFitTokenChangesMultibyteSingleLine(t *testing.T) {
	// A single-line diff of 3-byte UTF-8 characters must retain nearly the
	// entire budget instead of collapsing to a few bytes.
	out := &apppb.Changes{
		Diff: strings.Repeat("你好", 1000), // 6000 bytes, no newlines
	}
	const budget = 1024
	fitTokenChanges(out, budget)
	if !out.GetPartial() {
		t.Fatal("expected Partial=true")
	}
	if !utf8.ValidString(out.GetDiff()) {
		t.Fatal("truncated diff is not valid UTF-8")
	}
	if proto.Size(out) > budget {
		t.Fatalf("proto.Size(out) = %d, exceeds budget %d", proto.Size(out), budget)
	}
	if len(out.GetDiff()) < budget-64 {
		t.Fatalf("single-line multibyte diff over-truncated to %d bytes (budget %d)", len(out.GetDiff()), budget)
	}
}

func TestAPIProjectListBoundedEnumeration(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	root := t.TempDir()
	var sample *apppb.ListedProject
	for i := range 8 {
		d := filepath.Join(root, fmt.Sprintf("project-bounded-%02d", i))
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		rd := realDir(d)
		one.must("project.add", &apppb.AddProject{Path: rd})
		if sample == nil {
			sample = &apppb.ListedProject{Name: filepath.Base(rd), Cwd: rd, Node: one.app.nodeURI()}
		}
	}
	was := projectListBudget
	projectListBudget = 2*(proto.Size(sample)+4) + 1
	t.Cleanup(func() { projectListBudget = was })

	netTok, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	code, out := one.api(loopback, netTok, "project.list", `{"node":"one"}`)
	if code != http.StatusOK {
		t.Fatalf("project.list bounded: %d %v", code, out)
	}
	if partial, _ := out["partial"].(bool); !partial {
		t.Fatalf("expected partial=true under small budget, got %v", out)
	}
	list, _ := out["projects"].([]any)
	if len(list) != 2 {
		t.Fatalf("expected 2 projects to fit budget, got %d", len(list))
	}
}

func TestAPIGitBranchRefusesMonorepoParentRepo(t *testing.T) {
	mono := realDir(worktreeRepo(t))
	sub := filepath.Join(mono, "packages", "sub")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}

	one, two, _, _ := newNodeFixtures(t)
	sessID := uri.NewID().String()
	one.must("session.create", &apppb.CreateSession{Id: sessID, Cwd: sub, Agent: "gate"})

	projTok, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: sub}},
	})
	sessTok, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Session{Session: one.app.sessionURI(sessID)},
	})
	netTok, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())

	body := fmt.Sprintf(`{"path":%q}`, sub)
	if code, out := one.api(loopback, projTok, "git.branch", body); code != http.StatusForbidden {
		t.Fatalf("project-scoped token read parent monorepo branch: %d %v, want 403", code, out)
	}
	if code, out := one.api(loopback, sessTok, "git.branch", body); code != http.StatusForbidden {
		t.Fatalf("session-scoped token read parent monorepo branch: %d %v, want 403", code, out)
	}
	if code, out := one.api(loopback, netTok, "git.branch", body); code != http.StatusOK || out["branch"] == "" {
		t.Fatalf("network-scoped token git.branch: %d %v, want 200 with branch", code, out)
	}
}

func TestAPIArchivedSessionsListReadAndOperate(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	projA := realDir(t.TempDir())
	projB := realDir(t.TempDir())
	projTwo := realDir(t.TempDir())
	one.must("project.add", &apppb.AddProject{Path: projA})
	one.must("project.add", &apppb.AddProject{Path: projB})
	two.must("project.add", &apppb.AddProject{Path: projTwo})

	activeA := uri.NewID().String()
	archA := uri.NewID().String()
	archB := uri.NewID().String()
	archTwo := uri.NewID().String()
	one.must("session.create", &apppb.CreateSession{Id: activeA, Title: "Active A", Cwd: projA, Agent: "gate"})
	one.must("session.create", &apppb.CreateSession{Id: archA, Title: "Archived A", Cwd: projA, Agent: "gate"})
	one.must("session.create", &apppb.CreateSession{Id: archB, Title: "Archived B", Cwd: projB, Agent: "gate"})
	two.must("session.create", &apppb.CreateSession{Id: archTwo, Title: "Archived Two", Cwd: projTwo, Agent: "gate"})
	one.must("session.archive", &apppb.ArchiveSession{SessionId: archA})
	one.must("session.archive", &apppb.ArchiveSession{SessionId: archB})
	two.must("session.archive", &apppb.ArchiveSession{SessionId: archTwo})

	netRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	netCtrl, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope())
	projARead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: projA}},
	})
	sessARead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Session{Session: one.app.sessionURI(archA)},
	})

	idsOf := func(out map[string]any) map[string]bool {
		got := map[string]bool{}
		for _, raw := range out["sessions"].([]any) {
			m := raw.(map[string]any)
			got[m["id"].(string)] = true
		}
		return got
	}

	// Default session.list omits archived sessions.
	code, out := one.api(loopback, netRead, "session.list", `{}`)
	if code != http.StatusOK {
		t.Fatalf("session.list active: %d %v", code, out)
	}
	activeIDs := idsOf(out)
	if !activeIDs[activeA] || activeIDs[archA] || activeIDs[archB] || activeIDs[archTwo] {
		t.Fatalf("default session.list unexpected ids: %v", activeIDs)
	}

	// archived=true fans out across Nodes and returns only archived sessions.
	code, out = one.api(loopback, netRead, "session.list", `{"archived":true}`)
	if code != http.StatusOK {
		t.Fatalf("session.list archived: %d %v", code, out)
	}
	archIDs := idsOf(out)
	if archIDs[activeA] || !archIDs[archA] || !archIDs[archB] || !archIDs[archTwo] {
		t.Fatalf("archived session.list unexpected ids: %v", archIDs)
	}
	for _, raw := range out["sessions"].([]any) {
		m := raw.(map[string]any)
		if archived, _ := m["archived"].(bool); !archived {
			t.Fatalf("expected archived=true on row %v", m)
		}
	}

	// Pagination across archived sessions preserves the archived filter and rejects flipping it.
	code, page1 := one.api(loopback, netRead, "session.list", `{"archived":true,"limit":1}`)
	if code != http.StatusOK {
		t.Fatalf("session.list archived page 1: %d %v", code, page1)
	}
	cursor, _ := page1["nextCursor"].(string)
	if cursor == "" {
		t.Fatalf("expected nextCursor for archived page 1: %v", page1)
	}
	if code, bad := one.api(loopback, netRead, "session.list", fmt.Sprintf(`{"archived":false,"cursor":%q}`, cursor)); code != http.StatusBadRequest {
		t.Fatalf("flipping archived mid-cursor: %d %v, want 400", code, bad)
	}
	seen := idsOf(page1)
	for cursor != "" {
		code, next := one.api(loopback, netRead, "session.list", fmt.Sprintf(`{"archived":true,"limit":1,"cursor":%q}`, cursor))
		if code != http.StatusOK {
			t.Fatalf("session.list archived next page: %d %v", code, next)
		}
		for id := range idsOf(next) {
			seen[id] = true
		}
		cursor, _ = next["nextCursor"].(string)
	}
	if len(seen) != 3 || !seen[archA] || !seen[archB] || !seen[archTwo] {
		t.Fatalf("paginated archived ids = %v, want 3 archived sessions", seen)
	}

	// Project and session tokens see only archived sessions within their scope.
	code, out = one.api(loopback, projARead, "session.list", `{"archived":true}`)
	if code != http.StatusOK {
		t.Fatalf("project archived session.list: %d %v", code, out)
	}
	if got := idsOf(out); len(got) != 1 || !got[archA] {
		t.Fatalf("project archived session.list = %v, want only %s", got, archA)
	}
	code, out = one.api(loopback, sessARead, "session.list", `{"archived":true}`)
	if code != http.StatusOK {
		t.Fatalf("session archived session.list: %d %v", code, out)
	}
	if got := idsOf(out); len(got) != 1 || !got[archA] {
		t.Fatalf("session archived session.list = %v, want only %s", got, archA)
	}

	// An archived session can be read with session.read and restored with session.unarchive.
	if code, out := one.api(loopback, sessARead, "session.read", fmt.Sprintf(`{"session":%q}`, one.app.sessionURI(archA))); code != http.StatusOK {
		t.Fatalf("session.read on archived session: %d %v", code, out)
	}
	if code, out := one.api(loopback, netCtrl, "session.unarchive", fmt.Sprintf(`{"session":%q}`, one.app.sessionURI(archA))); code != http.StatusOK {
		t.Fatalf("session.unarchive: %d %v", code, out)
	}
	code, out = one.api(loopback, netRead, "session.list", `{"archived":true}`)
	if code != http.StatusOK {
		t.Fatalf("session.list archived after unarchive: %d %v", code, out)
	}
	if got := idsOf(out); got[archA] || !got[archB] || !got[archTwo] {
		t.Fatalf("after unarchive, archived ids = %v", got)
	}
}

func TestAPIHistoryListAndOpenPastSessions(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	projA := realDir(t.TempDir())
	projB := realDir(t.TempDir())
	projTwo := realDir(t.TempDir())
	mono := realDir(t.TempDir())
	monoSub := filepath.Join(mono, "apps", "sub")
	if err := os.MkdirAll(monoSub, 0o700); err != nil {
		t.Fatal(err)
	}

	// Bind one archived session to a past history row on node one.
	boundSess := uri.NewID().String()
	one.must("session.create", &apppb.CreateSession{Id: boundSess, Title: "Bound Archived", Cwd: projA, Agent: "gate"})
	one.must("session.archive", &apppb.ArchiveSession{SessionId: boundSess})

	putPast := func(f *fixture, p *apppb.PastSession) {
		t.Helper()
		b, err := proto.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
			return tx.Put(history, p.GetId(), b)
		}); err != nil {
			t.Fatal(err)
		}
	}

	putPast(one, &apppb.PastSession{
		Id: "gate:past-a-open", Agent: "gate", Native: "past-a-open",
		Cwd: projA, Title: "Unopened A", UpdatedMs: 5000, Checkout: projA, Branch: "main",
	})
	putPast(one, &apppb.PastSession{
		Id: "gate:past-a-bound", Agent: "gate", Native: "past-a-bound",
		Cwd: projA, Title: "Bound Archived", UpdatedMs: 4000, Session: boundSess, Checkout: projA, Branch: "main",
	})
	putPast(one, &apppb.PastSession{
		Id: "gate:past-b", Agent: "gate", Native: "past-b",
		Cwd: projB, Title: "Project B Past", UpdatedMs: 3000, Checkout: projB, Branch: "feat-b",
	})
	putPast(one, &apppb.PastSession{
		Id: "gate:past-home", Agent: "gate", Native: "past-home",
		Cwd: projA, Title: "Home Scratch", UpdatedMs: 2000, Home: true,
	})
	putPast(one, &apppb.PastSession{
		Id: "gate:past-mono", Agent: "gate", Native: "past-mono",
		Cwd: monoSub, Title: "Mono Sub Past", UpdatedMs: 1500, Checkout: mono, Branch: "secret-parent-branch",
	})
	putPast(two, &apppb.PastSession{
		Id: "gate:past-two", Agent: "gate", Native: "past-two",
		Cwd: projTwo, Title: "Remote Two Past", UpdatedMs: 6000, Checkout: projTwo, Branch: "two-branch",
	})

	netRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	netCtrl, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope())
	projARead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: projA}},
	})
	projACtrl, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: projA}},
	})
	monoSubRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: monoSub}},
	})
	sessRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Session{Session: one.app.sessionURI(boundSess)},
	})
	sessCtrl, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Session{Session: one.app.sessionURI(boundSess)},
	})

	// Network fan-out returns entries from both Nodes newest-first, with bound session metadata.
	code, out := one.api(loopback, netRead, "history.list", `{}`)
	if code != http.StatusOK {
		t.Fatalf("history.list network: %d %v", code, out)
	}
	rows := out["sessions"].([]any)
	if len(rows) != 6 {
		t.Fatalf("history.list network len = %d, want 6: %v", len(rows), rows)
	}
	if rows[0].(map[string]any)["id"] != "gate:past-two" || rows[1].(map[string]any)["id"] != "gate:past-a-open" {
		t.Fatalf("history.list ordering unexpected: first=%v second=%v", rows[0], rows[1])
	}
	boundRow := rows[2].(map[string]any)
	if boundRow["id"] != "gate:past-a-bound" || boundRow["session"] != boundSess || boundRow["sessionUri"] != one.app.sessionURI(boundSess) || boundRow["archived"] != true {
		t.Fatalf("bound history row unexpected: %v", boundRow)
	}

	// Targeting a single node filters to that Node.
	code, out = one.api(loopback, netRead, "history.list", `{"node":"two"}`)
	if code != http.StatusOK {
		t.Fatalf("history.list node two: %d %v", code, out)
	}
	if got := out["sessions"].([]any); len(got) != 1 || got[0].(map[string]any)["id"] != "gate:past-two" {
		t.Fatalf("history.list node two unexpected: %v", got)
	}

	// Project token sees only its own non-home past sessions.
	code, out = one.api(loopback, projARead, "history.list", `{}`)
	if code != http.StatusOK {
		t.Fatalf("history.list projA: %d %v", code, out)
	}
	if got := out["sessions"].([]any); len(got) != 2 || got[0].(map[string]any)["id"] != "gate:past-a-open" || got[1].(map[string]any)["id"] != "gate:past-a-bound" {
		t.Fatalf("history.list projA unexpected: %v", got)
	}

	// Monorepo subdirectory project token redacts parent checkout and branch metadata.
	code, out = one.api(loopback, monoSubRead, "history.list", `{}`)
	if code != http.StatusOK {
		t.Fatalf("history.list monoSub: %d %v", code, out)
	}
	monoRows := out["sessions"].([]any)
	if len(monoRows) != 1 || monoRows[0].(map[string]any)["id"] != "gate:past-mono" {
		t.Fatalf("history.list monoSub unexpected: %v", monoRows)
	}
	if monoRows[0].(map[string]any)["checkout"] != nil && monoRows[0].(map[string]any)["checkout"] != "" {
		t.Fatalf("history.list monoSub leaked parent checkout: %v", monoRows[0])
	}
	if monoRows[0].(map[string]any)["branch"] != nil && monoRows[0].(map[string]any)["branch"] != "" {
		t.Fatalf("history.list monoSub leaked parent branch: %v", monoRows[0])
	}

	// Session token sees only the past entry bound to its own session.
	code, out = one.api(loopback, sessRead, "history.list", `{}`)
	if code != http.StatusOK {
		t.Fatalf("history.list session: %d %v", code, out)
	}
	if got := out["sessions"].([]any); len(got) != 1 || got[0].(map[string]any)["id"] != "gate:past-a-bound" {
		t.Fatalf("history.list session unexpected: %v", got)
	}

	// Bounded enumeration keeps the newest rows and marks partial=true.
	wasMax := historyListMaxRows
	historyListMaxRows = 2
	code, out = one.api(loopback, netRead, "history.list", `{"node":"one"}`)
	historyListMaxRows = wasMax
	if code != http.StatusOK || out["partial"] != true {
		t.Fatalf("history.list bounded: %d %v, want 200 partial=true", code, out)
	}
	if got := out["sessions"].([]any); len(got) != 2 || got[0].(map[string]any)["id"] != "gate:past-a-open" || got[1].(map[string]any)["id"] != "gate:past-a-bound" {
		t.Fatalf("history.list bounded rows unexpected: %v", got)
	}

	// Opening past sessions via session.create(from): READ, session, and out-of-scope project tokens are refused.
	for _, tc := range []struct {
		label, tok, body string
	}{
		{"READ token refused", netRead, `{"from":"gate:past-a-open","view":true}`},
		{"session token refused", sessCtrl, `{"from":"gate:past-a-open","view":true}`},
		{"project A refused past B", projACtrl, `{"from":"gate:past-b","view":true}`},
		{"project A refused home past", projACtrl, `{"from":"gate:past-home","view":true}`},
		{"project A refused missing past", projACtrl, `{"from":"gate:no-such"}`},
	} {
		if code, bad := one.api(loopback, tc.tok, "session.create", tc.body); code != http.StatusForbidden {
			t.Errorf("%s: %d %v, want 403", tc.label, code, bad)
		}
	}

	// Project CONTROL token opens its own past session in read-only unlisted view mode, then unarchives it.
	code, created := one.api(loopback, projACtrl, "session.create", `{"from":"gate:past-a-open","view":true}`)
	if code != http.StatusOK {
		t.Fatalf("session.create(from, view=true): %d %v", code, created)
	}
	openedID := created["id"].(string)
	openedURI := created["uri"].(string)
	if !one.session(openedID).GetUnlisted() {
		t.Fatalf("expected view=true session %s to be unlisted", openedID)
	}
	if code, readOut := one.api(loopback, projARead, "session.read", fmt.Sprintf(`{"session":%q}`, openedURI)); code != http.StatusOK {
		t.Fatalf("session.read on viewed past session: %d %v", code, readOut)
	}
	if code, unarchOut := one.api(loopback, projACtrl, "session.unarchive", fmt.Sprintf(`{"session":%q}`, openedURI)); code != http.StatusOK {
		t.Fatalf("session.unarchive on viewed past session: %d %v", code, unarchOut)
	}
	if one.session(openedID).GetUnlisted() {
		t.Fatalf("expected unarchived session %s to be listed", openedID)
	}

	// A past session whose cwd was replaced by a symlink pointing outside the
	// project must be refused even if its recorded checkout is inside the project.
	outside := realDir(t.TempDir())
	escapedCwd := filepath.Join(projA, "escaped-past-cwd")
	if err := os.Symlink(outside, escapedCwd); err != nil {
		t.Fatal(err)
	}
	putPast(one, &apppb.PastSession{
		Id: "gate:past-escaped", Agent: "gate", Native: "past-escaped",
		Cwd: escapedCwd, Title: "Escaped Past", UpdatedMs: 7000, Checkout: projA, Branch: "main",
	})
	if code, bad := one.api(loopback, projACtrl, "session.create", `{"from":"gate:past-escaped"}`); code != http.StatusForbidden {
		t.Fatalf("project A resumed symlink-escaped past session: %d %v, want 403", code, bad)
	}

	// Network CONTROL token can open a remote Node's past session.
	code, remoteCreated := one.api(loopback, netCtrl, "session.create", `{"from":"gate:past-two","node":"two"}`)
	if code != http.StatusOK || remoteCreated["id"] == "" {
		t.Fatalf("session.create remote past: %d %v", code, remoteCreated)
	}
}

func TestAPIProjectAddRemoveIncludeHiddenAndRefreshHistory(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	projA := realDir(t.TempDir())
	projB := realDir(t.TempDir())
	projTwo := realDir(t.TempDir())
	escape := realDir(t.TempDir())
	symlinkEscape := filepath.Join(projA, "escape-link")
	if err := os.Symlink(escape, symlinkEscape); err != nil {
		t.Fatal(err)
	}
	sessA := uri.NewID().String()
	one.must("session.create", &apppb.CreateSession{Id: sessA, Cwd: projA, Agent: "gate"})

	netRead, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	netCtrl, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope())
	projACtrl, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: projA}},
	})
	sessCtrl, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{
		Kind: &apppb.TokenScope_Session{Session: one.app.sessionURI(sessA)},
	})

	// Unauthorized callers are refused for project.add, project.remove, and project.refreshHistory.
	for _, tc := range []struct {
		label, tok, method, body string
	}{
		{"READ project.add", netRead, "project.add", fmt.Sprintf(`{"path":%q}`, projA)},
		{"READ project.remove", netRead, "project.remove", fmt.Sprintf(`{"path":%q}`, projA)},
		{"READ project.refreshHistory", netRead, "project.refreshHistory", `{}`},
		{"session project.add", sessCtrl, "project.add", fmt.Sprintf(`{"path":%q}`, projA)},
		{"session project.remove", sessCtrl, "project.remove", fmt.Sprintf(`{"path":%q}`, projA)},
		{"session project.refreshHistory", sessCtrl, "project.refreshHistory", `{}`},
		{"project A cannot add B", projACtrl, "project.add", fmt.Sprintf(`{"path":%q}`, projB)},
		{"project A cannot remove B", projACtrl, "project.remove", fmt.Sprintf(`{"path":%q}`, projB)},
		{"project A cannot add symlink escape", projACtrl, "project.add", fmt.Sprintf(`{"path":%q}`, symlinkEscape)},
	} {
		if code, bad := one.api(loopback, tc.tok, tc.method, tc.body); code != http.StatusForbidden {
			t.Errorf("%s: %d %v, want 403", tc.label, code, bad)
		}
	}

	// Network CONTROL adds projects on both Nodes and removes projA on one.
	if code, out := one.api(loopback, netCtrl, "project.add", fmt.Sprintf(`{"path":%q}`, projA)); code != http.StatusOK {
		t.Fatalf("project.add one: %d %v", code, out)
	}
	if code, out := one.api(loopback, netCtrl, "project.add", fmt.Sprintf(`{"path":%q,"node":"two"}`, projTwo)); code != http.StatusOK {
		t.Fatalf("project.add two: %d %v", code, out)
	}
	if code, out := one.api(loopback, netCtrl, "project.remove", fmt.Sprintf(`{"path":%q}`, projA)); code != http.StatusOK {
		t.Fatalf("project.remove one: %d %v", code, out)
	}

	// Default project.list omits removed projA; includeHidden=true returns it with hidden=true.
	code, out := one.api(loopback, netRead, "project.list", `{"node":"one"}`)
	if projects, _ := out["projects"].([]any); code != http.StatusOK || len(projects) != 0 {
		t.Fatalf("project.list default after remove: %d %v, want empty", code, out)
	}
	code, out = one.api(loopback, netRead, "project.list", `{"node":"one","includeHidden":true}`)
	if code != http.StatusOK {
		t.Fatalf("project.list includeHidden: %d %v", code, out)
	}
	projs := out["projects"].([]any)
	if len(projs) != 1 || projs[0].(map[string]any)["cwd"] != projA || projs[0].(map[string]any)["hidden"] != true {
		t.Fatalf("project.list includeHidden unexpected: %v", projs)
	}

	// Project A CONTROL token can restore its own removed project.
	if code, out := one.api(loopback, projACtrl, "project.add", fmt.Sprintf(`{"path":%q}`, projA)); code != http.StatusOK {
		t.Fatalf("project A restore own project: %d %v", code, out)
	}
	code, out = one.api(loopback, netRead, "project.list", `{"node":"one"}`)
	if code != http.StatusOK || len(out["projects"].([]any)) != 1 {
		t.Fatalf("project.list after restore: %d %v", code, out)
	}

	// project.refreshHistory works locally and forwarded to a remote Node.
	if code, out := one.api(loopback, projACtrl, "project.refreshHistory", `{}`); code != http.StatusOK {
		t.Fatalf("project.refreshHistory local: %d %v", code, out)
	}
	if code, out := one.api(loopback, netCtrl, "project.refreshHistory", `{"node":"two"}`); code != http.StatusOK {
		t.Fatalf("project.refreshHistory remote: %d %v", code, out)
	}
}
