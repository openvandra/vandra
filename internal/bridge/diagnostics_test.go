package bridge

import (
	"bytes"
	"log/slog"
	"slices"
	"strings"
	"testing"
)

func TestExitDiagnostics(t *testing.T) {
	var b bytes.Buffer
	log := slog.New(FilterDiagnostics(slog.NewTextHandler(&b, nil))).With("cause", "PRIVATE")
	log.Warn("PRIVATE", "status", 400)
	log.Info("exit request received", "request", "badPRIVATE", "read_ms", 12, "resume", "PRIVATE")
	log.Warn("exit turn failed", "cause", "auth", "took", "PRIVATE")
	if s := b.String(); strings.Contains(s, "PRIVATE") || !strings.Contains(s, "read_ms=12") || !strings.Contains(s, "cause=auth") {
		t.Fatal(s)
	}
}

// An offer's refusal reaches diagnostics as one of its reasons, and
// nothing else.
func TestOfferRefusalDiagnostics(t *testing.T) {
	for _, reason := range append(slices.Clone(offerRefusals), "PRIVATE") {
		var b bytes.Buffer
		slog.New(FilterDiagnostics(slog.NewTextHandler(&b, nil))).Info("exit offer refused", "reason", reason, "label", "PRIVATE")
		s := b.String()
		if strings.Contains(s, "PRIVATE") || !strings.Contains(s, "exit offer refused") || (reason != "PRIVATE") != strings.Contains(s, "reason="+reason) {
			t.Fatalf("%s: %s", reason, s)
		}
	}
}

func TestQuietEnv(t *testing.T) {
	env := QuietEnv([]string{"DEBUG=x", "DEBUG_MORE=x", "ANTHROPIC_LOG=x", "CLAUDE_CODE_DEBUG_FILE=x", "RUST_LOG=trace", "OTEL_SERVICE_NAME=x", "NODE_OPTIONS=--heapsnapshot-signal=SIGUSR2", "node_debug=x", "NODE_V8_COVERAGE=/coverage", "NODE_REDIRECT_WARNINGS=/warnings", "NODE_REPL_HISTORY=/history", "Home=x", "rust_log=x"})
	if !slices.Equal(env, []string{"Home=x", "RUST_LOG=warn"}) {
		t.Fatal(env)
	}
}
