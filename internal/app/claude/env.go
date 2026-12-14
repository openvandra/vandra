package claude

import (
	"slices"

	"github.com/Bowl42/vandra/internal/app"
)

// A standalone Claude plugin already has its own scoped OAuth token.
func childEnv(env []string) []string {
	if app.AgentParent(env) {
		return app.CleanAgentEnv(env)
	}
	return slices.Clone(env)
}
