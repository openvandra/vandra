package agentprocess

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

var getConsoleWindow = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")

// consoleWindow says whether this process's console has a window, shown
// or not: off the interactive desktop a new console's window is never
// visible, though on it, it is.
func consoleWindow() string {
	if w, _, _ := getConsoleWindow.Call(); w != 0 {
		return "window"
	}
	return "none"
}

func init() {
	switch os.Getenv("VANDRA_CONSOLE_HELPER") {
	case "agent":
		fmt.Println(consoleWindow())
		os.Exit(0)
	case "agent-parent":
		// An npm shim's program starts the agent's own.
		cmd := exec.Command(os.Args[0], "-test.run=^$")
		cmd.Env = append(os.Environ(), "VANDRA_CONSOLE_HELPER=agent")
		cmd.Stdout = os.Stdout
		_ = cmd.Run()
		os.Exit(0)
	}
}

// A holder has no console; an agent it starts, and what that starts,
// must not get a visible one of their own.
func TestAHeldAgentOpensNoConsoleWindow(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VANDRA_HOLD_HELPER", "holder")
	h, _ := holdEcho(t, []string{exe, "-test.run=^$"}, func(s *Spec) {
		s.Env = append(s.Env, "VANDRA_HOLD_HELPER=", "VANDRA_CONSOLE_HELPER=agent-parent")
	})
	if got := strings.TrimSpace(readLine(t, bufio.NewReader(h.Output()))); got != "none" {
		t.Fatalf("the agent has a console window: %s", got)
	}
}
