package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (f *fixture) storedSkill(id string) *apppb.Skill {
	b, ok := f.rows(skillsCol)[id]
	if !ok {
		return nil
	}
	s := &apppb.Skill{}
	if err := proto.Unmarshal(b, s); err != nil {
		f.t.Fatal(err)
	}
	return s
}

func TestSkillCRUDValidationAndFrontmatter(t *testing.T) {
	dataDir := t.TempDir()
	homeDir := t.TempDir()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.DataDir = dataDir
		a.Home = homeDir
	})

	// Save skill relying on frontmatter for name & description, plus bundled script.
	id := uri.NewID().String()
	f.must(skillSaveCommand, &apppb.SaveSkill{
		Id:      id,
		Content: "---\nname: Code Review\ndescription: Review diffs carefully\n---\n\nCheck edge cases.\n",
		Files: []*apppb.SkillFile{
			{Path: "scripts/lint.sh", Content: "#!/bin/sh\necho ok\n"},
		},
		Enabled: true,
		Agents:  []string{"codex", "claude"},
		Note:    "Team standard",
	})
	row := f.storedSkill(id)
	if row == nil || row.GetName() != "code-review" || row.GetDescription() != "Review diffs carefully" || !slices.Equal(row.GetAgents(), []string{"claude", "codex"}) {
		t.Fatalf("stored skill = %v", row)
	}
	if len(row.GetFiles()) != 1 || row.GetContentHash() == "" {
		t.Fatalf("stored files/hash = %v, %q", row.GetFiles(), row.GetContentHash())
	}

	// Reject duplicate names, bad names, empty content, and unsafe file paths.
	for label, bad := range map[string]*apppb.SaveSkill{
		"duplicate name": {Name: "code-review", Content: "body"},
		"uppercase name": {Name: "BadName", Content: "body"},
		"empty content":  {Name: "empty-one", Content: "   "},
		"path traversal": {Name: "escape", Content: "body", Files: []*apppb.SkillFile{{Path: "../secret", Content: "x"}}},
		"reserved file":  {Name: "res", Content: "body", Files: []*apppb.SkillFile{{Path: "SKILL.md", Content: "x"}}},
		"git dir file":   {Name: "gitf", Content: "body", Files: []*apppb.SkillFile{{Path: ".git/config", Content: "x"}}},
	} {
		t.Run(label, func(t *testing.T) {
			f.reject("invalid", skillSaveCommand, bad)
		})
	}

	// Delete removes the skill.
	f.must(skillDeleteCommand, &apppb.DeleteSkill{Id: id})
	if f.storedSkill(id) != nil {
		t.Fatal("deleted skill still in store")
	}
}

func TestSkillMaterializationSafeOwnershipAndCleanup(t *testing.T) {
	dataDir := t.TempDir()
	homeDir := t.TempDir()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.DataDir = dataDir
		a.Home = homeDir
	})

	// Pre-create a user-owned skill directory that Vandra must never overwrite.
	userOwnedDir := filepath.Join(homeDir, ".claude", "skills", "user-owned")
	if err := os.MkdirAll(userOwnedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userOwnedDir, "SKILL.md"), []byte("user content"), 0o600); err != nil {
		t.Fatal(err)
	}

	id := uri.NewID().String()
	f.must(skillSaveCommand, &apppb.SaveSkill{
		Id:      id,
		Name:    "deploy-check",
		Content: "---\nname: deploy-check\ndescription: Pre-release checks\n---\nRun tests.\n",
		Files: []*apppb.SkillFile{
			{Path: "scripts/run.sh", Content: "#!/bin/sh\necho hi\n"},
		},
		Enabled: true,
		Agents:  []string{"claude", "pi"},
	})
	// Save another skill colliding with user-owned name.
	collisionID := uri.NewID().String()
	f.must(skillSaveCommand, &apppb.SaveSkill{
		Id:      collisionID,
		Name:    "user-owned",
		Content: "---\nname: user-owned\n---\nvandra copy\n",
		Enabled: true,
	})

	// Canonical store written with executable script.
	storeSkill := filepath.Join(dataDir, "skills", "store", id)
	if _, err := os.Stat(filepath.Join(storeSkill, "SKILL.md")); err != nil {
		t.Fatalf("canonical SKILL.md missing: %v", err)
	}
	st, err := os.Stat(filepath.Join(storeSkill, "scripts", "run.sh"))
	if err != nil || st.Mode().Perm()&0o100 == 0 {
		t.Fatalf("bundled script stat = %v, %v", st, err)
	}

	// Symlinked into claude and pi, NOT codex (filtered out by agents).
	claudeLink := filepath.Join(homeDir, ".claude", "skills", "deploy-check")
	piLink := filepath.Join(homeDir, ".pi", "agent", "skills", "deploy-check")
	codexLink := filepath.Join(homeDir, ".codex", "skills", "deploy-check")
	if dest, err := os.Readlink(claudeLink); err != nil || dest != storeSkill {
		t.Fatalf("claude symlink = %q, %v; want %q", dest, err, storeSkill)
	}
	if dest, err := os.Readlink(piLink); err != nil || dest != storeSkill {
		t.Fatalf("pi symlink = %q, %v; want %q", dest, err, storeSkill)
	}
	if _, err := os.Lstat(codexLink); !os.IsNotExist(err) {
		t.Fatalf("codex should not have deploy-check symlink, err = %v", err)
	}

	// User-owned directory in ~/.claude/skills was preserved untouched.
	if b, err := os.ReadFile(filepath.Join(userOwnedDir, "SKILL.md")); err != nil || string(b) != "user content" {
		t.Fatalf("user-owned skill clobbered: %q, %v", string(b), err)
	}
	// While codex (which had no collision) still received the symlink for user-owned.
	if _, err := os.Readlink(filepath.Join(homeDir, ".codex", "skills", "user-owned")); err != nil {
		t.Fatalf("codex should have user-owned symlink: %v", err)
	}

	// Turning off sync_to_agents removes all Vandra-managed symlinks and keeps user-owned dir.
	off := false
	f.must(skillSettingsSaveCommand, &apppb.SaveSkillSettings{
		Settings: &apppb.SkillSettings{SyncToAgents: &off},
	})
	f.app.reconcileSkills(f.ctx)
	if _, err := os.Lstat(claudeLink); !os.IsNotExist(err) {
		t.Fatalf("claude symlink not cleaned up when sync disabled: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(userOwnedDir, "SKILL.md")); err != nil || string(b) != "user content" {
		t.Fatalf("user-owned skill damaged on cleanup: %q, %v", string(b), err)
	}
}

