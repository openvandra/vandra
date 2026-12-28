package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	skillsCol                = "skills"
	skillDeletedCol          = "skill-deleted"
	skillSettingsCol         = "skill-settings"
	skillSettingsID          = "network"
	projectSkillOverridesCol = "project-skill-overrides"

	maxSkillsCount           = 128
	maxSkillNameLen          = 64
	maxSkillDescLen          = 512
	maxSkillNoteLen          = 512
	maxSkillContentBytes     = 256 << 10
	maxSkillFiles            = 32
	maxSkillFilePathLen      = 160
	maxSkillTotalBytes       = 384 << 10
	maxSkillRecordBytes      = 448 << 10
	maxProjectSkillOverrides = 200

	skillListQuery                 = "skill.list"
	skillSaveCommand               = "skill.save"
	skillDeleteCommand             = "skill.delete"
	skillDiscoverQuery             = "skill.discover"
	skillAdoptCommand              = "skill.adopt"
	skillImportGitCommand          = "skill.importGit"
	skillSyncGitCommand            = "skill.syncGit"
	skillStampsQuery               = "skill.stamps"
	skillPullQuery                 = "skill.pull"
	skillChangedQuery              = "skill.changed"
	skillSettingsGetQuery          = "skillSettings.get"
	skillSettingsSaveCommand       = "skillSettings.save"
	skillSettingsSharedQuery       = "skillSettings.shared"
	skillSettingsChangedQuery      = "skillSettings.changed"
	projectSetSkillOverridesCmd    = "project.setSkillOverrides"
	projectListSkillOverridesQuery = "project.listSkillOverrides"
)

var skillNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func syncToAgentsEnabled(s *apppb.SkillSettings) bool {
	if s == nil || s.SyncToAgents == nil {
		return true
	}
	return s.GetSyncToAgents()
}

func printableLine(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func normalizeSkillName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		case unicode.IsSpace(r) || r == '.' || r == '/':
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if len(out) > maxSkillNameLen {
		out = strings.TrimRight(out[:maxSkillNameLen], "-_")
	}
	return out
}

func validSkillName(name string) bool {
	return len(name) > 0 && len(name) <= maxSkillNameLen && skillNameRe.MatchString(name)
}

// parseSkillFrontmatter extracts name and description from YAML frontmatter at
// the top of a SKILL.md document, if present.
func parseSkillFrontmatter(content string) (name, description string) {
	trimmed := strings.TrimPrefix(content, "\ufeff")
	if !strings.HasPrefix(trimmed, "---\n") && !strings.HasPrefix(trimmed, "---\r\n") {
		return "", ""
	}
	rest := trimmed[4:]
	if strings.HasPrefix(trimmed, "---\r\n") {
		rest = trimmed[5:]
	}
	lines := strings.Split(rest, "\n")
	for _, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		if line == "---" || line == "..." {
			break
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		val = strings.Trim(val, `"'`)
		switch key {
		case "name":
			if name == "" {
				name = val
			}
		case "description":
			if description == "" {
				description = val
			}
		}
	}
	return name, description
}

func cleanSkillFilePath(raw string) (string, error) {
	p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if p == "" || len(p) > maxSkillFilePathLen || strings.HasPrefix(p, "/") || !printableLine(p) {
		return "", invalid("invalid skill file path")
	}
	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.EqualFold(cleaned, "SKILL.md") {
		return "", invalid("invalid skill file path")
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".git") {
			return "", invalid("invalid skill file path")
		}
	}
	return cleaned, nil
}

