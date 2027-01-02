package app

import (
	"encoding/json"
	"testing"
)

func TestCreateToolOmitsDeviceOnlyArguments(t *testing.T) {
	a := New()
	for _, tool := range a.offeredTools(false) {
		if tool.Name != "session_create" {
			continue
		}
		var s struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(tool.Schema, &s); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"from", "fork", "forkAt", "view", "id", "nativeTerminal", "terminalPrompt"} {
			if s.Properties[name] != nil {
				t.Errorf("unsupported field %s offered", name)
			}
		}
		for _, name := range []string{"copy", "prompt", "node"} {
			if s.Properties[name] == nil {
				t.Errorf("supported field %s missing", name)
			}
		}
		if len(a.offeredTools(true)) != 0 {
			t.Fatal("guest offered tools")
		}
		return
	}
	t.Fatal("create tool absent")
}
