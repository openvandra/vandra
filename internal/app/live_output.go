package app

import (
	"strings"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/apppb"
)

const (
	// maxRunningOutput bounds the output a running tool's live result
	// holds: past it, only the latest keptRunningOutput stay, so that a
	// command that prints much neither fills its turn's live log nor sends
	// all it printed again with each line.
	maxRunningOutput  = 64 << 10
	keptRunningOutput = 32 << 10
)

// RunningOutput gathers what a running tool prints, for its live result:
// the latest of it only, past maxRunningOutput.
type RunningOutput struct {
	text strings.Builder
	cut  bool
}

// Add appends what the tool printed next.
func (o *RunningOutput) Add(s string) {
	o.text.WriteString(s)
	if o.text.Len() <= maxRunningOutput {
		return
	}
	kept := lastBytes(o.text.String(), keptRunningOutput)
	o.text.Reset()
	o.text.WriteString(kept)
	o.cut = true
}

// Result is the live result of call, with what was printed so far.
func (o *RunningOutput) Result(call string) *apppb.ToolResult {
	return &apppb.ToolResult{CallId: call, Running: true, Output: o.text.String(), OutputHeadCut: o.cut}
}

// boundRunning keeps a running result's output within maxRunningOutput,
// as RunningOutput does, for an agent that sent it more.
func boundRunning(it *apppb.Item) {
	r := it.GetToolResult()
	if !r.GetRunning() || len(r.GetOutput()) <= maxRunningOutput {
		return
	}
	r.Output, r.OutputHeadCut = lastBytes(r.GetOutput(), keptRunningOutput), true
}

// lastBytes is the last n bytes of s at most, starting on a rune.
func lastBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}
