package fakeagent

import "strings"

// StepsPrefix starts a prompt "steps <command>; <command>…" that makes the
// agent run each pretend command in turn, one tool call apiece, before it
// replies.
const StepsPrefix = "steps "

// maxSteps bounds the commands of one prompt.
const maxSteps = 16

// stepped returns the commands a "steps" prompt runs.
func stepped(prompt string) []string {
	rest, ok := strings.CutPrefix(prompt, StepsPrefix)
	if !ok {
		return nil
	}
	var cmds []string
	for c := range strings.SplitSeq(rest, ";") {
		if c = strings.TrimSpace(c); c != "" && len(cmds) < maxSteps {
			cmds = append(cmds, c)
		}
	}
	return cmds
}
