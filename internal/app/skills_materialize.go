package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type skillManifestEntry struct {
	SkillID string `json:"skill_id"`
	Target  string `json:"target"`
}

type skillManifest struct {
	Links map[string]skillManifestEntry `json:"links"`
}

func (a *App) skillsRoot() string {
	if a.DataDir == "" {
		return ""
	}
	return filepath.Join(a.DataDir, "skills")
}

func (a *App) skillsStoreDir() string {
	root := a.skillsRoot()
	if root == "" {
		return ""
	}
	return filepath.Join(root, "store")
}

func (a *App) skillsManifestPath() string {
	root := a.skillsRoot()
	if root == "" {
		return ""
	}
	return filepath.Join(root, "manifest.json")
}

func (a *App) loadSkillManifest() skillManifest {
	m := skillManifest{Links: map[string]skillManifestEntry{}}
	p := a.skillsManifestPath()
	if p == "" {
		return m
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return m
	}
	_ = json.Unmarshal(b, &m)
	if m.Links == nil {
		m.Links = map[string]skillManifestEntry{}
	}
	return m
}

func (a *App) saveSkillManifest(m skillManifest) error {
	p := a.skillsManifestPath()
	if p == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".manifest-*.json")
	if err != nil {
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), p)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

type agentSkillRoot struct {
	agent string
	dir   string
}

// maxSkillBundles bounds cached per-session skill bundle directories on disk;
// variable for tests.
var maxSkillBundles = 32

func (a *App) userAgentSkillRoots() []agentSkillRoot {
	if a.Home == "" {
		return nil
	}
	return []agentSkillRoot{
		{agent: "claude", dir: filepath.Join(a.Home, ".claude", "skills")},
		{agent: "codex", dir: filepath.Join(a.Home, ".codex", "skills")},
		{agent: "omp", dir: filepath.Join(a.Home, ".omp", "agent", "skills")},
		{agent: "agents", dir: filepath.Join(a.Home, ".agents", "skills")},
		{agent: "pi", dir: filepath.Join(a.Home, ".pi", "agent", "skills")},
		{agent: "agy", dir: filepath.Join(a.Home, ".gemini", "antigravity-cli", "skills")},
	}
}

func skillAppliesToRoot(s *apppb.Skill, rootAgent string) bool {
	if len(s.GetAgents()) == 0 {
		return true
	}
	// ~/.agents/skills is shared across multiple agents (codex, omp, agy), so
	// agent-filtered skills must only materialize into agent-specific roots.
	if rootAgent == "agents" {
		return false
	}
	if rootAgent == "agy" {
		return slices.Contains(s.GetAgents(), "agy") || slices.Contains(s.GetAgents(), "agy-acp")
	}
	return slices.Contains(s.GetAgents(), rootAgent)
}

func supportsPerSessionSkillDirs(agentID string) bool {
	return agentID == "claude"
}

func (a *App) skillsReconcileLoop(ctx context.Context) {
	a.reconcileSkills(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.skillsReconcile:
			a.reconcileSkills(ctx)
		}
	}
}

func (a *App) projectDisabledSkillIDs(tx state.Tx) map[string]bool {
	out := map[string]bool{}
	all, err := ids(tx, projectSkillOverridesCol)
	if err != nil {
		return out
	}
	for _, dir := range all {
		o, err := loadProjectSkillOverride(tx, dir)
		if err != nil {
			continue
		}
		for _, id := range o.GetDisableSkills() {
			out[id] = true
		}
	}
	return out
}

