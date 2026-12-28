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

func TestToolLinksRefresh(t *testing.T) {
	home := t.TempDir()
	agent := &Agent{realHome: home, dir: t.TempDir()}
	id := uri.NewID().String()
	prepare := func() string {
		t.Helper()
		_, isolated, _, _, err := agent.prepareAccountHome(id, false)
		if err != nil {
			t.Fatal(err)
		}
		return isolated
	}
	isolated := prepare()
	writeHomeFile(t, isolated, ".config/owned/local", "private")
	writeHomeFile(t, home, ".config/owned/global", "shared")
	files := []string{".customrc", ".vendor/profile", ".config/tool/settings", ".config/tool.conf", ".local/bin/tool"}
	for _, name := range files {
		writeHomeFile(t, home, name, name)
	}
	if err := os.Symlink(".customrc", filepath.Join(home, ".alias")); err != nil {
		t.Fatal(err)
	}
	prepare()
	for _, name := range files {
		if data, err := os.ReadFile(filepath.Join(isolated, name)); err != nil || string(data) != name {
			t.Errorf("new tool %s: %q, %v", name, data, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(isolated, ".alias")); err != nil || string(data) != ".customrc" {
		t.Fatalf("source symlink: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(isolated, ".config/owned/local")); err != nil || string(data) != "private" {
		t.Fatalf("local directory replaced: %q, %v", data, err)
	}
	removed := t.TempDir()
	for _, name := range []string{".customrc", ".config"} {
		if err := os.Rename(filepath.Join(home, name), filepath.Join(removed, name)); err != nil {
			t.Fatal(err)
		}
	}
	prepare()
	for _, name := range []string{".customrc", ".alias", ".config/tool", ".config/tool.conf"} {
		if _, err := os.Lstat(filepath.Join(isolated, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stale link %s: %v", name, err)
		}
	}
}

func TestToolLinksKeepLoginsPrivate(t *testing.T) {
	home := t.TempDir()
	plugin := filepath.Join(home, ".custom-store", "plugin")
	if err := os.MkdirAll(plugin, 0o700); err != nil {
		t.Fatal(err)
	}
	private := []string{
		".antigravity", ".agy", ".cache", ".Trash", ".local/share", ".local/state",
		".config/Antigravity", ".config/agy", ".config/gemini", ".config/gcloud", ".config/google-auth", ".config/vandra",
	}
	for _, name := range private {
		writeHomeFile(t, home, name+"/sentinel", "default")
	}
	shared := writeHomeFile(t, home, ".config/custom/profile", "shared")
	defaultToken := writeSyntheticToken(t, home, "default@example.com", "default")
	if err := os.Symlink(defaultToken, filepath.Join(home, ".config/alias")); err != nil {
		t.Fatal(err)
	}
	agent, _ := newTestAgent(t, plugin, home, fakeOptions(t, googleTier), fakeCLIConfig{})
	first, second := uri.NewID().String(), uri.NewID().String()
	_, firstHome, _, _, err := agent.prepareAccountHome(first, false)
	if err != nil {
		t.Fatal(err)
	}
	firstToken := writeSyntheticToken(t, firstHome, "first@example.com", "first")
	if err := os.Symlink(firstHome, filepath.Join(home, ".other-account")); err != nil {
		t.Fatal(err)
	}
	_, secondHome, _, _, err := agent.prepareAccountHome(second, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range append(private, ".custom-store", ".other-account", ".config/alias", ".gemini/antigravity-cli/"+oauthTokenFile) {
		if _, err := os.Lstat(filepath.Join(secondHome, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("private entry %s exposed: %v", name, err)
		}
	}
	secondToken := writeSyntheticToken(t, secondHome, "second@example.com", "second")
	if err := os.Remove(secondToken); err != nil {
		t.Fatal(err)
	}
	if result, err := agent.AccountProbe(ctx(t), second, false); err != nil || !result.GetSignedOut() {
		t.Fatalf("signed-out probe: %v, %v", result, err)
	}
	if err := agent.AccountDelete(ctx(t), second); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{defaultToken: "default@example.com", firstToken: "first@example.com", shared: "shared"} {
		if data, err := os.ReadFile(path); err != nil || !strings.Contains(string(data), want) {
			t.Errorf("deletion damaged %s: %q, %v", path, data, err)
		}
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
	hooksPath = ~/.hooks
[includeIf "gitdir:**/work/repo/"]
	path = ~/.profiles/work
[includeIf "gitdir:~/work/"]
	path = ~/.profiles/home
`)
	writeHomeFile(t, home, ".profiles/work", "[user]\nname = Example\n")
	writeHomeFile(t, home, ".profiles/home", "[user]\nemail = work@example.com\n")
	writeHomeFile(t, home, ".config/git/config", "[init]\ndefaultBranch = main\n")
	writeHomeFile(t, home, ".hooks/sentinel", "hook")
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
