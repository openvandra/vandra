package app

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	skillGitTimeout      = 30 * time.Second
	maxGitImportedSkills = 32
	maxGitScannedSkills  = 2000
	maxGitSearchDepth    = 4
)

// maxGitCloneBytes bounds the total on-disk size of a cloned repository
// during skill import; variable for tests.
var maxGitCloneBytes int64 = 64 << 20

var errGitCloneTooLarge = errors.New("repository exceeds maximum import size")

var githubSlugRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

type parsedGitSource struct {
	cloneURL    string
	displayRepo string
	ref         string
	subpath     string
}

// parseGitSkillSource normalizes GitHub shorthand ("owner/repo",
// "owner/repo/path/to/skill") or HTTPS repository URLs (including
// "/tree/<ref>/<subpath>" browser URLs) into a safe clone spec.
func parseGitSkillSource(rawRepo, rawRef, rawSubpath string) (parsedGitSource, error) {
	repo := strings.TrimSpace(rawRepo)
	ref := strings.TrimSpace(rawRef)
	subpath := strings.Trim(strings.TrimSpace(strings.ReplaceAll(rawSubpath, "\\", "/")), "/")
	if repo == "" || len(repo) > 512 {
		return parsedGitSource{}, invalid("repository is required")
	}
	if strings.Contains(subpath, "..") {
		return parsedGitSource{}, invalid("invalid subpath")
	}
	if strings.HasPrefix(ref, "-") || !printableLine(ref) {
		return parsedGitSource{}, invalid("invalid git ref")
	}

	if strings.HasPrefix(repo, "https://") {
		u, err := url.Parse(repo)
		if err != nil || u.Host == "" || u.User != nil {
			return parsedGitSource{}, invalid("invalid HTTPS repository URL")
		}
		segs := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(segs) < 2 {
			return parsedGitSource{}, invalid("repository URL must include owner and repo")
		}
		owner, name := segs[0], strings.TrimSuffix(segs[1], ".git")
		if len(segs) >= 4 && segs[2] == "tree" {
			if ref == "" {
				ref = segs[3]
			}
			if subpath == "" && len(segs) > 4 {
				subpath = strings.Join(segs[4:], "/")
			}
		} else if subpath == "" && len(segs) > 2 {
			subpath = strings.Join(segs[2:], "/")
		}
		cloneURL := "https://" + u.Host + "/" + owner + "/" + name + ".git"
		display := owner + "/" + name
		if u.Host != "github.com" {
			display = "https://" + u.Host + "/" + owner + "/" + name
		}
		return parsedGitSource{cloneURL: cloneURL, displayRepo: display, ref: ref, subpath: subpath}, nil
	}

	// Shorthand: owner/repo or owner/repo/subpath
	segs := strings.Split(strings.Trim(repo, "/"), "/")
	if len(segs) < 2 {
		return parsedGitSource{}, invalid("use owner/repo or an https:// repository URL")
	}
	slug := segs[0] + "/" + strings.TrimSuffix(segs[1], ".git")
	if !githubSlugRe.MatchString(slug) {
		return parsedGitSource{}, invalid("invalid owner/repo name")
	}
	if subpath == "" && len(segs) > 2 {
		subpath = strings.Join(segs[2:], "/")
	}
	if strings.Contains(subpath, "..") {
		return parsedGitSource{}, invalid("invalid subpath")
	}
	return parsedGitSource{
		cloneURL:    "https://github.com/" + slug + ".git",
		displayRepo: slug,
		ref:         ref,
		subpath:     subpath,
	}, nil
}

// dirSizeExceeds reports whether the sum of regular file sizes under root
// exceeds limit bytes, stopping early once the bound is crossed.
func dirSizeExceeds(root string, limit int64) bool {
	if limit <= 0 {
		return false
	}
	var total int64
	over := false
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		total += info.Size()
		if total > limit {
			over = true
			return errGitCloneTooLarge
		}
		return nil
	})
	return over
}