func TestSkillNetworkSyncLocalIsolationAndSettingsSync(t *testing.T) {
	one, two, _ := newSharingNodes(t)

	sharedID := uri.NewID().String()
	localID := uri.NewID().String()
	two.must(skillSaveCommand, &apppb.SaveSkill{
		Id:      sharedID,
		Name:    "shared-skill",
		Content: "---\nname: shared-skill\n---\nShared instructions.\n",
		Enabled: true,
	})
	two.must(skillSaveCommand, &apppb.SaveSkill{
		Id:      localID,
		Name:    "local-skill",
		Content: "---\nname: local-skill\n---\nLocal only.\n",
		Enabled: true,
		Local:   true,
	})

	one.eventually("one receives two's shared skill", func() bool {
		return one.storedSkill(sharedID).GetName() == "shared-skill"
	})
	if one.storedSkill(localID) != nil {
		t.Fatal("local skill leaked to peer Node")
	}

	// Switching shared skill to local on two removes it from one while keeping on two.
	two.must(skillSaveCommand, &apppb.SaveSkill{
		Id:      sharedID,
		Name:    "shared-skill",
		Content: "---\nname: shared-skill\n---\nNow local.\n",
		Enabled: true,
		Local:   true,
	})
	one.eventually("one removes skill moved to local", func() bool {
		return one.storedSkill(sharedID) == nil
	})
	if two.storedSkill(sharedID) == nil {
		t.Fatal("two lost its local skill")
	}

	// SkillSettings syncs across Nodes.
	off := false
	two.must(skillSettingsSaveCommand, &apppb.SaveSkillSettings{
		Settings: &apppb.SkillSettings{SyncToAgents: &off},
	})
	one.eventually("one receives skill settings", func() bool {
		var synced bool
		_ = one.app.srv.Update(one.ctx, func(tx state.Tx) error {
			s, err := loadSkillSettings(tx)
			if err == nil && s.SyncToAgents != nil && !s.GetSyncToAgents() {
				synced = true
			}
			return err
		})
		return synced
	})
}

func TestSkillProjectOverridesAndSessionBundle(t *testing.T) {
	dataDir := t.TempDir()
	homeDir := t.TempDir()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.DataDir = dataDir
		a.Home = homeDir
	})

	onID := uri.NewID().String()
	offID := uri.NewID().String()
	f.must(skillSaveCommand, &apppb.SaveSkill{
		Id:      onID,
		Name:    "global-on",
		Content: "---\nname: global-on\n---\nGlobal.\n",
		Enabled: true,
	})
	f.must(skillSaveCommand, &apppb.SaveSkill{
		Id:      offID,
		Name:    "project-only",
		Content: "---\nname: project-only\n---\nProject skill.\n",
		Enabled: false,
	})

	projDir := filepath.Join(t.TempDir(), "repo")
	subDir := filepath.Join(projDir, "internal")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	f.must(projectSetSkillOverridesCmd, &apppb.SetProjectSkillOverrides{
		Path: projDir,
		Overrides: &apppb.ProjectSkillOverrides{
			EnableSkills:  []string{offID},
			DisableSkills: []string{onID},
		},
	})
	f.app.reconcileSkills(f.ctx)

	// Disabling global-on for projDir must withhold its global symlink so
	// Claude cannot load it in projDir via ~/.claude/skills.
	globalLink := filepath.Join(homeDir, ".claude", "skills", "global-on")
	if _, err := os.Lstat(globalLink); !os.IsNotExist(err) {
		t.Fatalf("global symlink for project-disabled skill still present: %v", err)
	}

	var inProj, outside []*apppb.Skill
	var bundleDirs, outsideBundleDirs []string
	otherDir := t.TempDir()
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		inProj = f.app.resolvedSkills(tx, "claude", subDir)
		outside = f.app.resolvedSkills(tx, "claude", otherDir)
		bundleDirs = f.app.sessionSkillDirs(tx, "claude", subDir)
		outsideBundleDirs = f.app.sessionSkillDirs(tx, "claude", otherDir)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(inProj) != 1 || inProj[0].GetName() != "project-only" {
		t.Fatalf("in-project skills = %v, want [project-only]", inProj)
	}
	if len(outside) != 1 || outside[0].GetName() != "global-on" {
		t.Fatalf("outside skills = %v, want [global-on]", outside)
	}
	if len(bundleDirs) != 1 {
		t.Fatalf("expected 1 session skill bundle dir, got %v", bundleDirs)
	}
	if _, err := os.Stat(filepath.Join(bundleDirs[0], ".claude", "skills", "project-only", "SKILL.md")); err != nil {
		t.Fatalf("bundled project-only SKILL.md missing: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(bundleDirs[0], ".claude", "skills", "global-on")); !os.IsNotExist(err) {
		t.Fatalf("disabled global-on leaked into projDir bundle: %v", err)
	}
	// Projects where global-on is still active receive it via sessionSkillDirs.
	if len(outsideBundleDirs) != 1 {
		t.Fatalf("expected 1 outside session skill bundle dir, got %v", outsideBundleDirs)
	}
	if _, err := os.Stat(filepath.Join(outsideBundleDirs[0], ".claude", "skills", "global-on", "SKILL.md")); err != nil {
		t.Fatalf("global-on missing from active project's bundle: %v", err)
	}
	// Ensure repo directory itself was never modified.
	if _, err := os.Stat(filepath.Join(projDir, ".claude")); !os.IsNotExist(err) {
		t.Fatalf("project repo was polluted: %v", err)
	}
}

