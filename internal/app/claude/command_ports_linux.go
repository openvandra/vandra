package claude

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// Claude Code redirects each local shell's output to its own task file.
// Bind listeners to that file in the live agent tree, never to command
// text, output text or a port shared by the entire session.
func (a *Agent) CommandPorts(ctx context.Context, s app.SessionRef, tasks []string) ([]*apppb.CommandPort, error) {
	var root *process
	files, runs := map[string]string{}, map[string]string{}
	for _, task := range tasks[:min(len(tasks), 64)] {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !commandTask.MatchString(task) {
			continue
		}
		p, run := a.commandRun(s, task)
		if run == "" {
			continue
		}
		if root != nil && p != root {
			return nil, nil
		}
		root = p
		if file, ok := a.outputFile(s, task); ok {
			files[file] = task
			runs[task] = run
		}
	}
	if len(files) == 0 {
		return nil, nil
	}
	ports := taskPorts(ctx, root.h.Pid, files)
	for _, port := range ports {
		if p, run := a.commandRun(s, port.Task); p != root || run != runs[port.Task] {
			return nil, nil
		}
	}
	return ports, ctx.Err()
}

func taskPorts(ctx context.Context, pid int, files map[string]string) []*apppb.CommandPort {
	root := "/proc/" + strconv.Itoa(pid)
	sockets := map[string]string{}
	for _, dir := range commandChildren(ctx, root) {
		if ctx.Err() != nil {
			return nil
		}
		addTaskSockets(dir, files, sockets)
	}
	if len(sockets) == 0 {
		return nil
	}
	var ports []*apppb.CommandPort
	for _, table := range []string{"tcp", "tcp6"} {
		f, err := os.Open(root + "/net/" + table)
		if err != nil {
			continue
		}
		ports = appendListeners(ctx, ports, f, sockets)
		_ = f.Close()
	}
	return ports
}

// Use the same descriptor directory for the output and the sockets.
// A PID recycled during a sample must not contribute its new owner's ports.
func addTaskSockets(dir string, files, sockets map[string]string) {
	root, err := os.OpenRoot(dir + "/fd")
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	output, err := root.Readlink("1")
	task := files[output]
	if err != nil || task == "" {
		return
	}
	f, err := root.Open(".")
	if err != nil {
		return
	}
	fds, _ := f.Readdirnames(256)
	_ = f.Close()
	for _, fd := range fds {
		target, err := root.Readlink(fd)
		if err != nil || !strings.HasPrefix(target, "socket:[") || !strings.HasSuffix(target, "]") {
			continue
		}
		inode := target[len("socket:[") : len(target)-1]
		if prev, ok := sockets[inode]; ok && prev != task {
			sockets[inode] = "" // Ambiguous ownership.
		} else {
			sockets[inode] = task
		}
	}
}

// Linux lists children per thread. Ignore incomplete or disappearing
// entries and bound each sample even for a build with a large process tree.
func commandChildren(ctx context.Context, root string) []string {
	const maxChildren = 128
	queue := []string{root}
	for i := 0; i < len(queue) && ctx.Err() == nil; i++ {
		for _, tid := range threadIDs(queue[i]) {
			f, err := os.Open(queue[i] + "/task/" + tid + "/children")
			if err != nil {
				continue
			}
			buf, _ := io.ReadAll(io.LimitReader(f, 4096))
			_ = f.Close()
			// Each complete PID ends in a space, including the last.
			for _, child := range strings.Fields(string(buf[:bytes.LastIndexByte(buf, ' ')+1])) {
				queue = append(queue, "/proc/"+child)
				if len(queue) > maxChildren {
					return queue[1:]
				}
			}
		}
	}
	return queue[1:]
}

func threadIDs(dir string) []string {
	f, err := os.Open(dir + "/task")
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	entries, _ := f.Readdirnames(64)
	return entries
}

// The agent's network namespace may include unrelated sockets. Accept
// only TCP LISTEN rows with a matching open descriptor on a task.
func appendListeners(ctx context.Context, ports []*apppb.CommandPort, table io.Reader, sockets map[string]string) []*apppb.CommandPort {
	sc := bufio.NewScanner(io.LimitReader(table, 2<<20))
	for len(ports) < 64 && ctx.Err() == nil && sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 10 || fields[3] != "0A" {
			continue
		}
		task := sockets[fields[9]]
		if task == "" {
			continue
		}
		_, hex, ok := strings.Cut(fields[1], ":")
		if !ok {
			continue
		}
		port, err := strconv.ParseUint(hex, 16, 16)
		if err == nil && port > 0 {
			ports = append(ports, &apppb.CommandPort{Task: task, Port: uint32(port)})
		}
	}
	return ports
}
