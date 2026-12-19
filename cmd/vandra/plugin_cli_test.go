package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"io"
	"strings"
	"testing"
)

// fakeGrants answers plugin.grant as a Node does for a critical
// permission, recording each request and the op it went under.
type fakeGrants struct {
	sent []map[string]any
	ops  []string
}

func (f *fakeGrants) call(name, op string, body []byte) ([]byte, error) {
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	f.sent = append(f.sent, m)
	f.ops = append(f.ops, op)
	if m["proposal"] != nil {
		return []byte(`{"tier":"critical","expiresMs":"1800000000000"}`), nil
	}
	return []byte(`{"proposal":"p1","tier":"critical","risk":"call management methods"}`), nil
}

func grantCLI(t *testing.T, typed string, args ...string) (*fakeGrants, error) {
	t.Helper()
	f := &fakeGrants{}
	fl := flag.NewFlagSet("plugin grant", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	err := pluginSubcommand("grant", fl, args, f.call, bufio.NewReader(strings.NewReader(typed+"\n")), io.Discard, io.Discard)
	return f, err
}

func TestPluginGrantConfirmsOnlyWhatWasTyped(t *testing.T) {
	// Permanence is typed in the same confirmation, or nothing is sent.
	f, err := grantCLI(t, "sticky", "--permanent", "sticky", "api.manage")
	if err == nil || len(f.sent) != 1 {
		t.Fatalf("permanent grant confirmed without typing it: %v %v", err, f.sent)
	}
	f, err = grantCLI(t, "sticky permanent", "--permanent", "sticky", "api.manage")
	if err != nil || len(f.sent) != 2 {
		t.Fatalf("permanent grant: %v %v", err, f.sent)
	}
	if c := f.sent[1]; c["proposal"] != "p1" || c["typed"] != "sticky" || c["permanent"] != true {
		t.Errorf("confirmation sent: %v", c)
	}
	if f, err := grantCLI(t, "", "--confirm", "other", "sticky", "api.manage"); err == nil || len(f.sent) != 1 {
		t.Errorf("confirmed with another id: %v %v", err, f.sent)
	}
}

// A command sent again runs once under its op: a grant's confirmation
// goes under an op of its own, or the Node would answer it with the
// proposal; a retry under the same --op sends the same ops; without one,
// an op is drawn.
func TestPluginGrantSendsEachCallUnderItsOwnOp(t *testing.T) {
	f, err := grantCLI(t, "sticky", "--op", "g1", "sticky", "api.manage")
	if err != nil || len(f.ops) != 2 || f.ops[0] != "g1" || f.ops[1] != "g1"+confirmSuffix {
		t.Fatalf("ops sent: %v %v", f.ops, err)
	}
	drawn, err := grantCLI(t, "sticky", "sticky", "api.manage")
	if err != nil || drawn.ops[0] == "" || drawn.ops[1] == drawn.ops[0] {
		t.Fatalf("drawn ops: %v %v", drawn.ops, err)
	}
	if f, err := grantCLI(t, "sticky", "--op", strings.Repeat("a", 60), "sticky", "api.manage"); err == nil || len(f.sent) != 0 {
		t.Errorf("an op too long for its confirmation was sent: %v %v", f.ops, err)
	}
}
