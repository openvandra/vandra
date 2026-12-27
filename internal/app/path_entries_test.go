package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Every request that takes a path to read is held to the same rules.

func guardLink(t testing.TB, target, link string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return link
}

func TestPathGuardShow(t *testing.T) {
	a := guardApp(t, `{"paths":["~/vault"]}`)
	a.Uploads = t.TempDir()
	work := filepath.Join(a.Home, "work")
	key := guardWrite(t, a.Home, ".ssh/id_example", "private fixture")
	for _, path := range []string{
		key,
		"../.ssh/id_example",
		guardWrite(t, a.StateDir, "identity.key", "private fixture"),
		guardWrite(t, a.Home, "vault/notes", "private fixture"),
		guardLink(t, key, filepath.Join(work, "alias")),
		filepath.Join(a.Home, ".ssh", "missing"),
	} {
		if at, _, err := a.showFile(t.Context(), work, path); rejectionCode(err) != "forbidden" {
			t.Errorf("show %q: %v, %v", path, at, err)
		}
	}
	if kept, _ := os.ReadDir(a.Uploads); len(kept) != 0 {
		t.Errorf("a refused file was kept: %v", kept)
	}
	guardWrite(t, work, "report.txt", "ok")
	if at, _, err := a.showFile(t.Context(), work, "report.txt"); err != nil || at.GetSize() != 2 {
		t.Errorf("show an ordinary file: %v, %v", at, err)
	}
	if _, _, err := a.showFile(t.Context(), work, "missing.txt"); rejectionCode(err) != "invalid" || !strings.Contains(err.Error(), "missing.txt") {
		t.Errorf("show a missing file: %v", err)
	}
}

