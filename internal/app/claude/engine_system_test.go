package claude

import "testing"

func TestEngineSaysClaudeCodesOwnOpeningOnce(t *testing.T) {
	for _, c := range []struct {
		system, body string
		appended     bool
	}{
		{"x-anthropic-billing-header: cc_version=1; cc_entrypoint=sdk-cli;\n\n" + agentLine + "\n\n\nRest", "\nRest", false},
		{"x-anthropic-billing-header: cc_version=1;\n\n" + sdkLine + "\n\nRest", "Rest", true},
		// Another agent's prompt is its own throughout.
		{"You are a helpful assistant.", "You are a helpful assistant.", false},
	} {
		if body, appended := engineSystem(c.system); body != c.body || appended != c.appended {
			t.Errorf("%q: %q %v", c.system, body, appended)
		}
	}
}
