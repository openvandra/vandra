package bridgewire

import (
	"slices"
	"strings"
)

// LongContextBeta is the anthropic-beta flag by which a Messages request
// asks for a model's 1M-token context.
const LongContextBeta = "context-1m-2025-08-07"

// longContext is how Claude Code names a model with that context: one
// name, "opus[1m]" or "claude-opus-5-5[1m]", that its requests send as the
// model without it and the beta.
const longContext = "[1m]"

// MessagesModel is the model a Messages request asks for, read with its
// betas: model with "[1m]" when they ask for the long context, as the
// person picked it, "opus[1m]" for "opus" and the beta.
func MessagesModel(model string, betas []string) string {
	if model == "" || strings.HasSuffix(strings.ToLower(model), longContext) || !slices.Contains(betas, LongContextBeta) {
		return model
	}
	return model + longContext
}