// The pictures an agent takes of pages are its to show; what else the
// browser keeps is not.
func TestPathGuardShowsScreenshots(t *testing.T) {
	a := guardApp(t, "")
	a.Uploads = t.TempDir()
	a.Browser = filepath.Join(a.StateDir, "browser")
	if _, _, err := a.showFile(t.Context(), "", guardWrite(t, a.Browser, "shots/page-1.jpg", "ok")); err != nil {
		t.Errorf("a screenshot: %v", err)
	}
	cookies := guardWrite(t, a.Browser, "profile/Cookies", "private fixture")
	if _, _, err := a.showFile(t.Context(), "", cookies); rejectionCode(err) != "forbidden" {
		t.Errorf("the browser's profile: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(a.Browser, "shots")); err != nil {
		t.Fatal(err)
	}
	guardLink(t, filepath.Dir(cookies), filepath.Join(a.Browser, "shots"))
	if _, _, err := a.showFile(t.Context(), "", filepath.Join(a.Browser, "shots", "Cookies")); rejectionCode(err) != "forbidden" {
		t.Errorf("a link in the screenshots' place: %v", err)
	}
}

// A file kept by reference is read long after it is shown: what became
// private meanwhile is not.
func TestPathGuardShownReference(t *testing.T) {
	a := guardApp(t, `{"prefixes":["~/key-"]}`)
	a.Uploads = t.TempDir()
	u := a.up()
	u.limit = 1 << 20
	show := func(name string) string {
		blob, _, err := u.show(t.Context(), guardWrite(t, a.Home, name, strings.Repeat("x", 1<<19)))
		id, ok := strings.CutPrefix(blob, refPrefix)
		if err != nil || !ok {
			t.Fatalf("shown as %q: %v", blob, err)
		}
		return id
	}
	prepared, pending := show("one"), show("two")
	if err := u.prepareRef(t.Context(), prepared, func(uint64) {}); err != nil {
		t.Fatal(err)
	}
	r, ok, err := u.openRef(t.Context(), prepared)
	if err != nil || !ok {
		t.Fatalf("before: %v", err)
	}
	_ = r.Close()
	guardLink(t, filepath.Join(a.Home, "one"), filepath.Join(a.Home, "key-one"))
	guardLink(t, filepath.Join(a.Home, "two"), filepath.Join(a.Home, "key-two"))
	if r, _, err := u.openRef(t.Context(), prepared); rejectionCode(err) != "forbidden" {
		if r != nil {
			_ = r.Close()
		}
		t.Errorf("open: %v", err)
	}
	if err := u.prepareRef(t.Context(), pending, func(uint64) {}); rejectionCode(err) != "forbidden" {
		t.Errorf("prepare: %v", err)
	}
}

func TestPathGuardDirectories(t *testing.T) {
	a := guardApp(t, "")
	a.Scratch = filepath.Join(a.StateDir, "scratch")
	guardWrite(t, a.Home, ".aws/sso/cache", "private fixture")
	guardWrite(t, a.Home, "work/src/main", "ok")
	guardWrite(t, a.Scratch, "one/notes", "ok")
	guardLink(t, filepath.Join(a.Home, ".aws"), filepath.Join(a.Home, "work", "alias"))
	guardLink(t, filepath.Join(a.Home, "work"), filepath.Join(a.Home, "current"))
	for _, tc := range []struct {
		path string
		want []string
	}{
		{a.Home, []string{"current", "work"}},
		{filepath.Join(a.Home, "work"), []string{"src"}},
		{a.Scratch, []string{"one"}},
	} {
		if got := dirNames(mustDirs(t, a, &apppb.ListDirectories{Path: tc.path, Hidden: true})); !slices.Equal(got, tc.want) {
			t.Errorf("directories in %s: %v, want %v", tc.path, got, tc.want)
		}
	}
	for _, rel := range []string{".aws", ".aws/sso", ".aws/missing", "state", "work/alias"} {
		if out, err := queryDirs(a, &apppb.ListDirectories{Path: filepath.Join(a.Home, rel)}); rejectionCode(err) != "forbidden" {
			t.Errorf("directories in %s: %v, %v", rel, out, err)
		}
	}
}

func TestPathGuardFoundFiles(t *testing.T) {
	for _, git := range []bool{false, true} {
		t.Run(map[bool]string{false: "walk", true: "git"}[git], func(t *testing.T) {
			a := guardApp(t, `{"prefixes":["~/key-"]}`)
			vault := filepath.Dir(guardWrite(t, a.Home, "vault/deep/notes", "private fixture"))
			guardLink(t, vault, filepath.Join(a.Home, "key-current"))
			for _, name := range []string{".ssh/id_example", ".ssh/deep/id_example", ".netrc", ".zsh_history", "state/identity.key"} {
				guardWrite(t, a.Home, name, "private fixture")
			}
			guardWrite(t, a.Home, "work/readme", "ok")
			guardWrite(t, a.Home, "notes", "ok")
			if git {
				filesGit(t, a.Home, "init")
			}
			got := filePaths(queryFiles(t, a, &apppb.FindFiles{Cwd: a.Home}).GetFiles())
			slices.Sort(got)
			if want := []string{"notes", "work/readme"}; !slices.Equal(got, want) {
				t.Errorf("found %v, want %v", got, want)
			}
			for _, rel := range []string{".ssh", ".ssh/deep", ".ssh/missing", "vault/deep"} {
				args, err := proto.Marshal(&apppb.FindFiles{Cwd: filepath.Join(a.Home, rel)})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := (filer{a}).Query(t.Context(), keywire.Peer{}, args); rejectionCode(err) != "forbidden" {
					t.Errorf("find in %s: %v", rel, err)
				}
			}
		})
	}
}

func TestPathGuardChanges(t *testing.T) {
	a := guardApp(t, `{"paths":["~/Vault [1]"],"prefixes":["~/key*"]}`)
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(app *App) { app.Home, app.StateDir = a.Home, a.StateDir })
	filesGit(t, a.Home, "init", "-b", "main")
	private := []string{".ssh/config", "Vault [1]/notes", "key*one", ".zsh_history", "gone/.keep", ".netrc"}
	ordinary := []string{"notes", "vault 1/notes", "keyone", "work/file"}
	for _, name := range slices.Concat(private, ordinary) {
		guardWrite(t, a.Home, name, "before\n")
	}
	filesGit(t, a.Home, "add", ".")
	filesGit(t, a.Home, "commit", "-m", "test: base")
	for _, name := range private {
		guardWrite(t, a.Home, name, "private fixture\n")
	}
	for _, name := range ordinary {
		guardWrite(t, a.Home, name, "ordinary fixture\n")
	}
	guardWrite(t, a.Home, ".ssh/id_example", "private fixture\n")
	if err := os.Remove(filepath.Join(a.Home, ".netrc")); err != nil {
		t.Fatal(err)
	}
	// Nothing names these as private but what they are.
	guardLink(t, filepath.Join(a.Home, "gone"), filepath.Join(a.Home, "key*gone"))
	if err := os.Link(filepath.Join(a.Home, ".ssh", "id_example"), filepath.Join(a.Home, "work", "copy")); err != nil {
		t.Fatal(err)
	}
	query := func(id, cwd string) (*apppb.Changes, error) {
		t.Helper()
		f.must("session.create", &apppb.CreateSession{Id: id, Agent: "gate", Cwd: cwd})
		args, err := proto.Marshal(&apppb.ListChanges{SessionId: id, Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED})
		if err != nil {
			t.Fatal(err)
		}
		b, err := (changeLister{f.app}).Query(t.Context(), keywire.Peer{Role: keywire.RoleMember}, args)
		if err != nil {
			return nil, err
		}
		out := &apppb.Changes{}
		return out, proto.Unmarshal(b, out)
	}
	out, err := query(sidA, filepath.Join(a.Home, "work"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, file := range out.GetFiles() {
		got = append(got, file.GetPath())
	}
	if want := []string{"keyone", "notes", "vault 1/notes", "work/file"}; !slices.Equal(got, want) {
		t.Errorf("changed files %q, want %q", got, want)
	}
	if strings.Contains(out.GetDiff(), "private fixture") || strings.Contains(out.GetDiff(), "netrc") || strings.Count(out.GetDiff(), "+ordinary fixture") != len(ordinary) {
		t.Errorf("diff:\n%s", out.GetDiff())
	}

	// A repository whose files are elsewhere by its own configuration.
	hostile := filepath.Join(a.Home, "hostile")
	if err := os.Mkdir(hostile, 0o700); err != nil {
		t.Fatal(err)
	}
	filesGit(t, hostile, "init", "-b", "main")
	filesGit(t, hostile, "config", "core.worktree", filepath.Join(a.Home, ".ssh"))
	if out, err := query(sidB, hostile); err == nil && (len(out.GetFiles()) != 0 || out.GetDiff() != "") {
		t.Errorf("changes in a private directory: %v", out)
	}
}

func TestPathGuardMedia(t *testing.T) {
	a := guardApp(t, "")
	bs := newBrowsing(a)
	page := &tab{bs: bs, row: &apppb.BrowserTab{Id: "page"}}
	bs.tabs["page"] = page
	play := func(path string) error {
		args, err := proto.Marshal(&apppb.BrowserMediaRequest{Tab: "page", Microphone: path})
		if err != nil {
			t.Fatal(err)
		}
		_, err = (browserMediar{bs}).Query(t.Context(), keywire.Peer{Role: keywire.RoleMember}, args)
		return err
	}
	for _, path := range []string{guardWrite(t, a.Home, ".ssh/id_example", "private fixture"), filepath.Join(a.Home, ".ssh", "missing")} {
		if err := play(path); rejectionCode(err) != "forbidden" || page.media.files[0] != nil {
			t.Errorf("play %s: %v", path, err)
		}
	}
	if err := play(guardWrite(t, a.Home, "voice.wav", "ok")); err != nil || page.media.files[0] == nil {
		t.Errorf("play an ordinary file: %v", err)
	}
}
