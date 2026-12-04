package agentprocess

import "golang.org/x/sys/unix"

func terminalProcesses(visit func(int)) error {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return err
	}
	for _, p := range procs {
		if p.Proc.P_pid > 0 && p.Proc.P_stat != 5 {
			visit(int(p.Proc.P_pid))
		}
	}
	return nil
}
