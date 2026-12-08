package agentprocess

import "syscall"

// tie has the child killed when the thread that started it ends, as it
// does when this process dies.
func tie(a *syscall.SysProcAttr) { a.Pdeathsig = syscall.SIGKILL }
