package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"google.golang.org/protobuf/proto"
)

func (f *fixture) project(path string) *apppb.Project {
	f.t.Helper()
	b, ok := f.rows(projects)[path]
	if !ok {
		f.t.Fatalf("no project %s", path)
	}
	p := &apppb.Project{}
	if err := proto.Unmarshal(b, p); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func TestProjectAddTouchesAndShowsRemoved(t *testing.T) {
	f := newFixture(t)
	dir := realDir(t.TempDir())
	f.must("project.add", &apppb.AddProject{Path: dir})
	first := f.project(dir)
	if first.GetPath() != dir || first.GetAddedMs() == 0 || first.GetHidden() {
		t.Fatalf("project = %v", first)
	}
	// Re-adding touches the row rather than counting it again.
	for range 3 {
		f.must("project.add", &apppb.AddProject{Path: dir})
	}
	if got := f.project(dir).GetAddedMs(); got < first.GetAddedMs() {
		t.Fatalf("added_ms went from %d to %d", first.GetAddedMs(), got)
	}
	f.must("project.remove", &apppb.RemoveProject{Path: dir})
	removed := f.project(dir)
	if !removed.GetHidden() || removed.GetAddedMs() < first.GetAddedMs() {
		t.Fatalf("removed project = %v", removed)
	}
	f.must("project.add", &apppb.AddProject{Path: dir})
	shown := f.project(dir)
	if shown.GetHidden() || shown.GetAddedMs() < removed.GetAddedMs() {
		t.Fatalf("re-added project = %v", shown)
	}
	if len(f.rows(projects)) != 1 || string(f.rows(projectCount)[projectCountID]) != "1" {
		t.Fatal("re-adding changed the project count")
	}
}

// A project's directory renamed and linked from its old name is removed
// as listed, under its old name, not as the one the link leads to.
func TestProjectRemovedThroughALinkIsTheOneListed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need privileges on Windows")
	}
	f := newFixture(t)
	root := realDir(t.TempDir())
	old, renamed := filepath.Join(root, "old"), filepath.Join(root, "renamed")
	if err := os.Mkdir(renamed, 0o700); err != nil {
		t.Fatal(err)
	}
	f.must("project.add", &apppb.AddProject{Path: renamed})
	if err := os.Symlink(renamed, old); err != nil {
		t.Fatal(err)
	}
	f.must("project.remove", &apppb.RemoveProject{Path: old})
	if !f.project(old).GetHidden() {
		t.Fatal("the listed project stays")
	}
	if f.project(renamed).GetHidden() {
		t.Fatal("the project the link leads to went")
	}
}

func TestProjectRemoveUnknownDirectory(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(t.TempDir(), "missing")
	for range 2 {
		f.must("project.remove", &apppb.RemoveProject{Path: path})
		p := f.project(path)
		if p.GetPath() != path || !p.GetHidden() || p.GetAddedMs() == 0 {
			t.Fatalf("removed project = %v", p)
		}
	}
	if len(f.rows(projects)) != 1 || string(f.rows(projectCount)[projectCountID]) != "1" {
		t.Fatal("removal did not count the new row once")
	}
}

func TestProjectRemoveRejectsInvalidPaths(t *testing.T) {
	f := newFixture(t)
	dir := t.TempDir()
	for _, path := range []string{
		"",
		"relative/dir",
		dir + string(filepath.Separator),
		dir + string(filepath.Separator) + "." + string(filepath.Separator) + "x",
		filepath.Join(dir, strings.Repeat("d", 257-len(dir)-1)),
		filepath.Join(dir, strings.Repeat("é", 128)),
	} {
		f.reject("invalid", "project.remove", &apppb.RemoveProject{Path: path})
	}
	if len(f.rows(projects)) != 0 || len(f.rows(projectCount)) != 0 {
		t.Fatal("rejected removal kept a project or count")
	}
}

func TestProjectAddRejectsWhatIsNotADirectory(t *testing.T) {
	f := newFixture(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "file.txt")
	writeFiles(t, dir, "file.txt")
	for _, path := range []string{
		"",
		"relative/dir",
		dir + string(filepath.Separator),
		filepath.Join(dir, "missing"),
		file,
		dir + string(filepath.Separator) + "." + string(filepath.Separator) + "x",
		filepath.Join(dir, strings.Repeat("d", 300)),
	} {
		f.reject("invalid", "project.add", &apppb.AddProject{Path: path})
	}
	if len(f.rows(projects)) != 0 {
		t.Fatal("rejected add kept a project")
	}
}