// reconcileSkills materializes every managed skill into <DataDir>/skills/store
// and reconciles manifest-tracked symlinks in local agent skills directories.
func (a *App) reconcileSkills(ctx context.Context) {
	storeDir := a.skillsStoreDir()
	if storeDir == "" || a.srv == nil {
		return
	}
	a.skillsMatMu.Lock()
	defer a.skillsMatMu.Unlock()

	var (
		all             []*apppb.Skill
		settings        *apppb.SkillSettings
		projectDisabled map[string]bool
	)
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		all, err = listAllSkills(tx)
		if err != nil {
			return err
		}
		settings, err = loadSkillSettings(tx)
		if err != nil {
			return err
		}
		projectDisabled = a.projectDisabledSkillIDs(tx)
		return nil
	}); err != nil {
		slog.Warn("skills: reading store for reconcile failed", "err", err)
		return
	}

	if err := os.MkdirAll(storeDir, 0o700); err != nil {
		slog.Warn("skills: creating store dir failed", "err", err)
		return
	}

	// 1. Write/update canonical skill directories in <DataDir>/skills/store/<id>.
	keepIDs := map[string]bool{}
	currentHashes := make(map[string]string, len(all))
	for _, s := range all {
		keepIDs[s.GetId()] = true
		currentHashes[s.GetId()] = s.GetContentHash()
		if err := materializeSkillDir(filepath.Join(storeDir, s.GetId()), s); err != nil {
			slog.Warn("skills: materializing skill failed", "skill", s.GetName(), "err", err)
		}
	}
	if entries, err := os.ReadDir(storeDir); err == nil {
		for _, e := range entries {
			if !keepIDs[e.Name()] {
				_ = os.RemoveAll(filepath.Join(storeDir, e.Name()))
			}
		}
	}
	a.pruneSkillBundlesLocked(currentHashes)

	// 2. Reconcile manifest-tracked symlinks in local agent global directories.
	// Skills disabled in any project override are withheld only from roots
	// whose agent supports per-session skill bundles (Claude), where active
	// projects receive them via sessionSkillDirs. Other agents keep globally
	// enabled skills in their global roots so a disable override in one project
	// does not break unrelated projects.
	manifest := a.loadSkillManifest()
	desired := map[string]skillManifestEntry{}
	if syncToAgentsEnabled(settings) {
		for _, root := range a.userAgentSkillRoots() {
			withholdDisabled := supportsPerSessionSkillDirs(root.agent)
			for _, s := range all {
				if !s.GetEnabled() || (withholdDisabled && projectDisabled[s.GetId()]) || !skillAppliesToRoot(s, root.agent) {
					continue
				}
				linkPath := filepath.Join(root.dir, s.GetName())
				desired[linkPath] = skillManifestEntry{
					SkillID: s.GetId(),
					Target:  filepath.Join(storeDir, s.GetId()),
				}
			}
		}
	}

	// Remove stale links that Vandra previously created.
	for linkPath, old := range manifest.Links {
		if want, ok := desired[linkPath]; ok && want == old {
			continue
		}
		if isManagedSymlink(linkPath, storeDir) {
			_ = os.Remove(linkPath)
		}
		delete(manifest.Links, linkPath)
	}

	// Create or update desired links without ever overwriting user-owned paths.
	for linkPath, want := range desired {
		if cur, err := os.Lstat(linkPath); err == nil {
			if cur.Mode()&os.ModeSymlink != 0 {
				if dest, err := os.Readlink(linkPath); err == nil && dest == want.Target {
					manifest.Links[linkPath] = want
					continue
				}
				if isManagedSymlink(linkPath, storeDir) {
					_ = os.Remove(linkPath)
				} else {
					// Owned by user or another tool; never clobber.
					continue
				}
			} else {
				// User-owned real directory or file; never clobber.
				continue
			}
		}
		if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
			slog.Warn("skills: creating agent skills dir failed", "dir", filepath.Dir(linkPath), "err", err)
			continue
		}
		if err := os.Symlink(want.Target, linkPath); err != nil {
			slog.Warn("skills: creating skill symlink failed", "path", linkPath, "err", err)
			continue
		}
		manifest.Links[linkPath] = want
	}
	if err := a.saveSkillManifest(manifest); err != nil {
		slog.Warn("skills: saving manifest failed", "err", err)
	}
}

func isManagedSymlink(linkPath, storeDir string) bool {
	fi, err := os.Lstat(linkPath)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return false
	}
	dest, err := os.Readlink(linkPath)
	if err != nil {
		return false
	}
	return within(filepath.Clean(storeDir), filepath.Clean(dest))
}

