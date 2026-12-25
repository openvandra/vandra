package app

import (
	"errors"

	"github.com/openvandra/keywire/go/state"
)

// ErrForkPoint says an agent cannot continue a copy of a session cut
// through the item asked; its message says why.
var ErrForkPoint = errors.New("the agent cannot continue the conversation from there")

// ForkChecker is a Forking agent that tells, before a copy is made, the
// items its agent cannot continue one from.
type ForkChecker interface {
	// CheckFork refuses s, a copy yet to be made of ForkFrom through
	// ForkAt, with ErrForkPoint where its agent cannot continue from
	// ForkAt. It only reads what the agent wrote.
	CheckFork(s SessionRef) error
}

// checkFork refuses s, a copy yet to be made, where agent says it cannot
// continue from s.ForkAt, before anything about the session changes.
func checkFork(agent Agent, s SessionRef) error {
	c, ok := as[ForkChecker](agent)
	if !ok || s.ForkAt == "" {
		return nil
	}
	err := c.CheckFork(s)
	if errors.Is(err, ErrForkPoint) {
		return &state.Rejection{Code: "fork_point", Message: err.Error()}
	}
	return err
}
