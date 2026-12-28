//go:build linux || darwin

package agyacp

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/uri"
)

func writeHomeFile(t *testing.T, home, name, contents string) string {
	t.Helper()
	path := filepath.Join(home, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSharedHomeLifecycle(t *testing.T) {
	home, plugin := t.TempDir(), t.TempDir()
	agent, _ := newTestAgent(t, plugin, home, fakeOptions(t, googleTier), fakeCLIConfig{})
	id := uri.NewID().String()
	prepare := func() string {
		t.Helper()
		_, isolated, _, _, err := agent.prepareAccountHome(id, false)
		if err != nil {
			t.Fatal(err)
		}
		return isolated
	}
	for _, name := range []string{".mytool/profile", ".config/dev/settings", ".owned", ".existing", ".replaced", ".gitconfig", ".zshenv", ".history"} {
		writeHomeFile(t, home, name, "original")
	}
	isolated := prepare()
	missing := func(names ...string) {
		t.Helper()
		for _, name := range names {
			if _, err := os.Lstat(filepath.Join(isolated, name)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("unexpected entry %s: %v", name, err)
			}
		}
	}
	missing(".mytool", ".config/dev", ".zshenv", ".history")
	writeHomeFile(t, isolated, ".owned", "local")
	if err := os.Symlink(filepath.Join(home, ".existing"), filepath.Join(isolated, ".existing")); err != nil {
		t.Fatal(err)
	}
	list := writeHomeFile(t, plugin, "shared-home", "# tools\n.mytool\n.config/dev\r\n.owned\n.existing\n.replaced\n.gitconfig\n.later\n.mytool\n")
	prepare()
	missing(".later", ".zshenv", ".history")
	writeHomeFile(t, home, ".later", "new")
	prepare()
	for _, name := range []string{".mytool", ".config/dev", ".later", ".replaced"} {
		if got, err := os.Readlink(filepath.Join(isolated, name)); err != nil || got != filepath.Join(home, name) {
			t.Fatalf("%s: %q, %v", name, got, err)
		}
	}
	// Keep the old inode alive so the replacement has a distinct identity.
	replaced := filepath.Join(isolated, ".replaced")
	if err := os.Rename(replaced, replaced+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".replaced"), replaced); err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, plugin, "shared-home", ".config/dev\n")
	prepare()
	missing(".mytool", ".later")
	if data, err := os.ReadFile(filepath.Join(isolated, ".config/dev/settings")); err != nil || string(data) != "original" {
		t.Fatalf("retained tool: %q, %v", data, err)
	}
	if err := os.Remove(list); err != nil {
		t.Fatal(err)
	}
	prepare()
	missing(".config/dev")
	for _, name := range []string{".existing", ".replaced", ".gitconfig"} {
		if got, err := os.Readlink(filepath.Join(isolated, name)); err != nil || got != filepath.Join(home, name) {
			t.Errorf("unowned link %s changed: %q, %v", name, got, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(isolated, ".owned")); err != nil || string(data) != "local" {
		t.Errorf("local file changed: %q, %v", data, err)
	}
	writeHomeFile(t, plugin, "shared-home", ".mytool\n")
	prepare()
	if err := agent.AccountDelete(ctx(t), id); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(home, ".mytool/profile")); err != nil || string(data) != "original" {
		t.Fatalf("shared source damaged: %q, %v", data, err)
	}
}

func TestSharedHomeRejectsPrivatePathsAndAliases(t *testing.T) {
	home := t.TempDir()
	plugin := filepath.Join(home, ".node", "data", "agents", "agy-acp")
	agent := &Agent{dir: plugin, realHome: home, cfg: Config{Home: filepath.Join(home, ".settings", "future", "cli")}}
	if err := os.Symlink(".dotfiles/config", filepath.Join(home, ".config")); err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, home, ".dotfiles/config/gcloud/login", "private")
	private := []string{".gemini", ".antigravity-beta", "Library", ".config/Google", ".config/google-auth", ".config/antigravity-cli", ".config/gemini", ".config/vandra", ".settings", ".node/data/other"}
	for _, name := range private {
		writeHomeFile(t, home, name+"/login", "private")
	}
	for name, target := range map[string]string{
		".secret":   ".gemini/login",
		".accounts": ".node/data/agents/agy-acp/accounts",
		".sibling":  ".node/data/other",
		".gcloud":   ".config/gcloud/login",
		".google":   ".config/google-auth",
		".library":  "Library/login",
		".loop":     ".loop",
		".allowed":  "tools/profile",
	} {
		if err := os.Symlink(target, filepath.Join(home, name)); err != nil {
			t.Fatal(err)
		}
	}
	writeHomeFile(t, home, "tools/profile", "public")
	writeHomeFile(t, home, ".config/custom", "public")
	bad := []string{"", ".", "..", "../escape", "/absolute", ".config", ".config/..", ".config/", ".config//nested", ".config/tool/deep", "tools/profile", "bad\x00entry"}
	for _, name := range bad {
		if sharedHomeName(name) {
			t.Errorf("accepted %q", name)
		}
	}
	denied := append(private, ".config/gcloud", ".dotfiles", ".secret", ".accounts", ".sibling", ".gcloud", ".google", ".library", ".loop", ".node")
	writeHomeFile(t, plugin, "shared-home", strings.Join(bad, "\n")+"\n"+strings.Join(denied, "\n")+"\n.allowed\n.config/custom")
	id := uri.NewID().String()
	_, isolated, _, _, err := agent.prepareAccountHome(id, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range append(denied, ".config") {
		info, err := os.Lstat(filepath.Join(isolated, name))
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			t.Errorf("private entry %s linked", name)
		}
	}
	for _, name := range []string{".allowed", ".config/custom"} {
		if data, err := os.ReadFile(filepath.Join(isolated, name)); err != nil || string(data) != "public" {
			t.Errorf("valid entry %s after invalid lines: %q, %v", name, data, err)
		}
	}
	if err := os.Rename(filepath.Join(home, ".secret"), filepath.Join(home, ".allowed")); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := agent.prepareAccountHome(id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(isolated, ".allowed")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retargeted link still exposes the default login: %v", err)
	}
}

