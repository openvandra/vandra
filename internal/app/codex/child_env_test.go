package codex

import (
	"strings"
	"testing"
)

func TestChildEnvCodex(t *testing.T) {
	for _, k := range []string{"CODEX_HOME", "OPENAI_API_KEY", "openai_base_url", "CODEX_API_KEY", "ANTHROPIC_MODEL", "CODEX_CI"} {
		t.Setenv(k, "synthetic-parent")
	}
	a := &Agent{Home: "/chosen"}
	homes := 0
	for _, entry := range a.env() {
		if strings.HasSuffix(entry, "=synthetic-parent") {
			t.Fatal("inherited parent agent settings")
		}
		if entry == "CODEX_HOME=/chosen" {
			homes++
		}
	}
	if homes != 1 {
		t.Fatal("missing explicit home")
	}
}