func TestProjectLimit(t *testing.T) {
	f := newFixture(t)
	// As listed: a removed one is as the sidebar has it.
	root := realDir(t.TempDir())
	dirs := make([]string, maxProjects+1)
	for i := range dirs {
		dirs[i] = filepath.Join(root, strconv.Itoa(i))
		if err := os.Mkdir(dirs[i], 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range dirs[:maxProjects] {
		f.must("project.add", &apppb.AddProject{Path: d})
	}
	f.reject("limit", "project.add", &apppb.AddProject{Path: dirs[maxProjects]})
	f.reject("limit", "projects.arrange", &apppb.ArrangeProjects{Projects: []*apppb.ProjectPlace{{Path: dirs[maxProjects], Rank: 1}}})
	// Touching one already added is not past the limit.
	f.must("project.add", &apppb.AddProject{Path: dirs[0]})
	f.must("project.remove", &apppb.RemoveProject{Path: dirs[0]})
	f.reject("limit", "project.remove", &apppb.RemoveProject{Path: dirs[maxProjects]})
	f.must("project.remove", &apppb.RemoveProject{Path: dirs[0]})
	f.must("project.add", &apppb.AddProject{Path: dirs[0]})
	f.reject("limit", "project.add", &apppb.AddProject{Path: dirs[maxProjects]})
	if string(f.rows(projectCount)[projectCountID]) != strconv.Itoa(maxProjects) {
		t.Fatal("removal changed the project count at the limit")
	}
	if n := len(f.rows(projects)); n != maxProjects {
		t.Fatalf("%d projects, want %d", n, maxProjects)
	}
}

func TestCleanAbs(t *testing.T) {
	cases := []struct {
		path string
		ok   bool
	}{
		{"", false},
		{"a", false},
		{"a/b", false},
		{".", false},
		{"..", false},
	}
	if runtime.GOOS == "windows" {
		cases = append(cases, []struct {
			path string
			ok   bool
		}{
			{`C:\`, true},
			{`C:\Users\fixture`, true},
			{`\\host\share\dir`, true},
			{`C:`, false},
			{`C:dir`, false},
			{`\dir`, false},
			{`/dir`, false},
			{`C:\Users\`, false},
			{`C:\Users\..\fixture`, false},
			{`C:/Users/fixture`, false},
		}...)
	} else {
		cases = append(cases, []struct {
			path string
			ok   bool
		}{
			{"/", true},
			{"/home/fixture", true},
			{"/home/fixture/", false},
			{"//home", false},
			{"/home/./fixture", false},
			{"/home/../fixture", false},
			{"/home/fixture/..", false},
			{`C:\Users`, false},
			{"/" + strings.Repeat("d", maxPath), false},
			{"/bad\xff", false},
		}...)
	}
	for _, c := range cases {
		if got := cleanAbs(c.path); got != c.ok {
			t.Errorf("cleanAbs(%q) = %v, want %v", c.path, got, c.ok)
		}
	}
}

func TestProjectsAreDurable(t *testing.T) {
	for _, c := range []string{projects, projectCount} {
		for _, v := range Volatile {
			if strings.HasPrefix(c, v) {
				t.Errorf("%s is kept as volatile under %s", c, v)
			}
		}
	}
}

// A directory reached through a link is one project, under the name its
// agents record it by, however it was added.
func TestProjectThroughALinkIsOne(t *testing.T) {
	f := newFixture(t)
	real := realDir(t.TempDir())
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	f.must("project.add", &apppb.AddProject{Path: link})
	f.must("project.add", &apppb.AddProject{Path: real})
	rows := f.rows(projects)
	if _, ok := rows[real]; !ok || len(rows) != 1 {
		t.Fatalf("projects %v, want only %s", rows, real)
	}
	f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Cwd: link})
	if got := f.session(sid).GetCwd(); got != real {
		t.Fatalf("session cwd %s, want %s", got, real)
	}
}

// A worktree added as a project holds what runs in it, those started
// before too, rather than its main checkout; removed, it gives them back.
func TestAWorktreeAddedAsAProjectIsItsOwn(t *testing.T) {
	f := newFixture(t)
	root := realDir(t.TempDir())
	main := filepath.Join(root, "repo")
	wt := filepath.Join(root, "other")
	if err := os.MkdirAll(filepath.Join(main, ".git", "worktrees", "other"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wt, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(main, ".git", "worktrees", "other")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, after := uri.NewID().String(), uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: before, Agent: "gate", Cwd: wt})
	if c := f.session(before).GetCheckout(); c != main {
		t.Fatalf("checkout %q, want the main %q", c, main)
	}
	f.must("project.add", &apppb.AddProject{Path: wt})
	f.waitSession(before, func(s *apppb.Session) bool { return s.GetCheckout() == "" })
	f.must("session.create", &apppb.CreateSession{Id: after, Agent: "gate", Cwd: wt})
	if c := f.session(after).GetCheckout(); c != "" {
		t.Fatalf("started in its own project, checkout %q", c)
	}
	// Adding the main checkout leaves the worktree its own.
	f.must("project.add", &apppb.AddProject{Path: main})
	f.must("project.remove", &apppb.RemoveProject{Path: wt})
	for _, id := range []string{before, after} {
		f.waitSession(id, func(s *apppb.Session) bool { return s.GetCheckout() == main })
	}
}