func cleanSkillFiles(in []*apppb.SkillFile, contentBytes int) ([]*apppb.SkillFile, error) {
	if len(in) > maxSkillFiles {
		return nil, invalid("at most 32 bundled files per skill")
	}
	total := contentBytes
	seen := map[string]bool{}
	out := make([]*apppb.SkillFile, 0, len(in))
	for _, f := range in {
		if f == nil {
			continue
		}
		p, err := cleanSkillFilePath(f.GetPath())
		if err != nil {
			return nil, err
		}
		if seen[p] {
			return nil, invalid("duplicate skill file path: " + p)
		}
		if !utf8.ValidString(f.GetContent()) {
			return nil, invalid("skill file must be valid UTF-8")
		}
		total += len(f.GetContent())
		if total > maxSkillTotalBytes {
			return nil, invalid("skill exceeds 384 KiB total size limit")
		}
		seen[p] = true
		out = append(out, &apppb.SkillFile{Path: p, Content: f.GetContent()})
	}
	slices.SortFunc(out, func(x, y *apppb.SkillFile) int {
		return cmp.Compare(x.GetPath(), y.GetPath())
	})
	return out, nil
}

func cleanSkillAgents(in []string) ([]string, error) {
	if len(in) > 32 {
		return nil, invalid("at most 32 agents per skill")
	}
	var out []string
	for _, id := range in {
		id = strings.TrimSpace(id)
		if id == "" || len(id) > 64 || !printableLine(id) {
			return nil, invalid("invalid agent id")
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out, nil
}

func cleanSkillSource(src *apppb.SkillSource) (*apppb.SkillSource, error) {
	if src == nil {
		return nil, nil
	}
	kind := strings.TrimSpace(src.GetKind())
	switch kind {
	case "", "manual", "git", "discovered":
	default:
		return nil, invalid("invalid skill source kind")
	}
	out := &apppb.SkillSource{
		Kind:     kind,
		Repo:     strings.TrimSpace(src.GetRepo()),
		Ref:      strings.TrimSpace(src.GetRef()),
		Subpath:  strings.TrimSpace(src.GetSubpath()),
		Commit:   strings.TrimSpace(src.GetCommit()),
		SyncedMs: src.GetSyncedMs(),
	}
	if len(out.Repo) > 512 || len(out.Ref) > 128 || len(out.Subpath) > 256 || len(out.Commit) > 64 {
		return nil, invalid("skill source field too long")
	}
	if out.SyncedMs < 0 {
		return nil, invalid("malformed sync time")
	}
	return out, nil
}

func computeSkillHash(content string, files []*apppb.SkillFile) string {
	d := sha256.New()
	d.Write([]byte("SKILL.md\x00"))
	d.Write([]byte(content))
	d.Write([]byte{0})
	for _, f := range files {
		d.Write([]byte(f.GetPath()))
		d.Write([]byte{0})
		d.Write([]byte(f.GetContent()))
		d.Write([]byte{0})
	}
	return hex.EncodeToString(d.Sum(nil))
}

func loadSkill(tx state.Tx, id string) (*apppb.Skill, bool, error) {
	b, ok, err := tx.Get(skillsCol, id)
	if err != nil || !ok {
		return nil, false, err
	}
	s := &apppb.Skill{}
	if err := proto.Unmarshal(b, s); err != nil {
		return nil, false, err
	}
	return s, true, nil
}

func listAllSkills(tx state.Tx) ([]*apppb.Skill, error) {
	all, err := ids(tx, skillsCol)
	if err != nil {
		return nil, err
	}
	out := make([]*apppb.Skill, 0, len(all))
	for _, id := range all {
		s, ok, err := loadSkill(tx, id)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(x, y *apppb.Skill) int {
		if c := cmp.Compare(x.GetName(), y.GetName()); c != 0 {
			return c
		}
		return cmp.Compare(x.GetId(), y.GetId())
	})
	return out, nil
}

func (a *App) saveSkillTx(tx state.Tx, m *apppb.SaveSkill) (*apppb.Skill, error) {
	id := strings.TrimSpace(m.GetId())
	if id == "" {
		id = uri.NewID().String()
	} else if !validID(id) {
		return nil, invalid("skill id must be 26 lowercase base32 characters")
	}
	content := m.GetContent()
	if strings.TrimSpace(content) == "" {
		return nil, invalid("skill content is required")
	}
	if len(content) > maxSkillContentBytes || !utf8.ValidString(content) {
		return nil, invalid("skill content must be valid UTF-8 up to 256 KiB")
	}
	fmName, fmDesc := parseSkillFrontmatter(content)
	name := strings.TrimSpace(m.GetName())
	if name == "" && fmName != "" {
		name = normalizeSkillName(fmName)
	}
	if !validSkillName(name) {
		return nil, invalid("skill name must be lowercase letters, digits, hyphens or underscores")
	}
	desc := strings.TrimSpace(m.GetDescription())
	if desc == "" {
		desc = strings.TrimSpace(fmDesc)
	}
	if len(desc) > maxSkillDescLen {
		desc = desc[:maxSkillDescLen]
	}
	if !printableLine(desc) {
		desc = strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return ' '
			}
			return r
		}, desc)
	}
	note := strings.TrimSpace(m.GetNote())
	if len(note) > maxSkillNoteLen || !printableLine(note) {
		return nil, invalid("invalid skill note")
	}
	files, err := cleanSkillFiles(m.GetFiles(), len(content))
	if err != nil {
		return nil, err
	}
	agents, err := cleanSkillAgents(m.GetAgents())
	if err != nil {
		return nil, err
	}
	src, err := cleanSkillSource(m.GetSource())
	if err != nil {
		return nil, err
	}

	existing, err := listAllSkills(tx)
	if err != nil {
		return nil, err
	}
	var prev *apppb.Skill
	for _, s := range existing {
		if s.GetId() == id {
			prev = s
			continue
		}
		if s.GetName() == name {
			return nil, invalid("a skill named " + name + " already exists")
		}
	}
	if prev == nil && len(existing) >= maxSkillsCount {
		return nil, &state.Rejection{Code: "limit", Message: "at most 128 skills may be stored"}
	}
	now := time.Now().UnixMilli()
	if prev != nil && now <= prev.GetUpdatedMs() {
		now = prev.GetUpdatedMs() + 1
	}
	if src == nil && prev != nil {
		src = proto.CloneOf(prev.GetSource())
	}
	if src == nil {
		src = &apppb.SkillSource{Kind: "manual"}
	}
	skill := &apppb.Skill{
		Id:          id,
		Name:        name,
		Description: desc,
		Content:     content,
		Files:       files,
		Enabled:     m.GetEnabled(),
		Agents:      agents,
		Local:       m.GetLocal(),
		Source:      src,
		Note:        note,
		ContentHash: computeSkillHash(content, files),
		UpdatedMs:   now,
	}
	if proto.Size(skill) > maxSkillRecordBytes {
		return nil, invalid("encoded skill exceeds storage size limit")
	}
	all, err := ids(tx, skillsCol)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(all, id) {
		all = append(all, id)
	}
	if err := putMessage(tx, skillsCol, id, skill); err != nil {
		return nil, err
	}
	if err := saveIDs(tx, skillsCol, all); err != nil {
		return nil, err
	}
	// If a previously shared skill becomes local, publish a tombstone so peer
	// Nodes drop their copies while this Node keeps its local copy.
	if prev != nil && !prev.GetLocal() && skill.GetLocal() {
		if err := putSkillTombstone(tx, id, now); err != nil {
			return nil, err
		}
		signal(a.skillsChanged)
	} else if !skill.GetLocal() {
		if err := clearSkillTombstone(tx, id); err != nil {
			return nil, err
		}
		signal(a.skillsChanged)
	}
	signal(a.skillsReconcile)
	return skill, nil
}

