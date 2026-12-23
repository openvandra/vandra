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

func TestPluginGrantRejectsAmbiguousInputs(t *testing.T) {
	for _, arg := range []string{"--scope=", "--scope==A", "--scope=node=", "--scope=network=", "--scope=node=A=B", "--for=1ns", "--for=0", "--for=-1s", "--for=999ms", "--for=999999999999h"} {
		if f, err := grantCLI(t, "sticky", arg, "sticky", "api.manage"); err == nil || len(f.sent) != 0 {
			t.Errorf("sent %s", arg)
		}
	}
	if f, err := grantCLI(t, "sticky"+strings.Repeat(" ", 5000), "sticky", "api.manage"); err == nil || len(f.sent) != 1 {
		t.Fatal("oversized confirmation accepted")
	}
	var out strings.Builder
	f := &fakeGrants{}
	err := pluginSubcommand("grant", flag.NewFlagSet("grant", flag.ContinueOnError), []string{"--scope=node=A", "--for=1h", "--confirm=sticky", "sticky", "api.manage"}, f.call, nil, &out, io.Discard)
	if err != nil || !strings.Contains(out.String(), "call management methods") || len(f.sent) != 2 || f.sent[1]["scopeId"] != "A" || f.sent[1]["forMs"] != float64(3600000) {
		t.Fatal(err, out.String(), f.sent)
	}
}

func TestPluginOpLookupAndCommandLength(t *testing.T) {
	f := &fakeGrants{}
	run := func(sub string, args ...string) error {
		return pluginSubcommand(sub, flag.NewFlagSet(sub, flag.ContinueOnError), args, f.call, nil, io.Discard, io.Discard)
	}
	if err := run("op", "X", "--node", "N", "--ack"); err != nil || len(f.sent) != 1 || f.sent[0]["op"] != "X" || f.sent[0]["ack"] != true || f.sent[0]["node"] != "N" || f.ops[0] != "" {
		t.Fatal(err, f.sent)
	}
	if err := run("restart", "--op", strings.Repeat("a", 64), "sticky"); err != nil {
		t.Fatal(err)
	}
}