func materializeSkillDir(dir string, s *apppb.Skill) error {
	hashFile := filepath.Join(dir, ".vandra-hash")
	if b, err := os.ReadFile(hashFile); err == nil && strings.TrimSpace(string(b)) == s.GetContentHash() {
		if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err == nil {
			return nil
		}
	}
	tmpDir, err := os.MkdirTemp(filepath.Dir(dir), ".skill-*")
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	if err := os.WriteFile(filepath.Join(tmpDir, "SKILL.md"), []byte(s.GetContent()), 0o600); err != nil {
		return err
	}
	for _, f := range s.GetFiles() {
		rel := filepath.FromSlash(f.GetPath())
		target := filepath.Join(tmpDir, rel)
		if !within(tmpDir, target) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		mode := os.FileMode(0o600)
		if strings.HasPrefix(f.GetPath(), "scripts/") || strings.HasSuffix(f.GetPath(), ".sh") {
			mode = 0o700
		}
		if err := os.WriteFile(target, []byte(f.GetContent()), mode); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(tmpDir, ".vandra-hash"), []byte(s.GetContentHash()+"\n"), 0o600); err != nil {
		return err
	}
	_ = os.RemoveAll(dir)
	if err := os.Rename(tmpDir, dir); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// sessionSkillDirs returns extra Node-managed directories to attach to a
// session (e.g. via Claude Code's --add-dir) when project-specific skill
// overrides enable skills that are not globally synced, or when global
// agent-dir syncing is turned off.
func (a *App) sessionSkillDirs(tx state.Tx, agentID, cwd string) []string {
	storeDir := a.skillsStoreDir()
	if storeDir == "" || !supportsPerSessionSkillDirs(agentID) {
		return nil
	}
	settings, err := loadSkillSettings(tx)
	if err != nil {
		return nil
	}
	syncGlobal := syncToAgentsEnabled(settings)
	projectDisabled := a.projectDisabledSkillIDs(tx)
	active := a.resolvedSkills(tx, agentID, cwd)
	var extra []*apppb.Skill
	for _, s := range active {
		if !syncGlobal || !s.GetEnabled() || projectDisabled[s.GetId()] {
			extra = append(extra, s)
		}
	}
	if len(extra) == 0 {
		return nil
	}
	d := sha256.New()
	d.Write([]byte(agentID + "\x00" + cwd + "\x00"))
	for _, s := range extra {
		d.Write([]byte(s.GetId() + ":" + s.GetName() + ":" + s.GetContentHash() + "\x00"))
	}
	bundleKey := hex.EncodeToString(d.Sum(nil)[:12])
	bundleDir := filepath.Join(a.skillsRoot(), "bundles", bundleKey)
	skillsDir := filepath.Join(bundleDir, ".claude", "skills")

	a.skillsMatMu.Lock()
	defer a.skillsMatMu.Unlock()

	if err := os.MkdirAll(skillsDir, 0o700); err != nil {
		return nil
	}
	var spec strings.Builder
	for _, s := range extra {
		srcDir := filepath.Join(storeDir, s.GetId())
		_ = materializeSkillDir(srcDir, s)
		linkPath := filepath.Join(skillsDir, s.GetName())
		_ = os.Remove(linkPath)
		_ = os.Symlink(srcDir, linkPath)
		spec.WriteString(s.GetId())
		spec.WriteByte(':')
		spec.WriteString(s.GetContentHash())
		spec.WriteByte('\n')
	}
	_ = os.WriteFile(filepath.Join(bundleDir, ".vandra-spec"), []byte(spec.String()), 0o600)
	now := time.Now()
	_ = os.Chtimes(bundleDir, now, now)
	if a.skillBundles == nil {
		a.skillBundles = map[string]string{}
	}
	scopeKey := agentID + "\x00" + cwd
	if prevKey := a.skillBundles[scopeKey]; prevKey != "" && prevKey != bundleKey {
		a.skillBundles[scopeKey] = bundleKey
		if !a.bundlePinnedLocked(prevKey) {
			_ = os.RemoveAll(filepath.Join(a.skillsRoot(), "bundles", prevKey))
		}
	} else {
		a.skillBundles[scopeKey] = bundleKey
	}
	a.pruneSkillBundlesLocked(nil)
	return []string{bundleDir}
}

func (a *App) bundlePinnedLocked(key string) bool {
	for _, v := range a.skillBundles {
		if v == key {
			return true
		}
	}
	return false
}

// pruneSkillBundlesLocked removes obsolete per-session skill bundles whose
// referenced skills were deleted or edited (when currentHashes is provided)
// and enforces the maxSkillBundles ceiling by evicting oldest bundles.
func (a *App) pruneSkillBundlesLocked(currentHashes map[string]string) {
	bundlesDir := filepath.Join(a.skillsRoot(), "bundles")
	entries, err := os.ReadDir(bundlesDir)
	if err != nil {
		return
	}
	type keptBundle struct {
		key   string
		path  string
		mtime time.Time
	}
	var kept []keptBundle
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		key := e.Name()
		p := filepath.Join(bundlesDir, key)
		if currentHashes != nil && bundleStale(p, currentHashes) {
			_ = os.RemoveAll(p)
			for scopeKey, pinned := range a.skillBundles {
				if pinned == key {
					delete(a.skillBundles, scopeKey)
				}
			}
			continue
		}
		var mt time.Time
		if info, err := e.Info(); err == nil {
			mt = info.ModTime()
		}
		kept = append(kept, keptBundle{key: key, path: p, mtime: mt})
	}
	if len(kept) <= maxSkillBundles {
		return
	}
	slices.SortFunc(kept, func(x, y keptBundle) int {
		if c := x.mtime.Compare(y.mtime); c != 0 {
			return c
		}
		return cmp.Compare(x.key, y.key)
	})
	drop := len(kept) - maxSkillBundles
	for _, b := range kept {
		if drop <= 0 {
			break
		}
		_ = os.RemoveAll(b.path)
		for scopeKey, pinned := range a.skillBundles {
			if pinned == b.key {
				delete(a.skillBundles, scopeKey)
			}
		}
		drop--
	}
}