type skillSaver struct{ a *App }

func (q skillSaver) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m := &apppb.SaveSkill{}
	if err := proto.Unmarshal(args, m); err != nil {
		return nil, invalid("malformed payload")
	}
	var saved *apppb.Skill
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		saved, err = q.a.saveSkillTx(tx, m)
		return err
	})
	if err != nil {
		return nil, err
	}
	q.a.reconcileSkills(ctx)
	return proto.Marshal(&apppb.SavedSkill{Skill: saved})
}

func (a *App) deleteSkill(tx state.Tx, m *apppb.DeleteSkill) error {
	id := strings.TrimSpace(m.GetId())
	if !validID(id) {
		return invalid("skill id must be 26 lowercase base32 characters")
	}
	prev, ok, err := loadSkill(tx, id)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if err := tx.Delete(skillsCol, id); err != nil {
		return err
	}
	all, err := ids(tx, skillsCol)
	if err != nil {
		return err
	}
	if err := saveIDs(tx, skillsCol, slices.DeleteFunc(all, func(x string) bool { return x == id })); err != nil {
		return err
	}
	if !prev.GetLocal() {
		now := max(time.Now().UnixMilli(), prev.GetUpdatedMs()+1)
		if err := putSkillTombstone(tx, id, now); err != nil {
			return err
		}
		signal(a.skillsChanged)
	}
	signal(a.skillsReconcile)
	return nil
}

