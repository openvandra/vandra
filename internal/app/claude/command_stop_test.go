package claude

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestStopCommandUsesLiveShellRun(t *testing.T) {
	h := newHarness(t)
	t.Setenv("CLAUDE_CODE_TMPDIR", t.TempDir())
	if _, err := h.turn(ctx(t), "background-shell"); err != nil {
		t.Fatal(err)
	}
	run := func(task string) string {
		out, _, err := h.agent.CommandOutput(ctx(t), h.ref, task, -1, 512)
		if err != nil {
			t.Fatal(err)
		}
		return out.StopRun
	}
	if run("job") != "run2" || run("helper") != "" || run("legacy") != "" {
		t.Fatal("wrong set of stoppable tasks")
	}
	other := h.ref
	other.Native = "11111111-1111-1111-1111-111111111111"
	if err := h.agent.StopCommand(ctx(t), other, "job", "run2"); err == nil {
		t.Fatal("stopped another session's task")
	}
	for _, pair := range [][2]string{{"job", "run1"}, {"helper", "run3"}, {"legacy", ""}, {"missing", "run2"}} {
		if err := h.agent.StopCommand(ctx(t), h.ref, pair[0], pair[1]); err == nil {
			t.Fatalf("stopped %v", pair)
		}
	}
	c, cancel := context.WithCancel(ctx(t))
	cancel()
	if err := h.agent.StopCommand(c, h.ref, "job", "run2"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled stop returned %v", err)
	}
	if err := h.agent.StopCommand(ctx(t), h.ref, "job", "run2"); err != nil {
		t.Fatal(err)
	}
	if run("job") != "" || h.agent.StopCommand(ctx(t), h.ref, "job", "run2") == nil {
		t.Fatal("ended command still stoppable")
	}
	var stops []string
	for _, line := range h.logLines() {
		if strings.HasPrefix(line, "stop task ") {
			stops = append(stops, line)
		}
	}
	if len(stops) != 1 || stops[0] != "stop task job" {
		t.Fatalf("sent %v", stops)
	}
}

func TestOversizedOrAmbiguousSnapshotCannotAuthorizeStop(t *testing.T) {
	const job = `{"task_type":"local_bash","task_id":"job","run_id":"one"}`
	for _, tasks := range []string{
		job + "," + job,
		job + strings.Repeat(",{}", 256),
		job + strings.Repeat(" ", 256<<10),
	} {
		line := []byte(`{"session_id":"11111111-1111-1111-1111-111111111111","tasks":[` + tasks + `]}`)
		if live := decodeLiveCommands(line); live.runs["job"] != "" {
			t.Fatal("unsafe snapshot offered a stop")
		}
	}
}

type pausedStop struct {
	context.Context
	once             sync.Once
	selected, resume chan struct{}
}

func (c *pausedStop) Err() error {
	c.once.Do(func() {
		close(c.selected)
		select {
		case <-c.resume:
		case <-c.Context.Done():
		}
	})
	return c.Context.Err()
}

func TestStopRechecksRunAtWrite(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "background-shell"); err != nil {
		t.Fatal(err)
	}
	p, run := h.agent.commandRun(h.ref, "job")
	if run != "run2" {
		t.Fatal(run)
	}
	c := &pausedStop{Context: ctx(t), selected: make(chan struct{}), resume: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- h.agent.StopCommand(c, h.ref, "job", run) }()
	select {
	case <-c.selected:
	case <-c.Done():
		t.Fatal("stop did not select the original run")
	}
	p.setLiveCommands(liveCommands{session: native(h.ref), runs: map[string]string{"job": "run3"}})
	close(c.resume)
	if err := <-done; err == nil {
		t.Fatal("stale stop accepted")
	}
	for _, line := range h.logLines() {
		if strings.HasPrefix(line, "stop task ") {
			t.Fatal("stale stop written")
		}
	}
}
