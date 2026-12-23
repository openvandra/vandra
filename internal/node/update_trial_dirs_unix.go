//go:build !windows

package node

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func lockTrial(dir string) (*os.File, error) {
	file, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func (t *trials) record(dir string) error {
	if err := os.MkdirAll(filepath.Dir(t.dir), 0o700); err != nil {
		return err
	}
	lease, err := lockTrial(dir)
	if err != nil {
		return err
	}
	if err := writeFile(t.recordPath(), []byte(dir)); err != nil {
		_ = lease.Close()
		return err
	}
	t.lease = lease
	return nil
}

func trialMarker(path string) (string, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, 4096))
	return string(data), err
}

func (t *trials) recoverDirectories() {
	base := filepath.Clean(os.TempDir())
	prefix := t.prefix()
	path, err := trialMarker(t.recordPath())
	if err == nil {
		if path == t.dir || filepath.Clean(path) == path && filepath.Dir(path) == base && strings.HasPrefix(filepath.Base(path), prefix) {
			if !t.removeIdleTrial(path) {
				return
			}
		}
		_ = os.Remove(t.recordPath())
		return
	}
	if !errors.Is(err, os.ErrNotExist) {
		return
	}
	t.removeIdleTrial(t.dir)
	root, err := os.Open(base)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	for {
		names, err := root.Readdirnames(64)
		for _, name := range names {
			if strings.HasPrefix(name, prefix) {
				t.removeIdleTrial(filepath.Join(base, name))
			}
		}
		if err != nil {
			return
		}
	}
}

func (t *trials) removeIdleTrial(dir string) (removed bool) {
	defer func() {
		if !removed {
			t.log.Warn("keeping a trial directory that may still be in use", "path", dir)
		}
	}()
	lease, err := lockTrial(dir)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	defer func() { _ = lease.Close() }()
	info, err := lease.Stat()
	if err != nil || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return false
	}
	group, err := trialMarker(filepath.Join(dir, "group"))
	if !errors.Is(err, os.ErrNotExist) {
		pid, parseErr := strconv.Atoi(group)
		if err != nil || parseErr != nil || pid <= 1 || !trialGroupGone(pid) {
			return false
		}
	}
	socket := filepath.Join(trialNodeDir(dir), controlName)
	if conn, err := net.DialTimeout("unix", socket, 100*time.Millisecond); err == nil {
		_ = conn.Close()
		return false
	} else if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
		return false
	}
	current, err := os.Lstat(dir)
	return err == nil && os.SameFile(info, current) && os.RemoveAll(dir) == nil
}

// A reused group ID can name an unrelated leader. Without a readable
// leader the group may still contain children of the original trial.
func trialGroupGone(pid int) bool {
	if err := syscall.Kill(-pid, 0); err != nil {
		return groupLeft(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-ww", "-p", strconv.Itoa(pid), "-o", "stat=", "-o", "command=")
	output := &bounded{max: maxTrialReport}
	cmd.Stdout = output
	if cmd.Run() != nil || output.truncated {
		return false
	}
	return unrelatedLeader(string(output.head))
}

// groupLeft reads the error of signalling a trial's group. A trial runs as
// this user, so a group with nothing this user may signal is not its.
func groupLeft(err error) bool {
	return errors.Is(err, syscall.ESRCH) || errors.Is(err, syscall.EPERM)
}

// unrelatedLeader says whether ps, a process's state and command, is known
// to be of something other than a trial.
func unrelatedLeader(ps string) bool {
	state, command, _ := strings.Cut(strings.TrimSpace(ps), " ")
	command = strings.TrimSpace(command)
	// A process that has ended or is ending tells its name alone, in
	// brackets, as does one whose arguments ps cannot read.
	if command == "" || strings.ContainsAny(state, "ZE") || strings.ContainsAny(command[:1], "([") {
		return false
	}
	return !strings.Contains(command, " "+TrialCommand+" ")
}