func skillCursor(s *apppb.Skill) string {
	return s.GetName() + "\x00" + s.GetId()
}

type skillLister struct{ a *App }

func (q skillLister) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m := &apppb.ListSkills{}
	if proto.Unmarshal(args, m) != nil {
		return nil, invalid("malformed query")
	}
	cursor := m.GetCursor()
	out := &apppb.ListedSkills{}
	budget := state.DefaultLimits().MaxQueryResult - 128
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		list, err := listAllSkills(tx)
		if err != nil {
			return err
		}
		size := 0
		for i, s := range list {
			if cursor != "" && skillCursor(s) <= cursor {
				continue
			}
			n := proto.Size(s) + 16
			if len(out.Skills) > 0 && size+n > budget {
				out.NextCursor = skillCursor(out.Skills[len(out.Skills)-1])
				break
			}
			if n > budget {
				// Skip any legacy oversized record that cannot fit in one response;
				// advance cursor if more follow.
				if i+1 < len(list) {
					out.NextCursor = skillCursor(s)
				}
				continue
			}
			out.Skills = append(out.Skills, s)
			size += n
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

// --- Skill Hub settings ---

func loadSkillSettings(tx state.Tx) (*apppb.SkillSettings, error) {
	s := &apppb.SkillSettings{}
	b, ok, err := tx.Get(skillSettingsCol, skillSettingsID)
	if err != nil || !ok {
		return s, err
	}
	return s, proto.Unmarshal(b, s)
}

func (a *App) saveSkillSettings(tx state.Tx, m *apppb.SaveSkillSettings) error {
	next := proto.CloneOf(m.GetSettings())
	if next == nil {
		next = &apppb.SkillSettings{}
	}
	if next.GetChangedMs() < 0 {
		return invalid("malformed time")
	}
	held, err := loadSkillSettings(tx)
	if err != nil {
		return err
	}
	next.ChangedMs = max(time.Now().UnixMilli(), held.GetChangedMs()+1)
	if err := putMessage(tx, skillSettingsCol, skillSettingsID, next); err != nil {
		return err
	}
	signal(a.skillSettingsChanged)
	signal(a.skillsReconcile)
	return nil
}

type skillSettingsGetter struct{ a *App }

func (q skillSettingsGetter) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.GetSkillSettings{}) != nil {
		return nil, invalid("malformed query")
	}
	var out *apppb.SkillSettings
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		out, err = loadSkillSettings(tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

// --- Per-project skill overrides ---

func cleanSkillIDList(in []string) ([]string, error) {
	if len(in) > maxSkillsCount {
		return nil, invalid("at most 128 skills per project override")
	}
	var out []string
	for _, id := range in {
		id = strings.TrimSpace(id)
		if !validID(id) {
			return nil, invalid("skill id must be 26 lowercase base32 characters")
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out, nil
}

func loadProjectSkillOverride(tx state.Tx, dir string) (*apppb.ProjectSkillOverrides, error) {
	o := &apppb.ProjectSkillOverrides{}
	b, ok, err := tx.Get(projectSkillOverridesCol, dir)
	if err != nil || !ok {
		return o, err
	}
	return o, proto.Unmarshal(b, o)
}

func (a *App) setProjectSkillOverrides(tx state.Tx, m *apppb.SetProjectSkillOverrides) error {
	path := m.GetPath()
	if cleanAbs(path) {
		path = realDir(path)
	}
	if !cleanAbs(path) || len(path) > maxProjectPath {
		return invalid("path must be an absolute, clean path of at most 256 bytes")
	}
	next := proto.CloneOf(m.GetOverrides())
	if next == nil {
		next = &apppb.ProjectSkillOverrides{}
	}
	en, err := cleanSkillIDList(next.GetEnableSkills())
	if err != nil {
		return err
	}
	dis, err := cleanSkillIDList(next.GetDisableSkills())
	if err != nil {
		return err
	}
	for _, id := range en {
		if slices.Contains(dis, id) {
			return invalid("a skill cannot be both enabled and disabled in the same project")
		}
	}
	next.EnableSkills, next.DisableSkills = en, dis
	all, err := ids(tx, projectSkillOverridesCol)
	if err != nil {
		return err
	}
	if len(en) == 0 && len(dis) == 0 {
		if err := tx.Delete(projectSkillOverridesCol, path); err != nil {
			return err
		}
		if err := saveIDs(tx, projectSkillOverridesCol, slices.DeleteFunc(all, func(x string) bool { return x == path })); err != nil {
			return err
		}
		signal(a.skillsReconcile)
		return nil
	}
	if !slices.Contains(all, path) {
		if len(all) >= maxProjectSkillOverrides {
			return &state.Rejection{Code: "limit", Message: "at most 200 projects may hold skill overrides"}
		}
		all = append(all, path)
	}
	next.ChangedMs = time.Now().UnixMilli()
	if err := putMessage(tx, projectSkillOverridesCol, path, next); err != nil {
		return err
	}
	if err := saveIDs(tx, projectSkillOverridesCol, all); err != nil {
		return err
	}
	signal(a.skillsReconcile)
	return nil
}

func projectSkillOverrideFor(tx state.Tx, cwd string) *apppb.ProjectSkillOverrides {
	if cwd == "" {
		return nil
	}
	if cleanAbs(cwd) {
		cwd = realDir(cwd)
	}
	all, err := ids(tx, projectSkillOverridesCol)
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
	o, err := loadProjectSkillOverride(tx, best)
	if err != nil {
		return nil
	}
	return o
}

type projectSkillOverridesLister struct{ a *App }

func (q projectSkillOverridesLister) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.ListProjectSkillOverrides{}) != nil {
		return nil, invalid("malformed query")
	}
	out := &apppb.ListedProjectSkillOverrides{Overrides: map[string]*apppb.ProjectSkillOverrides{}}
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		all, err := ids(tx, projectSkillOverridesCol)
		if err != nil {
			return err
		}
		for _, dir := range all {
			o, err := loadProjectSkillOverride(tx, dir)
			if err != nil {
				return err
			}
			if len(o.GetEnableSkills()) > 0 || len(o.GetDisableSkills()) > 0 {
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

func skillAppliesToAgent(s *apppb.Skill, agentID string) bool {
	if len(s.GetAgents()) == 0 || agentID == "" {
		return true
	}
	return slices.Contains(s.GetAgents(), agentID)
}

// resolvedSkills returns every skill active for a session on agentID in cwd,
// applying per-project overrides for agents that support per-session skill
// delivery.
func (a *App) resolvedSkills(tx state.Tx, agentID, cwd string) []*apppb.Skill {
	all, err := listAllSkills(tx)
	if err != nil || len(all) == 0 {
		return nil
	}
	var override *apppb.ProjectSkillOverrides
	if supportsPerSessionSkillDirs(agentID) {
		override = projectSkillOverrideFor(tx, cwd)
	}
	var out []*apppb.Skill
	for _, s := range all {
		if !skillAppliesToAgent(s, agentID) {
			continue
		}
		enabled := s.GetEnabled()
		if override != nil {
			if slices.Contains(override.GetDisableSkills(), s.GetId()) {
				enabled = false
			} else if slices.Contains(override.GetEnableSkills(), s.GetId()) {
				enabled = true
			}
		}
		if enabled {
			out = append(out, s)
		}
	}
	return out
}