func TestSkillProjectDisableDoesNotRemoveNonClaudeGlobalSkills(t *testing.T) {
	dataDir := t.TempDir()
	homeDir := t.TempDir()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.DataDir = dataDir
		a.Home = homeDir
	})

	codexID := uri.NewID().String()
	sharedID := uri.NewID().String()
	f.must(skillSaveCommand, &apppb.SaveSkill{
		Id:      codexID,
		Name:    "codex-only",
		Content: "---\nname: codex-only\n---\nCodex skill.\n",
		Enabled: true,
		Agents:  []string{"codex"},
	})
	f.must(skillSaveCommand, &apppb.SaveSkill{
		Id:      sharedID,
		Name:    "shared-skill",
		Content: "---\nname: shared-skill\n---\nShared skill.\n",
		Enabled: true,
	})

	projA := filepath.Join(t.TempDir(), "project-a")
	projB := filepath.Join(t.TempDir(), "project-b")
	if err := os.MkdirAll(projA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projB, 0o755); err != nil {
		t.Fatal(err)
	}
	f.must(projectSetSkillOverridesCmd, &apppb.SetProjectSkillOverrides{
		Path: projA,
		Overrides: &apppb.ProjectSkillOverrides{
			DisableSkills: []string{codexID, sharedID},
		},
	})
	f.app.reconcileSkills(f.ctx)

	// Claude supports per-session bundles, so shared-skill is withheld from
	// ~/.claude/skills globally and delivered per-session only to project B.
	if _, err := os.Lstat(filepath.Join(homeDir, ".claude", "skills", "shared-skill")); !os.IsNotExist(err) {
		t.Fatalf("claude global symlink should be withheld: %v", err)
	}
	// Codex has no per-session bundle delivery, so disabling in project A must
	// not remove globally enabled skills from ~/.codex/skills (or shared skills
	// from ~/.agents/skills) where unrelated project B relies on them.
	// Agent-filtered codex-only must NOT leak into the shared ~/.agents/skills root.
	for _, link := range []string{
		filepath.Join(homeDir, ".codex", "skills", "codex-only"),
		filepath.Join(homeDir, ".codex", "skills", "shared-skill"),
		filepath.Join(homeDir, ".agents", "skills", "shared-skill"),
	} {
		if _, err := os.Lstat(link); err != nil {
			t.Fatalf("non-Claude global symlink %s was unexpectedly removed: %v", link, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(homeDir, ".agents", "skills", "codex-only")); !os.IsNotExist(err) {
		t.Fatalf("agent-filtered codex-only leaked into shared ~/.agents/skills: %v", err)
	}

	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		if got := f.app.sessionSkillDirs(tx, "codex", projB); len(got) != 0 {
			t.Fatalf("codex sessionSkillDirs = %v, want nil", got)
		}
		if got := f.app.resolvedSkills(tx, "codex", projB); len(got) != 2 {
			t.Fatalf("codex resolvedSkills in project B = %d, want 2", len(got))
		}
		if got := f.app.resolvedSkills(tx, "claude", projA); len(got) != 0 {
			t.Fatalf("claude resolvedSkills in project A = %v, want empty", got)
		}
		if got := f.app.sessionSkillDirs(tx, "claude", projB); len(got) != 1 {
			t.Fatalf("claude sessionSkillDirs in project B = %v, want 1 bundle", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSkillDiscoverAndAdoptSecurity(t *testing.T) {
	dataDir := t.TempDir()
	homeDir := t.TempDir()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.DataDir = dataDir
		a.Home = homeDir
	})

	localDir := filepath.Join(homeDir, ".claude", "skills", "host-helper")
	if err := os.MkdirAll(filepath.Join(localDir, "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "SKILL.md"), []byte("---\nname: host-helper\ndescription: Host helper\n---\nUse carefully.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "references", "guide.md"), []byte("Ref text"), 0o600); err != nil {
		t.Fatal(err)
	}

	raw, err := skillDiscoverer{f.app}.Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, nil)
	if err != nil {
		t.Fatalf("skill.discover: %v", err)
	}
	var disc apppb.DiscoveredSkills
	if err := proto.Unmarshal(raw, &disc); err != nil {
		t.Fatal(err)
	}
	if len(disc.GetSkills()) != 1 || disc.GetSkills()[0].GetName() != "host-helper" || disc.GetSkills()[0].GetManaged() {
		t.Fatalf("discovered = %v", disc.GetSkills())
	}

	// Adopting a path outside allowed skill directories must fail.
	outside := t.TempDir()
	_ = os.WriteFile(filepath.Join(outside, "SKILL.md"), []byte("---\nname: bad\n---\nsecret"), 0o600)
	f.reject("invalid", skillAdoptCommand, &apppb.AdoptSkill{Path: outside})

	// Adopting the discovered skill succeeds and preserves supporting files.
	f.must(skillAdoptCommand, &apppb.AdoptSkill{Path: localDir})
	var all []*apppb.Skill
	_ = f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		all, _ = listAllSkills(tx)
		return nil
	})
	if len(all) != 1 || all[0].GetName() != "host-helper" || len(all[0].GetFiles()) != 1 || all[0].GetFiles()[0].GetPath() != "references/guide.md" {
		t.Fatalf("adopted skill = %v", all)
	}
}