// defaultCloneGitSkillRepo clones cloneURL shallowly into dest with hardened
// git options so repository config or hooks can never execute code, enforcing
// an on-disk storage limit during and after checkout.
func defaultCloneGitSkillRepo(ctx context.Context, cloneURL, ref, dest string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, skillGitTimeout)
	defer cancel()
	args := []string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "protocol.ext.allow=never",
		"clone", "--depth", "1", "--single-branch", "--no-tags",
	}
	if ref != "" {
		args = append(args, "--branch", ref)
	}
	args = append(args, "--", cloneURL, dest)
	cmd := exec.CommandContext(cctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		return "", errors.New("git clone failed: " + err.Error())
	}
	var tooLarge atomic.Bool
	limit := maxGitCloneBytes
	done := make(chan struct{})
	go func() {
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if dirSizeExceeds(dest, limit) {
					tooLarge.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	err := cmd.Wait()
	close(done)
	if tooLarge.Load() || dirSizeExceeds(dest, limit) {
		return "", invalid("repository exceeds maximum import size")
	}
	if err != nil {
		msg := strings.TrimSpace(out.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New("git clone failed: " + msg)
	}
	rev := exec.CommandContext(cctx, "git", "-C", dest, "rev-parse", "HEAD")
	rev.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	sha, err := rev.Output()
	if err != nil {
		return "", nil
	}
	return strings.TrimSpace(string(sha)), nil
}

type foundGitSkill struct {
	subpath string
	name    string
	desc    string
	content string
	files   []*apppb.SkillFile
}

func matchesWantedSkill(wanted, wantNorm []string, name, subpath string) bool {
	if len(wanted) == 0 {
		return true
	}
	dirSlug := ""
	if subpath != "" {
		dirSlug = normalizeSkillName(filepath.Base(filepath.FromSlash(subpath)))
	}
	return slices.Contains(wanted, name) || slices.Contains(wantNorm, name) || (dirSlug != "" && slices.Contains(wantNorm, dirSlug))
}

func sameGitSkillSource(prev *apppb.Skill, repo, subpath string) bool {
	src := prev.GetSource()
	return src != nil && src.GetKind() == "git" &&
		strings.EqualFold(src.GetRepo(), repo) &&
		src.GetSubpath() == subpath
}

func findSkillsInRepo(root, subpath string, wanted []string) ([]foundGitSkill, error) {
	searchRoot := root
	if subpath != "" {
		searchRoot = filepath.Join(root, filepath.FromSlash(subpath))
		if !within(root, searchRoot) {
			return nil, invalid("subpath escapes repository")
		}
	}
	if _, err := containedRealPath(root, searchRoot); err != nil {
		return nil, invalid("subpath escapes repository")
	}
	fi, err := os.Lstat(searchRoot)
	if err != nil || !fi.IsDir() {
		return nil, invalid("skill path not found in repository")
	}

	var wantNorm []string
	for _, w := range wanted {
		if n := normalizeSkillName(w); n != "" {
			wantNorm = append(wantNorm, n)
		}
	}

	var found []foundGitSkill
	var firstErr error
	scanned := 0
	addDir := func(dir string, strict bool) error {
		if len(found) >= maxGitImportedSkills {
			return nil
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			rel = ""
		}
		name, desc, content, files, err := readSkillDirectory(root, dir)
		if err != nil {
			if strict || (len(wanted) > 0 && matchesWantedSkill(wanted, wantNorm, "", rel)) {
				return err
			}
			if firstErr == nil {
				firstErr = err
			}
			return nil
		}
		if !validSkillName(name) {
			return nil
		}
		if !matchesWantedSkill(wanted, wantNorm, name, rel) {
			return nil
		}
		found = append(found, foundGitSkill{
			subpath: rel,
			name:    name,
			desc:    desc,
			content: content,
			files:   files,
		})
		return nil
	}

	// If searchRoot itself contains SKILL.md, import just that skill.
	if _, err := os.Lstat(filepath.Join(searchRoot, "SKILL.md")); err == nil {
		if err := addDir(searchRoot, true); err != nil {
			return nil, err
		}
		return found, nil
	}

	err = filepath.WalkDir(searchRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if p != searchRoot && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(searchRoot, p)
		if err == nil && rel != "." && strings.Count(filepath.ToSlash(rel), "/")+1 > maxGitSearchDepth {
			return filepath.SkipDir
		}
		if _, err := os.Lstat(filepath.Join(p, "SKILL.md")); err == nil {
			if scanned >= maxGitScannedSkills || len(found) >= maxGitImportedSkills {
				return filepath.SkipDir
			}
			scanned++
			if err := addDir(p, false); err != nil {
				return err
			}
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(found) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return found, nil
}

func (a *App) cloneSkillRepo(ctx context.Context, cloneURL, ref, dest string) (string, error) {
	if a.gitCloneSkillRepo != nil {
		return a.gitCloneSkillRepo(ctx, cloneURL, ref, dest)
	}
	return defaultCloneGitSkillRepo(ctx, cloneURL, ref, dest)
}

type skillGitImporter struct{ a *App }

func (q skillGitImporter) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m := &apppb.ImportGitSkills{}
	if err := proto.Unmarshal(args, m); err != nil {
		return nil, invalid("malformed payload")
	}
	spec, err := parseGitSkillSource(m.GetRepo(), m.GetRef(), m.GetSubpath())
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "vandra-skill-git-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	commit, err := q.a.cloneSkillRepo(ctx, spec.cloneURL, spec.ref, tmp)
	if err != nil {
		return nil, &state.Rejection{Code: "unavailable", Message: err.Error()}
	}
	found, err := findSkillsInRepo(tmp, spec.subpath, m.GetSkillNames())
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, invalid("no SKILL.md found in repository")
	}

	now := time.Now().UnixMilli()
	var saved []*apppb.Skill
	err = q.a.srv.Update(ctx, func(tx state.Tx) error {
		existing, err := listAllSkills(tx)
		if err != nil {
			return err
		}
		byName := map[string]*apppb.Skill{}
		for _, s := range existing {
			byName[s.GetName()] = s
		}
		for _, f := range found {
			var existingID string
			var note string
			enabled := m.GetEnabled()
			if prev := byName[f.name]; prev != nil {
				if !sameGitSkillSource(prev, spec.displayRepo, f.subpath) && !m.GetReplaceExisting() {
					return &state.Rejection{Code: "conflict", Message: "a skill named " + f.name + " already exists from another source"}
				}
				existingID = prev.GetId()
				if sameGitSkillSource(prev, spec.displayRepo, f.subpath) {
					note = prev.GetNote()
				}
			}
			s, err := q.a.saveSkillTx(tx, &apppb.SaveSkill{
				Id:          existingID,
				Name:        f.name,
				Description: f.desc,
				Content:     f.content,
				Files:       f.files,
				Enabled:     enabled,
				Agents:      m.GetAgents(),
				Local:       m.GetLocal(),
				Note:        note,
				Source: &apppb.SkillSource{
					Kind:     "git",
					Repo:     spec.displayRepo,
					Ref:      spec.ref,
					Subpath:  f.subpath,
					Commit:   commit,
					SyncedMs: now,
				},
			})
			if err != nil {
				return err
			}
			saved = append(saved, s)
			byName[s.GetName()] = s
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	q.a.reconcileSkills(ctx)
	return proto.Marshal(&apppb.ImportedGitSkills{Skills: saved, Commit: commit})
}

type skillGitSyncer struct{ a *App }

func (q skillGitSyncer) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m := &apppb.SyncGitSkill{}
	if err := proto.Unmarshal(args, m); err != nil {
		return nil, invalid("malformed payload")
	}
	id := strings.TrimSpace(m.GetId())
	if !validID(id) {
		return nil, invalid("skill id must be 26 lowercase base32 characters")
	}
	var current *apppb.Skill
	if err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		s, ok, err := loadSkill(tx, id)
		if err != nil {
			return err
		}
		if !ok {
			return &state.Rejection{Code: "not_found", Message: "skill not found"}
		}
		current = s
		return nil
	}); err != nil {
		return nil, err
	}
	src := current.GetSource()
	if src == nil || src.GetKind() != "git" || src.GetRepo() == "" {
		return nil, invalid("skill is not linked to a Git repository")
	}
	spec, err := parseGitSkillSource(src.GetRepo(), src.GetRef(), src.GetSubpath())
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "vandra-skill-sync-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	commit, err := q.a.cloneSkillRepo(ctx, spec.cloneURL, spec.ref, tmp)
	if err != nil {
		return nil, &state.Rejection{Code: "unavailable", Message: err.Error()}
	}
	found, err := findSkillsInRepo(tmp, spec.subpath, []string{current.GetName()})
	if err != nil {
		return nil, err
	}
	if len(found) == 0 && spec.subpath != "" {
		found, err = findSkillsInRepo(tmp, spec.subpath, nil)
		if err != nil {
			return nil, err
		}
	}
	var match *foundGitSkill
	for i := range found {
		if found[i].name == current.GetName() || len(found) == 1 {
			match = &found[i]
			break
		}
	}
	if match == nil {
		return nil, &state.Rejection{Code: "not_found", Message: "skill no longer found in repository"}
	}
	nextHash := computeSkillHash(match.content, match.files)
	updated := nextHash != current.GetContentHash() || (commit != "" && commit != src.GetCommit())
	var saved *apppb.Skill
	err = q.a.srv.Update(ctx, func(tx state.Tx) error {
		fresh, ok, err := loadSkill(tx, current.GetId())
		if err != nil {
			return err
		}
		if !ok {
			return &state.Rejection{Code: "not_found", Message: "skill was deleted during sync"}
		}
		if fresh.GetUpdatedMs() != current.GetUpdatedMs() || fresh.GetLocal() != current.GetLocal() {
			return &state.Rejection{Code: "conflict", Message: "skill changed during sync; retry"}
		}
		saved, err = q.a.saveSkillTx(tx, &apppb.SaveSkill{
			Id:          fresh.GetId(),
			Name:        fresh.GetName(),
			Description: match.desc,
			Content:     match.content,
			Files:       match.files,
			Enabled:     fresh.GetEnabled(),
			Agents:      fresh.GetAgents(),
			Local:       fresh.GetLocal(),
			Note:        fresh.GetNote(),
			Source: &apppb.SkillSource{
				Kind:     "git",
				Repo:     spec.displayRepo,
				Ref:      spec.ref,
				Subpath:  match.subpath,
				Commit:   commit,
				SyncedMs: time.Now().UnixMilli(),
			},
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	q.a.reconcileSkills(ctx)
	return proto.Marshal(&apppb.SyncedGitSkill{Skill: saved, Updated: updated})
}
