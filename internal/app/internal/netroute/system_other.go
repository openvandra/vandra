//go:build !darwin && !windows

package netroute

import "context"

// System is none elsewhere: a desktop's own proxy setting is for its
// session's programs, which set the variables the environment and the
// login shell are read for.
func System(context.Context) (Route, bool) { return Route{}, false }
