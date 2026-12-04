package agentprocess

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strconv"
)

// Read in batches and skip zombies, which have already exited.
func terminalProcesses(visit func(int)) error {
	dir, err := os.Open("/proc")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	for {
		entries, err := dir.Readdirnames(128)
		for _, name := range entries {
			pid, e := strconv.Atoi(name)
			if e != nil {
				continue
			}
			stat, e := os.ReadFile("/proc/" + name + "/stat")
			i := bytes.LastIndexByte(stat, ')')
			if e == nil && i >= 0 && i+2 < len(stat) && stat[i+2] != 'Z' && stat[i+2] != 'X' {
				visit(pid)
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
