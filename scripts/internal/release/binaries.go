package release

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
)

// vcs reports whether info was built from commit, unmodified.
func vcs(info *debug.BuildInfo, commit string) bool {
	if info == nil {
		return false
	}
	revision, clean := false, false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			if revision || s.Value != commit {
				return false
			}
			revision = true
		case "vcs.modified":
			if clean || s.Value != "false" {
				return false
			}
			clean = true
		}
	}
	return revision && clean
}

// checkBinary reads the build info of the binary at path in process: the
// file is never run, nor made executable.
func checkBinary(path, commit string) error {
	info, err := buildinfo.ReadFile(path)
	if err != nil || !vcs(info, commit) {
		return fmt.Errorf("invalid VCS stamp in %s", path)
	}
	return nil
}

func checkBinaries(dir, commit string) error {
	tmp, err := os.MkdirTemp("", "release-check-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	const helper = "Vandra.app/Contents/Helpers/vandra"
	// Every Go binary shipped: the Node, and on Windows the app around it,
	// built from the same commit. Member names as 7zz and unzip list them.
	archives := map[string][]string{"Vandra.app.zip": {helper}}
	for _, arch := range []string{"amd64", "arm64"} {
		archives["vandra-linux-"+arch+".tar.gz"] = []string{"vandra"}
		archives["vandra-windows-"+arch+".zip"] = []string{"vandra.exe"}
		archives["vandra-app-windows-"+arch+".zip"] = []string{"bin/vandra.exe", "Vandra.exe"}
		archives["Vandra-Setup-"+arch+".exe"] = []string{"bin/vandra.exe", "Vandra.exe"}
	}
	for name, members := range archives {
		path := filepath.Join(dir, name)
		if err = uniqueEntries(path); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		for _, member := range members {
			if err = checkMember(tmp, path, name, member, commit); err != nil {
				return err
			}
		}
	}
	mount := filepath.Join(tmp, "volume")
	if err = os.Mkdir(mount, 0700); err != nil {
		return err
	}
	if err = exec.Command("hdiutil", "attach", "-readonly", "-nobrowse", "-mountpoint", mount, filepath.Join(dir, "Vandra.dmg")).Run(); err != nil {
		return err
	}
	return errors.Join(checkMounted(mount, helper, commit), exec.Command("hdiutil", "detach", mount).Run())
}

// checkMounted checks the helper inside the disk image, where no part of
// its path may be a link to a binary elsewhere.
func checkMounted(mount, helper, commit string) error {
	p := mount
	for _, part := range strings.Split(helper, "/") {
		p = filepath.Join(p, part)
		if info, err := os.Lstat(p); err != nil || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("the Vandra.dmg helper %s is not part of the image", helper)
		}
	}
	return checkBinary(p, commit)
}

// checkMember extracts member of archive path, named name, to stdout and
// checks its VCS stamp.
func checkMember(tmp, path, name, member, commit string) error {
	out, err := extractMember(tmp, path, name, member)
	if err != nil {
		return err
	}
	if err = checkBinary(out, commit); err != nil {
		return fmt.Errorf("%s %s: %w", name, member, err)
	}
	return nil
}

// extractMember writes member of archive path, named name, to a file of
// tmp, private and not executable.
func extractMember(tmp, path, name, member string) (string, error) {
	var cmd *exec.Cmd
	switch {
	case strings.HasSuffix(name, ".exe"):
		cmd = exec.Command("7zz", "x", "-so", path, member)
	case strings.HasSuffix(name, ".zip"):
		cmd = exec.Command("unzip", "-p", path, member)
	default:
		cmd = exec.Command("tar", "-xOzf", path, member)
	}
	out := filepath.Join(tmp, "binary")
	if err := os.Remove(out); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	cmd.Stdout = f
	if err = errors.Join(cmd.Run(), f.Close()); err != nil {
		return "", fmt.Errorf("extract %s from %s: %w", member, name, err)
	}
	return out, nil
}
