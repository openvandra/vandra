package codex

import "testing"

func TestEngineThreadKeepsExitContextOutOfPrompt(t *testing.T) {
	params := engineThreadParams("/work", nil, nil)
	if params["sandbox"] != "read-only" {
		t.Errorf("thread/start sandbox = %v, want read-only", params["sandbox"])
	}
	config, _ := params["config"].(map[string]any)
	for _, key := range []string{
		"include_permissions_instructions",
		"include_environment_context",
		"include_environment_context_time",
		"include_apps_instructions",
		"include_collaboration_mode_instructions",
	} {
		if config[key] != false {
			t.Errorf("thread/start config[%q] = %v, want false", key, config[key])
		}
	}
}
