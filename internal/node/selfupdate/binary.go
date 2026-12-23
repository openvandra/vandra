package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
)

// binaryName is the one file a Linux release's .tar.gz holds, and
// windowsName a Windows release's .zip. The Windows app's .zip holds the
// app, windowsApp, and its Node in windowsAppNode, as they are installed:
// apart, for Windows names files regardless of case.
const (
	binaryName     = "vandra"
	windowsName    = "vandra.exe"
	windowsApp     = "Vandra.exe"
	windowsAppNode = "bin/vandra.exe"
)

// appBeside is the Windows app exe is the Node of, if it is one's.
func appBeside(exe string) (string, bool) {
	bin := filepath.Dir(exe)
	if !strings.EqualFold(filepath.Base(bin), "bin") || !strings.EqualFold(filepath.Base(exe), windowsName) {
		return "", false
	}
	app := filepath.Join(filepath.Dir(bin), windowsApp)
	info, err := os.Stat(app)
	return app, err == nil && info.Mode().IsRegular()
}

// installBinary replaces the running executable with the one in f.
func (u *Updater) installBinary(ctx context.Context, f File) error {
	info, err := os.Stat(u.Exe)
	if err != nil {
		return at(StageReplace, err)
	}
	dir, err := workDir(u.Exe)
	if err != nil {
		return at(StageReplace, fmt.Errorf("prepare update beside %s: %w", u.Exe, err))
	}
	defer func() { _ = os.RemoveAll(dir) }()
	archive := filepath.Join(dir, "release")
	if err := u.download(ctx, f, archive); err != nil {
		return at(StageDownload, err)
	}
	next := filepath.Join(dir, binaryName)
	if strings.HasPrefix(u.Platform, "windows-") {
		if app, ok := appBeside(u.Exe); ok {
			return u.installWindowsApp(ctx, archive, dir, app)
		}
		// Windows runs no program without its extension.
		next = filepath.Join(dir, windowsName)
		err = unpackZip(archive, u.limit(), map[string]string{windowsName: next})
	} else {
		err = unpackBinary(archive, next, u.limit(), info.Mode().Perm())
	}
	if err != nil {
		return at(StageVerify, err)
	}
	if err := u.trial(ctx, next); err != nil {
		return err
	}
	resume, err := u.ready(ctx)
	if err != nil {
		return err
	}
	if _, err = replace(next, u.Exe); err != nil {
		resume()
	}
	return at(StageReplace, err)
}

// installWindowsApp puts the app and its Node from the archive in place of
// app and the running Node, both or neither.
func (u *Updater) installWindowsApp(ctx context.Context, archive, dir, app string) error {
	nextApp, nextNode := filepath.Join(dir, windowsApp), filepath.Join(dir, filepath.FromSlash(windowsAppNode))
	if err := os.Mkdir(filepath.Dir(nextNode), 0o700); err != nil {
		return at(StageVerify, err)
	}
	if err := unpackZip(archive, u.limit(), map[string]string{windowsApp: nextApp, windowsAppNode: nextNode}); err != nil {
		return at(StageVerify, err)
	}
	if err := u.trial(ctx, nextNode); err != nil {
		return err
	}
	resume, err := u.ready(ctx)
	if err != nil {
		return err
	}
	// The desktop app watches Vandra.exe as the signal to relaunch.
	// Publish it only once the new Node is ready to start.
	aside, err := replaceWindows(nextNode, u.Exe)
	if err != nil {
		resume()
		return at(StageReplace, err)
	}
	if _, err := replaceWindows(nextApp, app); err != nil {
		back := restoreNode(aside, u.Exe, os.Rename)
		resume()
		if back != nil {
			err = fmt.Errorf("%w; restoring the Node failed: %w", err, back)
		}
		return at(StageReplace, err)
	}
	return nil
}

func restoreNode(aside, exe string, rename func(string, string) error) error {
	return whenShared(func() error { return rename(aside, exe) })
}