func bundleStale(bundleDir string, currentHashes map[string]string) bool {
	b, err := os.ReadFile(filepath.Join(bundleDir, ".vandra-spec"))
	if err != nil {
		return true
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) == 0 || (len(lines) == 1 && lines[0] == "") {
		return true
	}
	for _, line := range lines {
		id, hash, ok := strings.Cut(line, ":")
		if !ok || id == "" {
			return true
		}
		cur, exists := currentHashes[id]
		if !exists || cur != hash {
			return true
		}
	}
	return false
}

// --- Host discovery & adoption ---

func scanSkillRoot(rootDir, scope, agent string, manifest skillManifest) []*apppb.DiscoveredSkill {
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		return nil
	}
	var out []*apppb.DiscoveredSkill
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(rootDir, e.Name())
		skillFile := filepath.Join(dir, "SKILL.md")
		b, truncated, err := readRegularBounded(skillFile, maxSkillContentBytes)
		if err != nil || truncated {
			continue
		}
		fmName, fmDesc := parseSkillFrontmatter(string(b))
		name := normalizeSkillName(fmName)
		if name == "" {
			name = normalizeSkillName(e.Name())
		}
		if name == "" {
			continue
		}
		fileCount := 0
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			fileCount++
			return nil
		})
		entry, managed := manifest.Links[dir]
		out = append(out, &apppb.DiscoveredSkill{
			Name:           name,
			Description:    strings.TrimSpace(fmDesc),
			Path:           dir,
			Scope:          scope,
			Agent:          agent,
			Managed:        managed,
			ManagedSkillId: entry.SkillID,
			FileCount:      int32(fileCount),
		})
	}
	return out
}

type skillDiscoverer struct{ a *App }

func (q skillDiscoverer) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m := &apppb.DiscoverSkills{}
	if err := proto.Unmarshal(args, m); err != nil {
		return nil, invalid("malformed query")
	}
	manifest := q.a.loadSkillManifest()
	var found []*apppb.DiscoveredSkill
	for _, root := range q.a.userAgentSkillRoots() {
		found = append(found, scanSkillRoot(root.dir, "user", root.agent, manifest)...)
	}
	if proj := strings.TrimSpace(m.GetProjectPath()); proj != "" && cleanAbs(proj) {
		proj = realDir(proj)
		for _, sub := range []struct{ agent, rel string }{
			{"claude", filepath.Join(".claude", "skills")},
			{"codex", filepath.Join(".codex", "skills")},
			{"agents", filepath.Join(".agents", "skills")},
		} {
			found = append(found, scanSkillRoot(filepath.Join(proj, sub.rel), "project", sub.agent, manifest)...)
		}
	}
	slices.SortFunc(found, func(x, y *apppb.DiscoveredSkill) int {
		if c := cmp.Compare(x.GetName(), y.GetName()); c != 0 {
			return c
		}
		return cmp.Compare(x.GetPath(), y.GetPath())
	})
	return proto.Marshal(&apppb.DiscoveredSkills{Skills: found})
}

func (a *App) allowedAdoptRoot(tx state.Tx, skillDir string) (string, bool) {
	cleanDir := filepath.Clean(skillDir)
	for _, root := range a.userAgentSkillRoots() {
		r := filepath.Clean(root.dir)
		if within(r, cleanDir) && cleanDir != r {
			return r, true
		}
	}
	projIDs, err := ids(tx, projects)
	if err != nil {
		return "", false
	}
	for _, p := range projIDs {
		for _, rel := range []string{
			filepath.Join(".claude", "skills"),
			filepath.Join(".codex", "skills"),
			filepath.Join(".agents", "skills"),
		} {
			root := filepath.Join(p, rel)
			if within(root, cleanDir) && cleanDir != root {
				return root, true
			}
		}
	}
	return "", false
}