func TestLinuxAccountSkipsUnreadableSourcesAndWrappers(t *testing.T) {
	home, plugin := t.TempDir(), t.TempDir()
	writeHomeFile(t, home, ".config", "not a directory")
	writeHomeFile(t, home, ".available", "ok")
	writeHomeFile(t, plugin, "shared-home", ".config/unavailable\n.available\n")
	agent, _ := newTestAgent(t, plugin, home, fakeOptions(t, googleTier), fakeCLIConfig{})
	agent.wrapOS = "linux"
	id := uri.NewID().String()
	_, lock, err := agent.runtimeFor(ctx(t), id, true)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseAccount(lock)
	account := filepath.Join(plugin, "accounts", id)
	if _, err := os.Lstat(filepath.Join(account, "bin")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Linux created a wrapper directory: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(account, "home", ".available")); err != nil || string(data) != "ok" {
		t.Fatalf("available tool: %q, %v", data, err)
	}
}

func TestAccountGitDiscovery(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git unavailable")
	}
	repo := filepath.Join(home, "work", "repo")
	writeHomeFile(t, repo, ".git/HEAD", "ref: refs/heads/main\n")
	for _, dir := range []string{"objects", "refs"} {
		if err := os.Mkdir(filepath.Join(repo, ".git", dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeHomeFile(t, home, ".gitconfig", `[core]
	hooksPath = ~/.config/git/hooks
[includeIf "gitdir:**/work/repo/"]
	path = ~/.config/git/work
[includeIf "gitdir:~/work/"]
	path = ~/.config/git/home
`)
	writeHomeFile(t, home, ".config/git/work", "[user]\nname = Example\n")
	writeHomeFile(t, home, ".config/git/home", "[user]\nemail = work@example.com\n")
	writeHomeFile(t, home, ".config/git/config", "[init]\ndefaultBranch = main\n")
	writeHomeFile(t, home, ".config/git/hooks/sentinel", "hook")
	agent := &Agent{realHome: home, dir: t.TempDir(), baseEnv: []string{"PATH=" + filepath.Dir(git), "GIT_CONFIG_NOSYSTEM=1"}}
	_, isolated, _, bin, err := agent.prepareAccountHome(uri.NewID().String(), true)
	if err != nil {
		t.Fatal(err)
	}
	env := agent.accountEnv(isolated, bin)
	if _, present := envLookup(env, "GIT_CONFIG_GLOBAL"); present {
		t.Fatal("Git hooks would see a config override")
	}
	for _, executable := range []string{git, filepath.Join(bin, "git")} {
		get := func(args ...string) string {
			t.Helper()
			cmd := exec.Command(executable, append([]string{"config", "--includes"}, args...)...)
			cmd.Dir, cmd.Env = repo, env
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s %v: %v: %s", executable, args, err, out)
			}
			return strings.TrimSpace(string(out))
		}
		if get("--get", "init.defaultBranch") != "main" || get("--get", "user.name") != "Example" {
			t.Errorf("%s missed XDG config or conditional include", executable)
		}
		hooks := get("--path", "--get", "core.hooksPath")
		if data, err := os.ReadFile(filepath.Join(hooks, "sentinel")); err != nil || string(data) != "hook" {
			t.Errorf("%s missed hooks: %q, %v", executable, data, err)
		}
		if executable != git && get("--get", "user.email") != "work@example.com" {
			t.Error("wrapped git missed the home-relative repository condition")
		}
	}
}
