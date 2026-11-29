package agentprocess

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("VANDRA_COMMAND_HELPER") == "1" {
		_ = json.NewEncoder(os.Stdout).Encode(os.Args[1:])
		os.Exit(0)
	}
	switch os.Getenv("VANDRA_HOLD_HELPER") {
	case "holder":
		if RunHolder(os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	case "echo":
		echo()
	}
	os.Exit(m.Run())
}

func TestProcessHelper(t *testing.T) {
	switch os.Getenv("VANDRA_PROCESS_HELPER") {
	case "child":
		fmt.Println(os.Getpid())
		time.Sleep(time.Minute)
		os.Exit(0)
	case "parent":
		cmd := exec.Command(os.Args[0], "-test.run=TestProcessHelper")
		cmd.Env = append(os.Environ(), "VANDRA_PROCESS_HELPER=child")
		cmd.Stdout = os.Stdout
		if err := cmd.Start(); err != nil {
			os.Exit(2)
		}
		// Reap the child on Unix so its zombie cannot mask tree termination.
		_ = cmd.Wait()
		os.Exit(0)
	}
}

func TestKillTree(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=TestProcessHelper")
	cmd.Env = append(os.Environ(), "VANDRA_PROCESS_HELPER=parent")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	tree, err := Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tree.Kill)
	line := make(chan string, 1)
	go func() {
		s := bufio.NewScanner(out)
		if s.Scan() {
			line <- s.Text()
		} else {
			line <- ""
		}
	}()
	var pid int
	select {
	case text := <-line:
		pid, err = strconv.Atoi(text)
		if err != nil {
			t.Fatalf("child PID: %q", text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("child did not start")
	}
	tree.Kill()
	_ = cmd.Wait()
	assertGone(t, pid)
}

func TestStartFailure(t *testing.T) {
	cmd := exec.Command("vandra-nonexistent-test-command")
	if tree, err := Start(cmd); err == nil || tree != nil {
		t.Fatalf("start: %v, %v", tree, err)
	}
}
