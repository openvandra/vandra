//go:build !windows && !linux && !darwin

package agentprocess

import (
	"bufio"
	"os/exec"
	"strconv"
	"strings"
)

func terminalProcesses(visit func(int)) error {
	cmd := exec.Command("ps", "-A", "-o", "pid=,stat=")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) != 2 || strings.HasPrefix(fields[1], "Z") {
			continue
		}
		if pid, err := strconv.Atoi(fields[0]); err == nil && pid > 0 {
			visit(pid)
		}
	}
	return cmd.Wait()
}
