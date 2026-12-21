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
// permission, recording each request.
type fakeGrants struct{ sent []map[string]any }

func (f *fakeGrants) call(name string, body []byte) ([]byte, error) {
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	f.sent = append(f.sent, m)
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
	err := pluginSubcommand("grant", fl, args, f.call, bufio.NewReader(strings.NewReader(typed+"\n")), io.Discard)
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