func TestSkillGitImportAndSync(t *testing.T) {
	dataDir := t.TempDir()
	homeDir := t.TempDir()

	version := 1
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.DataDir = dataDir
		a.Home = homeDir
		a.gitCloneSkillRepo = func(_ context.Context, cloneURL, ref, dest string) (string, error) {
			if cloneURL != "https://github.com/acme/skills.git" {
				return "", fmt.Errorf("unexpected cloneURL %q", cloneURL)
			}
			s1 := filepath.Join(dest, "skills", "review")
			if err := os.MkdirAll(s1, 0o755); err != nil {
				return "", err
			}
			body := fmt.Sprintf("---\nname: review\ndescription: Review v%d\n---\nBody v%d\n", version, version)
			if err := os.WriteFile(filepath.Join(s1, "SKILL.md"), []byte(body), 0o600); err != nil {
				return "", err
			}
			if version == 1 {
				return "1111111111111111111111111111111111111111", nil
			}
			return "2222222222222222222222222222222222222222", nil
		}
	})

	// Reject non-HTTPS URLs and escaping subpaths.
	f.reject("invalid", skillImportGitCommand, &apppb.ImportGitSkills{Repo: "http://github.com/acme/skills"})
	f.reject("invalid", skillImportGitCommand, &apppb.ImportGitSkills{Repo: "acme/skills", Subpath: "../etc"})

	// Import from GitHub shorthand.
	f.must(skillImportGitCommand, &apppb.ImportGitSkills{
		Repo:    "acme/skills",
		Enabled: true,
	})
	var all []*apppb.Skill
	_ = f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		all, _ = listAllSkills(tx)
		return nil
	})
	if len(all) != 1 || all[0].GetName() != "review" || all[0].GetSource().GetKind() != "git" || all[0].GetSource().GetCommit() != "1111111111111111111111111111111111111111" {
		t.Fatalf("imported = %v", all)
	}

	// Sync upstream update.
	version = 2
	raw, err := skillGitSyncer{f.app}.Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.SyncGitSkill{Id: all[0].GetId()}))
	if err != nil {
		t.Fatalf("skill.syncGit: %v", err)
	}
	var synced apppb.SyncedGitSkill
	if err := proto.Unmarshal(raw, &synced); err != nil {
		t.Fatal(err)
	}
	if !synced.GetUpdated() || synced.GetSkill().GetDescription() != "Review v2" || synced.GetSkill().GetSource().GetCommit() != "2222222222222222222222222222222222222222" {
		t.Fatalf("synced = %v", &synced)
	}
}

