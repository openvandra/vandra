package claude

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"

	"github.com/openvandra/vandra/internal/app"
)

// maxOutputRead bounds one read of a background command's output.
const maxOutputRead = 256 << 10

// commandTask is what Claude Code names a background command's task.
var commandTask = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// tempRoot is the folder of this user's temporary files of Claude Code:
// "claude-<uid>" in CLAUDE_CODE_TMPDIR, by default /tmp. Claude Code keeps
// none such where there are no user ids.
func tempRoot() (string, bool) {
	if runtime.GOOS == "windows" {
		return "", false
	}
	dir := os.Getenv("CLAUDE_CODE_TMPDIR")
	if dir == "" {
		dir = "/tmp"
	}
	return filepath.Join(dir, "claude-"+strconv.Itoa(os.Getuid())), true
}

// CommandOutput reads what background command task of s wrote to the
// file Claude Code keeps its output in, which grows while it runs.
func (a *Agent) CommandOutput(_ context.Context, s app.SessionRef, task string, at int64, limit int) (app.Printed, bool, error) {
	if !commandTask.MatchString(task) || limit <= 0 {
		return app.Printed{}, false, nil
	}
	out, ok, err := a.readOutput(s, task, at, limit)
	_, out.StopRun = a.commandRun(s, task)
	return out, ok, err
}

func (a *Agent) readOutput(s app.SessionRef, task string, at int64, limit int) (app.Printed, bool, error) {
	path, ok := a.outputFile(s, task)
	if !ok {
		return app.Printed{}, false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return app.Printed{}, false, nil
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return app.Printed{}, false, nil
	}
	limit = min(limit, maxOutputRead)
	size := info.Size()
	if at < 0 {
		at = size - int64(limit)
	}
	at = max(0, min(size, at))
	buf := make([]byte, min(int64(limit), size-at))
	n, err := f.ReadAt(buf, at)
	if err != nil && err != io.EOF {
		return app.Printed{}, false, err
	}
	return app.Printed{Data: buf[:n], At: at, Size: size}, true, nil
}

// outputFile is the file task's output is in, its links followed, if it is
// one in s's own folder of tasks in the temporary files of Claude Code:
// that of s's directory, or of the one its transcript is in, as a session
// that entered a worktree has it. A file elsewhere, or reached through a
// link to elsewhere, is none of s's.
func (a *Agent) outputFile(s app.SessionRef, task string) (string, bool) {
	root, ok := tempRoot()
	if !ok {
		return "", false
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	cwd, err := filepath.EvalSymlinks(s.Cwd)
	if err != nil {
		cwd = s.Cwd
	}
	id := native(s)
	if !validNative(id) {
		return "", false
	}
	folders := []string{projectFolder(cwd)}
	if f := filepath.Base(filepath.Dir(a.TranscriptPath(s))); f != folders[0] {
		folders = append(folders, f)
	}
	for _, folder := range folders {
		dir := filepath.Join(root, folder, id, "tasks")
		name := filepath.Join(dir, task+".output")
		real, err := filepath.EvalSymlinks(name)
		if err == nil && real == name {
			return real, true
		}
	}
	return "", false
}

// nativeID is what Claude Code's session ids look like.
var nativeID = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

func validNative(id string) bool { return nativeID.MatchString(id) }