// containedRealPath verifies that target stays within root and traverses no
// symbolic links below root, returning the resolved target path.
func containedRealPath(root, target string) (string, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", invalid("path escapes root directory")
	}
	if rel != "." {
		cur := filepath.Clean(root)
		for _, seg := range strings.Split(rel, string(filepath.Separator)) {
			cur = filepath.Join(cur, seg)
			fi, err := os.Lstat(cur)
			if err != nil {
				return "", err
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				return "", invalid("symlinked path is not allowed")
			}
		}
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	if !within(realRoot, realTarget) {
		return "", invalid("path escapes root directory")
	}
	return realTarget, nil
}

// readRegularBounded reads a regular (non-symlink) file up to maxBytes+1 bytes
// so oversized files never allocate unbounded memory.
func readRegularBounded(p string, maxBytes int) ([]byte, bool, error) {
	lfi, err := os.Lstat(p)
	if err != nil {
		return nil, false, err
	}
	if !lfi.Mode().IsRegular() {
		return nil, false, invalid("skill file must be a regular file")
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !fi.Mode().IsRegular() {
		return nil, false, invalid("skill file must be a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return nil, false, err
	}
	if len(b) > maxBytes {
		return nil, true, nil
	}
	return b, false, nil
}

func readSkillDirectory(root, dir string) (name, desc, content string, files []*apppb.SkillFile, err error) {
	realDirPath, err := containedRealPath(root, dir)
	if err != nil {
		return "", "", "", nil, invalid("skill directory escapes allowed root")
	}
	manifestPath := filepath.Join(realDirPath, "SKILL.md")
	raw, truncated, err := readRegularBounded(manifestPath, maxSkillContentBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", "", nil, invalid("SKILL.md not found in directory")
		}
		return "", "", "", nil, invalid("SKILL.md must be a regular file inside the skill directory")
	}
	if truncated {
		return "", "", "", nil, invalid("SKILL.md exceeds 256 KiB size limit")
	}
	if !utf8.Valid(raw) {
		return "", "", "", nil, invalid("SKILL.md must be valid UTF-8 up to 256 KiB")
	}
	content = string(raw)
	fmName, fmDesc := parseSkillFrontmatter(content)
	name = normalizeSkillName(fmName)
	if name == "" {
		name = normalizeSkillName(filepath.Base(realDirPath))
	}
	desc = strings.TrimSpace(fmDesc)

	total := len(content)
	err = filepath.WalkDir(realDirPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == realDirPath {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(realDirPath, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if strings.EqualFold(rel, "SKILL.md") {
			return nil
		}
		cleanRel, err := cleanSkillFilePath(rel)
		if err != nil {
			return nil
		}
		if len(files) >= maxSkillFiles {
			return invalid("skill exceeds 32 bundled files limit")
		}
		remaining := maxSkillTotalBytes - total
		if remaining <= 0 {
			return invalid("skill exceeds 384 KiB total size limit: " + cleanRel)
		}
		b, truncated, err := readRegularBounded(p, remaining)
		if err != nil {
			return err
		}
		if truncated {
			return invalid("skill exceeds 384 KiB total size limit: " + cleanRel)
		}
		if !utf8.Valid(b) {
			return invalid("skill bundled file must be valid UTF-8: " + cleanRel)
		}
		total += len(b)
		files = append(files, &apppb.SkillFile{Path: cleanRel, Content: string(b)})
		return nil
	})
	return name, desc, content, files, err
}

type skillAdopter struct{ a *App }

func (q skillAdopter) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m := &apppb.AdoptSkill{}
	if err := proto.Unmarshal(args, m); err != nil {
		return nil, invalid("malformed payload")
	}
	dir := strings.TrimSpace(m.GetPath())
	if !cleanAbs(dir) {
		return nil, invalid("path must be an absolute path")
	}
	var allowedRoot string
	var allowed bool
	if err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		allowedRoot, allowed = q.a.allowedAdoptRoot(tx, dir)
		return nil
	}); err != nil {
		return nil, err
	}
	if !allowed {
		return nil, invalid("skill path must be inside a local agent or project skills directory")
	}
	name, desc, content, files, err := readSkillDirectory(allowedRoot, dir)
	if err != nil {
		return nil, err
	}
	var saved *apppb.Skill
	err = q.a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		saved, err = q.a.saveSkillTx(tx, &apppb.SaveSkill{
			Name:        name,
			Description: desc,
			Content:     content,
			Files:       files,
			Enabled:     true,
			Agents:      m.GetAgents(),
			Local:       m.GetLocal(),
			Source: &apppb.SkillSource{
				Kind:    "discovered",
				Subpath: dir,
			},
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	q.a.reconcileSkills(ctx)
	return proto.Marshal(&apppb.SavedSkill{Skill: saved})
}
