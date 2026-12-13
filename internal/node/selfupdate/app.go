package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// appName is the app a macOS release's zip holds at its top.
const appName = "Vandra.app"

// bundleOf is the app bundle exe runs in, as its Node's helper.
func bundleOf(exe string) (string, bool) {
	helpers := filepath.Dir(exe)
	contents := filepath.Dir(helpers)
	bundle := filepath.Dir(contents)
	if filepath.Base(helpers) != "Helpers" || filepath.Base(contents) != "Contents" || !strings.HasSuffix(bundle, ".app") {
		return "", false
	}
	return bundle, true
}

// installApp puts the app in f in place of bundle, once it is signed by
// the same team as bundle. The app watches its bundle and relaunches once
// the new one is in place.
func (u *Updater) installApp(ctx context.Context, f File, bundle string) error {
	dir, err := workDir(bundle)
	if err != nil {
		return fmt.Errorf("prepare update beside %s: %w", bundle, err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	archive := filepath.Join(dir, "release.zip")
	if err := u.download(ctx, f, archive); err != nil {
		return err
	}
	unpacked := filepath.Join(dir, "new")
	unpack := u.Unpack
	if unpack == nil {
		unpack = ditto
	}
	if err := unpack(ctx, archive, unpacked); err != nil {
		return fmt.Errorf("unpack release: %w", err)
	}
	next := filepath.Join(unpacked, appName)
	if info, err := os.Stat(next); err != nil || !info.IsDir() {
		return errors.New("release holds no " + appName)
	}
	sign := u.Codesign
	if sign == nil {
		sign = codesignTool{}
	}
	want, err := sign.Team(ctx, bundle)
	if err != nil {
		return fmt.Errorf("running app's team: %w", err)
	}
	got, err := sign.Team(ctx, next)
	if err != nil {
		return fmt.Errorf("release app's team: %w", err)
	}
	if want == "" || got != want {
		return errors.New("release app is not signed by the running app's team")
	}
	if err := sign.Verify(ctx, next, want); err != nil {
		return fmt.Errorf("release app's signature: %w", err)
	}
	resume, err := u.ready(ctx)
	if err != nil {
		return err
	}
	if err := swap(bundle, next, filepath.Join(dir, "old.app")); err != nil {
		resume()
		return err
	}
	return nil
}

// swap moves bundle aside to old and next into its place, moving it back
// if next cannot take it.
func swap(bundle, next, old string) error {
	if err := os.Rename(bundle, old); err != nil {
		return err
	}
	if err := os.Rename(next, bundle); err != nil {
		if back := os.Rename(old, bundle); back != nil {
			return fmt.Errorf("%w; and restoring the app failed: %w", err, back)
		}
		return err
	}
	return nil
}

func ditto(ctx context.Context, zip, dir string) error {
	if out, err := exec.CommandContext(ctx, "/usr/bin/ditto", "-x", "-k", zip, dir).CombinedOutput(); err != nil {
		return fmt.Errorf("ditto: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