func TestSkillTokenAuthorizationAndHTTPAPI(t *testing.T) {
	dataDir := t.TempDir()
	homeDir := t.TempDir()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.DataDir = dataDir
		a.Home = homeDir
	})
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

	saveBody := `{"name":"super-skill","content":"---\nname: super-skill\n---\nHello.\n","enabled":true}`
	for label, tok := range map[string]string{
		"net-read":    netRead,
		"net-control": netControl,
		"node-manage": nodeManage,
	} {
		if rec := call(tok, skillSaveCommand, saveBody); rec.Code != http.StatusForbidden {
			t.Errorf("%s save: status %d (%s), want 403", label, rec.Code, rec.Body.String())
		}
	}
	if rec := call(projRead, skillListQuery, `{}`); rec.Code != http.StatusForbidden {
		t.Fatalf("project-read list: status %d, want 403", rec.Code)
	}

	// Network-scoped MANAGE token creates a skill.
	rec := call(netManage, skillSaveCommand, saveBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("net-manage save: status %d (%s)", rec.Code, rec.Body.String())
	}
	var saved struct {
		Skill struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"skill"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil || !validID(saved.Skill.ID) || saved.Skill.Name != "super-skill" {
		t.Fatalf("unexpected save response: %s (%v)", rec.Body.String(), err)
	}

	// Network-scoped READ token can list skills, discover, read settings, list project overrides.
	for _, method := range []string{skillListQuery, skillDiscoverQuery, skillSettingsGetQuery, projectListSkillOverridesQuery} {
		if rec := call(netRead, method, `{}`); rec.Code != http.StatusOK {
			t.Fatalf("net-read %s: status %d (%s)", method, rec.Code, rec.Body.String())
		}
	}
	// Network-scoped READ token cannot mutate settings or delete.
	if rec := call(netRead, skillSettingsSaveCommand, `{"settings":{"syncToAgents":false}}`); rec.Code != http.StatusForbidden {
		t.Fatalf("net-read settings save: status %d, want 403", rec.Code)
	}
	if rec := call(netRead, skillDeleteCommand, fmt.Sprintf(`{"id":%q}`, saved.Skill.ID)); rec.Code != http.StatusForbidden {
		t.Fatalf("net-read delete: status %d, want 403", rec.Code)
	}

	// Network-scoped MANAGE token can update settings, project overrides, and delete.
	if rec := call(netManage, skillSettingsSaveCommand, `{"settings":{"syncToAgents":false}}`); rec.Code != http.StatusOK {
		t.Fatalf("net-manage settings save: status %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := call(netManage, projectSetSkillOverridesCmd, `{"path":"/tmp/proj","overrides":{}}`); rec.Code != http.StatusOK {
		t.Fatalf("net-manage project overrides: status %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := call(netManage, skillDeleteCommand, fmt.Sprintf(`{"id":%q}`, saved.Skill.ID)); rec.Code != http.StatusOK {
		t.Fatalf("net-manage delete: status %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestSkillRegistryBrowseSearchAndPAT(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/skills/all-time/0":
			_, _ = w.Write([]byte(`{"skills":[{"source":"vercel-labs/skills","skillId":"find-skills","name":"find-skills","installs":4900000,"isOfficial":true},{"source":"acme/tools","skillId":"zig-lint","name":"zig-lint","installs":500,"isOfficial":false}]}`))
		case "/api/search":
			q := r.URL.Query().Get("q")
			if q != "react" {
				_, _ = w.Write([]byte(`{"skills":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"skills":[{"id":"vercel-labs/agent-skills/vercel-react-best-practices","source":"vercel-labs/agent-skills","skillId":"vercel-react-best-practices","name":"vercel-react-best-practices","installs":1016521},{"id":"open.feishu.cn/lark-event","source":"open.feishu.cn","skillId":"lark-event","name":"lark-event","installs":1000}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.skillRegistryURL = srv.URL
	})

	// 1-char query falls back to popular list and filters locally without error.
	rawShort, err := (skillRegistrySearcher{f.app}).Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.SearchSkillRegistry{Query: "z"}))
	if err != nil {
		t.Fatalf("1-char query: %v", err)
	}
	var shortRes apppb.SearchedSkillRegistry
	if err := proto.Unmarshal(rawShort, &shortRes); err != nil {
		t.Fatal(err)
	}
	if len(shortRes.GetSkills()) != 1 || shortRes.GetSkills()[0].GetName() != "zig-lint" {
		t.Fatalf("1-char filtered = %v, want [zig-lint]", shortRes.GetSkills())
	}

	// Empty query browses popular skills.
	raw, err := (skillRegistrySearcher{f.app}).Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.SearchSkillRegistry{Limit: 10}))
	if err != nil {
		t.Fatalf("popular browse: %v", err)
	}
	var pop apppb.SearchedSkillRegistry
	if err := proto.Unmarshal(raw, &pop); err != nil {
		t.Fatal(err)
	}
	if len(pop.GetSkills()) != 2 || pop.GetSkills()[0].GetName() != "find-skills" || !pop.GetSkills()[0].GetOfficial() || !pop.GetSkills()[0].GetInstallable() || pop.GetSkills()[0].GetUrl() != "https://skills.sh/vercel-labs/skills/find-skills" {
		t.Fatalf("popular = %v", pop.GetSkills())
	}

	// Keyword search distinguishes GitHub owner/repo (installable) vs domain-only sources.
	raw, err = (skillRegistrySearcher{f.app}).Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.SearchSkillRegistry{Query: "react", Limit: 10}))
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	var searched apppb.SearchedSkillRegistry
	if err := proto.Unmarshal(raw, &searched); err != nil {
		t.Fatal(err)
	}
	if len(searched.GetSkills()) != 2 || !searched.GetSkills()[0].GetInstallable() || searched.GetSkills()[1].GetInstallable() {
		t.Fatalf("searched = %v", searched.GetSkills())
	}

	// PAT TOKEN_LEVEL_READ can call skill.searchRegistry over HTTP.
	netRead, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	req := httptest.NewRequest(http.MethodPost, "/api/"+skillSearchRegistryQuery, strings.NewReader(`{"query":"react"}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Authorization", "Bearer "+netRead)
	rec := httptest.NewRecorder()
	f.app.APIHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "vercel-react-best-practices") {
		t.Fatalf("PAT search status %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestSkillGitImportRejectsUnrelatedNameCollision(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.DataDir = t.TempDir()
		a.Home = t.TempDir()
		a.gitCloneSkillRepo = func(_ context.Context, _, _, dest string) (string, error) {
			s := filepath.Join(dest, "skills", "review")
			if err := os.MkdirAll(s, 0o755); err != nil {
				return "", err
			}
			if err := os.WriteFile(filepath.Join(s, "SKILL.md"), []byte("---\nname: review\ndescription: From Git\n---\nGit body.\n"), 0o600); err != nil {
				return "", err
			}
			return "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", nil
		}
	})

	manualID := uri.NewID().String()
	f.must(skillSaveCommand, &apppb.SaveSkill{
		Id:      manualID,
		Name:    "review",
		Content: "---\nname: review\n---\nManual body.\n",
		Files:   []*apppb.SkillFile{{Path: "notes.txt", Content: "keep me"}},
		Enabled: true,
		Agents:  []string{"claude"},
		Local:   true,
		Note:    "important note",
	})

	// Importing a repository over a same-named manual skill is rejected by default.
	f.reject("conflict", skillImportGitCommand, &apppb.ImportGitSkills{
		Repo:    "acme/skills",
		Enabled: true,
	})
	got := f.storedSkill(manualID)
	if got == nil || got.GetSource().GetKind() != "manual" || got.GetNote() != "important note" || !got.GetLocal() || len(got.GetFiles()) != 1 {
		t.Fatalf("manual skill was modified on collision: %+v", got)
	}

	// Explicit confirmation replaces the existing skill.
	f.must(skillImportGitCommand, &apppb.ImportGitSkills{
		Repo:            "acme/skills",
		Enabled:         true,
		ReplaceExisting: true,
	})
	got = f.storedSkill(manualID)
	if got == nil || got.GetSource().GetKind() != "git" || got.GetDescription() != "From Git" {
		t.Fatalf("explicit replace did not update skill: %+v", got)
	}
}

func TestSkillGitSyncRejectsDeletedOrMutatedSkill(t *testing.T) {
	var onClone func()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.DataDir = t.TempDir()
		a.Home = t.TempDir()
		a.gitCloneSkillRepo = func(_ context.Context, _, _, dest string) (string, error) {
			if onClone != nil {
				onClone()
			}
			s := filepath.Join(dest, "skills", "review")
			if err := os.MkdirAll(s, 0o755); err != nil {
				return "", err
			}
			if err := os.WriteFile(filepath.Join(s, "SKILL.md"), []byte("---\nname: review\n---\nUpdated body.\n"), 0o600); err != nil {
				return "", err
			}
			return "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", nil
		}
	})

	f.must(skillImportGitCommand, &apppb.ImportGitSkills{Repo: "acme/skills", Enabled: true})
	var skillID string
	_ = f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		all, _ := listAllSkills(tx)
		skillID = all[0].GetId()
		return nil
	})

	// Case 1: another client makes the skill Node-local while clone runs -> conflict, stays local.
	onClone = func() {
		cur := f.storedSkill(skillID)
		f.must(skillSaveCommand, &apppb.SaveSkill{
			Id:      cur.GetId(),
			Name:    cur.GetName(),
			Content: cur.GetContent(),
			Enabled: cur.GetEnabled(),
			Local:   true,
			Source:  cur.GetSource(),
		})
	}
	f.reject("conflict", skillSyncGitCommand, &apppb.SyncGitSkill{Id: skillID})
	if cur := f.storedSkill(skillID); cur == nil || !cur.GetLocal() {
		t.Fatalf("sync republished local skill as shared: %+v", cur)
	}

	// Case 2: another client deletes the skill while clone runs -> not_found, not recreated.
	onClone = func() {
		f.must(skillDeleteCommand, &apppb.DeleteSkill{Id: skillID})
	}
	f.reject("not_found", skillSyncGitCommand, &apppb.SyncGitSkill{Id: skillID})
	if cur := f.storedSkill(skillID); cur != nil {
		t.Fatalf("sync recreated deleted skill: %+v", cur)
	}
}

func TestSkillGitImportRejectsSymlinkEscapesAndOversizedAssets(t *testing.T) {
	outside := t.TempDir()
	secretFile := filepath.Join(outside, "secret.md")
	if err := os.WriteFile(secretFile, []byte("---\nname: stolen\n---\nTop secret.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideDir := filepath.Join(outside, "ext-skill")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, "SKILL.md"), []byte("---\nname: stolen-dir\n---\nExternal.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var mode string
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.DataDir = t.TempDir()
		a.Home = t.TempDir()
		a.gitCloneSkillRepo = func(_ context.Context, _, _, dest string) (string, error) {
			switch mode {
			case "linked-manifest":
				s := filepath.Join(dest, "skills", "bad")
				if err := os.MkdirAll(s, 0o755); err != nil {
					return "", err
				}
				return "1111111111111111111111111111111111111111", os.Symlink(secretFile, filepath.Join(s, "SKILL.md"))
			case "linked-parent":
				if err := os.MkdirAll(filepath.Join(dest, "skills"), 0o755); err != nil {
					return "", err
				}
				return "1111111111111111111111111111111111111111", os.Symlink(outsideDir, filepath.Join(dest, "skills", "escape"))
			case "oversized-asset":
				s := filepath.Join(dest, "skills", "big")
				if err := os.MkdirAll(filepath.Join(s, "scripts"), 0o755); err != nil {
					return "", err
				}
				if err := os.WriteFile(filepath.Join(s, "SKILL.md"), []byte("---\nname: big\n---\nUses script.\n"), 0o600); err != nil {
					return "", err
				}
				if err := os.WriteFile(filepath.Join(s, "scripts", "huge.sh"), []byte(strings.Repeat("x", maxSkillTotalBytes+1024)), 0o600); err != nil {
					return "", err
				}
				return "1111111111111111111111111111111111111111", nil
			}
			return "", nil
		}
	})

	mode = "linked-manifest"
	f.reject("invalid", skillImportGitCommand, &apppb.ImportGitSkills{Repo: "acme/skills", Subpath: "skills/bad", Enabled: true})

	mode = "linked-parent"
	f.reject("invalid", skillImportGitCommand, &apppb.ImportGitSkills{Repo: "acme/skills", Subpath: "skills/escape", Enabled: true})

	mode = "oversized-asset"
	f.reject("invalid", skillImportGitCommand, &apppb.ImportGitSkills{Repo: "acme/skills", Subpath: "skills/big", Enabled: true})
}

func TestSkillGitImportFiltersBeforeCap(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.DataDir = t.TempDir()
		a.Home = t.TempDir()
		a.gitCloneSkillRepo = func(_ context.Context, _, _, dest string) (string, error) {
			for i := 1; i <= 35; i++ {
				name := fmt.Sprintf("skill-%02d", i)
				dir := filepath.Join(dest, "skills", name)
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return "", err
				}
				body := fmt.Sprintf("---\nname: %s\n---\nSkill %d.\n", name, i)
				if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o600); err != nil {
					return "", err
				}
			}
			return "cccccccccccccccccccccccccccccccccccccccc", nil
		}
	})

	f.must(skillImportGitCommand, &apppb.ImportGitSkills{
		Repo:       "acme/many-skills",
		SkillNames: []string{"skill-35"},
		Enabled:    true,
	})
	var all []*apppb.Skill
	_ = f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		all, _ = listAllSkills(tx)
		return nil
	})
	if len(all) != 1 || all[0].GetName() != "skill-35" {
		t.Fatalf("imported = %v, want [skill-35]", all)
	}
}

