package bridge

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// A failure's cause says what failed, as Claude Code words it, and never
// any of the words: they may carry the conversation or a key.
func TestCauseSaysWhatFailedWithoutItsWords(t *testing.T) {
	secret := "sk-ant-synthetic-key the user's private prompt"
	for _, c := range []struct {
		msg    string
		class  string
		status int
		typ    string
	}{
		{`API Error: 529 {"type":"error","error":{"type":"overloaded_error","message":"` + secret + `"}}`, CauseOverloaded, 529, "overloaded_error"},
		{`API Error: 500 {"type":"error","error":{"type":"api_error","message":"` + secret + `"}}`, CauseAPI, 500, "api_error"},
		{"API Error: 400 Prompt is too long: 1234 tokens > 1000 maximum " + secret, CauseTooLong, 400, ""},
		{"API Error: Server error mid-response. " + secret, CauseStreamCut, 0, ""},
		{"API Error: Request timed out. " + secret, CauseUpstreamTimeout, 0, ""},
		{"API Error: Connection error. " + secret, CauseConnection, 0, ""},
		{"API Error: 500 mux: stream reset by remote side (code 0) " + secret, CauseLinkLost, 500, ""},
		{secret, CauseUnknown, 0, ""},
	} {
		got := ParseCause(c.msg)
		if got.Class != c.class || got.Status != c.status || got.Type != c.typ {
			t.Errorf("%q: got %+v", c.msg, got)
		}
		if line := fmt.Sprint(got.Attrs()...); strings.Contains(line, "sk-ant") || strings.Contains(line, "private") {
			t.Errorf("%q: the cause carries its words: %s", c.msg, line)
		}
	}
	exited := ExitCause(fmt.Errorf("claude: exited (signal: killed): %s API Error: 529 overloaded", secret))
	if exited.Class != CauseEngineExited || exited.Exit != "signal: killed" || exited.Status != 529 || strings.Contains(fmt.Sprint(exited.Attrs()...), "sk-ant") {
		t.Errorf("exit %+v", exited)
	}
	hidden := FailureCause(&apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY, Message: "the Exit's model is overloaded; try again shortly"})
	if hidden.Class != CauseOverloaded {
		t.Errorf("hidden %+v", hidden)
	}
	if got := (Cause{Class: CauseModelStart, Waited: 2 * time.Minute}).Attrs(); fmt.Sprint(got...) != "causetimeout_model_startwaited2m0s" {
		t.Errorf("attrs %v", got)
	}
}

func TestUnknownFieldsStayPrivate(t *testing.T) {
	for _, c := range []Cause{ParseCause(`{"type":"private_error"}`), ExitCause(fmt.Errorf("exited (signal: private)"))} {
		if strings.Contains(fmt.Sprint(c.Attrs()...), "private") {
			t.Fatal("arbitrary field logged")
		}
	}
	for _, kind := range []apppb.BridgeErrorKind{apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA, apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_AUTH, apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED} {
		f := EngineFailure(&apppb.BridgeError{Kind: kind, Message: "private"})
		if f.Kind != kind || strings.Contains(f.Message, "private") {
			t.Fatal("classification lost or message forwarded")
		}
	}
}