// replace puts next in exe's place. Windows replaces no running
// program's file, but moves it aside, to a name of its own each time: the
// one moved aside before may still run, as the service's supervisor does
// through every update. It returns where exe went.
func replace(next, exe string) (aside string, err error) {
	if runtime.GOOS != "windows" {
		return "", os.Rename(next, exe)
	}
	return replaceWindows(next, exe)
}

func replaceWindows(next, exe string) (aside string, err error) {
	f, err := os.CreateTemp(filepath.Dir(exe), filepath.Base(exe)+asideMark+"*")
	if err != nil {
		return "", err
	}
	aside = f.Name()
	_ = f.Close()
	if err := whenShared(func() error { return os.Rename(exe, aside) }); err != nil {
		_ = os.Remove(aside)
		return "", err
	}
	if err := whenShared(func() error { return os.Rename(next, exe) }); err != nil {
		_ = whenShared(func() error { return os.Rename(aside, exe) })
		return "", err
	}
	return aside, nil
}

// errSharingViolation is Windows' ERROR_SHARING_VIOLATION: another
// process has the file open without letting it be moved.
const errSharingViolation = syscall.Errno(32)

// whenShared runs move again while Windows refuses it for a reader
// holding the file a moment, under a second in all; a file held longer
// still fails as it did.
func whenShared(move func() error) error {
	for wait := 25 * time.Millisecond; ; wait *= 2 {
		err := move()
		if !errors.Is(err, errSharingViolation) || wait > 400*time.Millisecond {
			return err
		}
		time.Sleep(wait)
	}
}

// asideMark follows the name of an executable an update moved aside.
const asideMark = ".old"

// Tidy removes the executables updates moved aside from exe, and from the
// app it is the Node of, that no longer run.
func Tidy(exe string) {
	if runtime.GOOS != "windows" {
		return
	}
	tidy(exe)
	if app, ok := appBeside(exe); ok {
		tidy(app)
	}
}

func tidy(exe string) {
	dir, name := filepath.Split(exe)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasPrefix(strings.ToLower(e.Name()), strings.ToLower(name+asideMark)) && e.Type().IsRegular() {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// unpackZip writes each of the zip's files, exactly to's names, to its
// path in to, each's size bounded by limit.
func unpackZip(archive string, limit int64, to map[string]string) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("release archive: %w", err)
	}
	defer func() { _ = z.Close() }()
	want := strings.Join(slices.Sorted(maps.Keys(to)), ", ")
	if len(z.File) != len(to) {
		return errors.New("release archive must hold only " + want)
	}
	for _, f := range z.File {
		dst, ok := to[path.Clean(f.Name)]
		if !ok || !f.Mode().IsRegular() {
			return errors.New("release archive must hold only " + want)
		}
		if f.UncompressedSize64 == 0 || f.UncompressedSize64 > uint64(limit) {
			return errors.New("release executable has an unexpected size")
		}
		r, err := f.Open()
		if err != nil {
			return fmt.Errorf("release archive: %w", err)
		}
		err = writeExecutable(dst, io.LimitReader(r, int64(f.UncompressedSize64)), 0o700)
		_ = r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// unpackBinary writes the archive's one file to dst with mode perm, its
// size bounded by limit.
func unpackBinary(archive, dst string, limit int64, perm os.FileMode) error {
	in, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	gz, err := gzip.NewReader(in)
	if err != nil {
		return fmt.Errorf("release archive: %w", err)
	}
	r := tar.NewReader(gz)
	found := false
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("release archive: %w", err)
		}
		if found || path.Clean(h.Name) != binaryName || h.Typeflag != tar.TypeReg {
			return errors.New("release archive must hold only the file " + binaryName)
		}
		if h.Size <= 0 || h.Size > limit {
			return errors.New("release executable has an unexpected size")
		}
		if err := writeExecutable(dst, io.LimitReader(r, h.Size), perm); err != nil {
			return err
		}
		found = true
	}
	if !found {
		return errors.New("release archive holds no " + binaryName)
	}
	return nil
}

func writeExecutable(dst string, r io.Reader, perm os.FileMode) error {
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, r); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Chmod(perm); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func (u *Updater) limit() int64 {
	if u.MaxDownload == 0 {
		return MaxDownload
	}
	return u.MaxDownload
}