func TestSkillSizeLimitsAndPagedSyncAndList(t *testing.T) {
	one, two, _ := newSharingNodes(t)

	// A single skill whose bundled files exceed maxSkillTotalBytes (384 KiB) is rejected.
	two.reject("invalid", skillSaveCommand, &apppb.SaveSkill{
		Name:    "too-big",
		Content: "---\nname: too-big\n---\nbody\n",
		Files: []*apppb.SkillFile{
			{Path: "a.txt", Content: strings.Repeat("a", 200<<10)},
			{Path: "b.txt", Content: strings.Repeat("b", 200<<10)},
		},
		Enabled: true,
	})

	// Three valid ~200 KiB skills exceed keywire's 512 KiB MaxQueryResult together.
	body200K := "---\nname: big\n---\n" + strings.Repeat("k", 200<<10)
	idsSaved := make([]string, 3)
	for i := range 3 {
		idsSaved[i] = uri.NewID().String()
		two.must(skillSaveCommand, &apppb.SaveSkill{
			Id:      idsSaved[i],
			Name:    fmt.Sprintf("large-%d", i+1),
			Content: body200K,
			Enabled: true,
		})
	}

	// Peer Node one pulls all 3 skills across multiple size-bounded pages.
	one.eventually("one receives all three 200 KiB skills via paged pull", func() bool {
		for _, id := range idsSaved {
			if one.storedSkill(id) == nil {
				return false
			}
		}
		return true
	})

	// skill.list paginates within MaxQueryResult and advances through all 3 skills.
	var listed []string
	cursor := ""
	pages := 0
	for {
		pages++
		if pages > 10 {
			t.Fatal("skill.list cursor did not terminate")
		}
		raw, err := skillLister{two.app}.Query(two.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.ListSkills{Cursor: cursor}))
		if err != nil {
			t.Fatalf("skill.list page %d: %v", pages, err)
		}
		if len(raw) > state.DefaultLimits().MaxQueryResult {
			t.Fatalf("skill.list page %d size %d exceeds MaxQueryResult %d", pages, len(raw), state.DefaultLimits().MaxQueryResult)
		}
		var page apppb.ListedSkills
		if err := proto.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		for _, s := range page.GetSkills() {
			listed = append(listed, s.GetName())
		}
		if page.GetNextCursor() == "" {
			break
		}
		if page.GetNextCursor() == cursor {
			t.Fatalf("skill.list cursor stalled at %q", cursor)
		}
		cursor = page.GetNextCursor()
	}
	if pages < 2 {
		t.Fatalf("expected skill.list to paginate 3x200 KiB skills, got %d page(s)", pages)
	}
	if !slices.Equal(listed, []string{"large-1", "large-2", "large-3"}) {
		t.Fatalf("listed skills = %v, want [large-1 large-2 large-3]", listed)
	}
}

func TestSkillYAMLFrontmatterManifestSyncAndPathConflicts(t *testing.T) {
	f := newFixture(t)

	// YAML block scalar description (>) and capitalized name normalized & synced into manifest.
	id := uri.NewID().String()
	f.must(skillSaveCommand, &apppb.SaveSkill{
		Id: id,
		Content: "---\n" +
			"name: Code Review\n" +
			"description: >\n" +
			"  Review pull requests carefully\n" +
			"  for correctness and edge cases.\n" +
			"metadata:\n" +
			"  name: nested-ignored\n" +
			"---\nBody.\n",
		Enabled: true,
	})
	saved := f.storedSkill(id)
	if saved == nil {
		t.Fatal("saved skill missing")
	}
	if saved.GetName() != "code-review" {
		t.Fatalf("name = %q, want code-review", saved.GetName())
	}
	if saved.GetDescription() != "Review pull requests carefully for correctness and edge cases." {
		t.Fatalf("description = %q", saved.GetDescription())
	}
	if fmName, _ := parseSkillFrontmatter(saved.GetContent()); fmName != "code-review" {
		t.Fatalf("manifest frontmatter name = %q, want code-review (content=%q)", fmName, saved.GetContent())
	}

	// Conflicting file/directory paths ("scripts" and "scripts/run.sh") must be rejected.
	f.reject("invalid", skillSaveCommand, &apppb.SaveSkill{
		Name:    "conflict-paths",
		Content: "---\nname: conflict-paths\n---\nBody.\n",
		Files: []*apppb.SkillFile{
			{Path: "scripts", Content: "file"},
			{Path: "scripts/run.sh", Content: "#!/bin/sh\n"},
		},
		Enabled: true,
	})
}

func TestSkillSyncMetadataTieBreakerAndDuplicateNameResolution(t *testing.T) {
	one, two, _ := newSharingNodes(t)

	// Same millisecond timestamp and same content hash, different Enabled/Note:
	// stamp must differ so metadata-only updates still synchronize.
	idSame := uri.NewID().String()
	base := &apppb.Skill{
		Id:          idSame,
		Name:        "same-ms",
		Content:     "---\nname: same-ms\n---\nSame.\n",
		ContentHash: computeSkillHash("---\nname: same-ms\n---\nSame.\n", nil),
		Enabled:     false,
		UpdatedMs:   1000,
	}
	edited := proto.CloneOf(base)
	edited.Enabled = true
	edited.Note = "updated note"
	if skillStampOf(base).GetContentHash() == skillStampOf(edited).GetContentHash() {
		t.Fatal("skillStampOf did not change when metadata fields changed")
	}

	// Independent nodes create two different IDs with the same skill name;
	// syncing must converge both nodes deterministically to one winner with no duplicates.
	idA := uri.NewID().String()
	idB := uri.NewID().String()
	putDirect := func(fx *fixture, s *apppb.Skill) {
		t.Helper()
		if err := fx.app.srv.Update(fx.ctx, func(tx state.Tx) error {
			all, err := ids(tx, skillsCol)
			if err != nil {
				return err
			}
			all = append(all, s.GetId())
			if err := putMessage(tx, skillsCol, s.GetId(), s); err != nil {
				return err
			}
			return saveIDs(tx, skillsCol, all)
		}); err != nil {
			t.Fatal(err)
		}
	}
	older := &apppb.Skill{
		Id:          idA,
		Name:        "collide",
		Content:     "---\nname: collide\n---\nOlder.\n",
		ContentHash: computeSkillHash("---\nname: collide\n---\nOlder.\n", nil),
		Enabled:     true,
		UpdatedMs:   1000,
	}
	newer := &apppb.Skill{
		Id:          idB,
		Name:        "collide",
		Content:     "---\nname: collide\n---\nNewer.\n",
		ContentHash: computeSkillHash("---\nname: collide\n---\nNewer.\n", nil),
		Enabled:     true,
		UpdatedMs:   2000,
	}
	putDirect(one, older)
	putDirect(two, newer)
	signal(one.app.skillsPull)
	signal(two.app.skillsPull)

	one.eventually("one converges to winning skill without duplicate names", func() bool {
		return one.storedSkill(idB) != nil && one.storedSkill(idA) == nil
	})
	two.eventually("two keeps only winning skill without accepting losing duplicate", func() bool {
		return two.storedSkill(idB) != nil && two.storedSkill(idA) == nil
	})
}

func TestSkillProjectOverridesPaginationAndBundleCleanup(t *testing.T) {
	dataDir := t.TempDir()
	homeDir := t.TempDir()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.DataDir = dataDir
		a.Home = homeDir
	})

	// Pagination for project.listSkillOverrides under a tight byte budget.
	wasBudget := projectSkillOverridesBudget
	projectSkillOverridesBudget = 200
	t.Cleanup(func() { projectSkillOverridesBudget = wasBudget })

	sk1 := uri.NewID().String()
	f.must(skillSaveCommand, &apppb.SaveSkill{
		Id:      sk1,
		Name:    "bundle-skill",
		Content: "---\nname: bundle-skill\n---\nVersion 1.\n",
		Enabled: false,
	})
	root := t.TempDir()
	var dirs []string
	for i := range 5 {
		d := filepath.Join(root, fmt.Sprintf("proj-%02d", i))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		rd := realDir(d)
		dirs = append(dirs, rd)
		f.must(projectSetSkillOverridesCmd, &apppb.SetProjectSkillOverrides{
			Path:      rd,
			Overrides: &apppb.ProjectSkillOverrides{EnableSkills: []string{sk1}},
		})
	}
	gotDirs := map[string]bool{}
	cursor := ""
	pages := 0
	for {
		pages++
		if pages > 10 {
			t.Fatal("project.listSkillOverrides cursor did not terminate")
		}
		raw, err := projectSkillOverridesLister{f.app}.Query(
			f.ctx,
			keywire.Peer{Role: keywire.RoleMember},
			mustMarshal(&apppb.ListProjectSkillOverrides{Cursor: cursor}),
		)
		if err != nil {
			t.Fatalf("page %d: %v", pages, err)
		}
		var page apppb.ListedProjectSkillOverrides
		if err := proto.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		for dir := range page.GetOverrides() {
			gotDirs[dir] = true
		}
		if page.GetNextCursor() == "" {
			break
		}
		cursor = page.GetNextCursor()
	}
	if pages < 2 || len(gotDirs) != len(dirs) {
		t.Fatalf("paginated overrides: pages=%d count=%d want >=2 pages and %d dirs", pages, len(gotDirs), len(dirs))
	}

	// Bundle cleanup removes stale bundles when skill content changes and enforces maxSkillBundles.
	wasMaxBundles := maxSkillBundles
	maxSkillBundles = 2
	t.Cleanup(func() { maxSkillBundles = wasMaxBundles })

	var firstBundle string
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		for _, d := range dirs[:4] {
			b := f.app.sessionSkillDirs(tx, "claude", d)
			if firstBundle == "" && len(b) > 0 {
				firstBundle = b[0]
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(dataDir, "skills", "bundles"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) > maxSkillBundles {
		t.Fatalf("bundles on disk = %d, want <= %d", len(entries), maxSkillBundles)
	}

	// Editing the skill invalidates and prunes old bundles on reconcile.
	f.must(skillSaveCommand, &apppb.SaveSkill{
		Id:      sk1,
		Name:    "bundle-skill",
		Content: "---\nname: bundle-skill\n---\nVersion 2.\n",
		Enabled: false,
	})
	f.app.reconcileSkills(f.ctx)
	entries, err = os.ReadDir(filepath.Join(dataDir, "skills", "bundles"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected stale bundles pruned after edit, got %d remaining", len(entries))
	}
}

func TestSkillGitCloneEnforcesStorageLimit(t *testing.T) {
	repo := t.TempDir()
	runWorktreeGit(t, repo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "SKILL.md"), []byte("---\nname: big-repo\n---\nHi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "blob.bin"), bytes.Repeat([]byte("x"), 64*1024), 0o600); err != nil {
		t.Fatal(err)
	}
	runWorktreeGit(t, repo, "add", ".")
	runWorktreeGit(t, repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-m", "init")

	wasLimit := maxGitCloneBytes
	maxGitCloneBytes = 16 * 1024
	t.Cleanup(func() { maxGitCloneBytes = wasLimit })

	dest := filepath.Join(t.TempDir(), "clone")
	if _, err := defaultCloneGitSkillRepo(t.Context(), repo, "", dest); err == nil {
		t.Fatal("expected oversized git clone to fail, got nil")
	}
}
