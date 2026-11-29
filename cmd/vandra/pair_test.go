package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestPrintInvite(t *testing.T) {
	links := []string{
		"http://127.0.0.1:7985/#/networks/synthetic",
		"http://192.168.1.2:7985/#/networks/synthetic",
	}
	for _, links := range [][]string{links[:1], links} {
		var out bytes.Buffer
		if err := printInvite(&out, strings.Join(links, " ")); err != nil {
			t.Fatal(err)
		}
		want := "Open one of these within 10 minutes in the browser to pair, once:\n  " +
			strings.Join(links, "\n  ") + "\n"
		if out.String() != want {
			t.Fatalf("invite output: %q, want %q", out.String(), want)
		}
	}
	var out bytes.Buffer
	if err := printInvite(&out, links[0]+" code:AB2C3D4E"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), links[0]+"\nOr type AB2C-3D4E on your relay's page.\n") {
		t.Fatalf("invite output with a code: %q", out.String())
	}
}

func TestPairRequest(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--dir", "synthetic"}, "pair"},
		{[]string{"allow", "--dir", "synthetic", "001234"}, "pairing allow 001234"},
		{[]string{"deny", "--dir", "synthetic", "123456"}, "pairing deny 123456"},
	} {
		dir, request, err := pairRequest(tc.args)
		if err != nil || dir != "synthetic" || request != tc.want {
			t.Errorf("pair %v: %q, %q, %v", tc.args, dir, request, err)
		}
	}
	for _, args := range [][]string{
		{"extra"}, {"allow"}, {"deny"}, {"allow", "12345"}, {"allow", "1234567"},
		{"allow", "12a456"}, {"deny", "１２３４５６"}, {"deny", "123456", "extra"}, {"approve", "123456"},
	} {
		if _, _, err := pairRequest(args); err == nil {
			t.Errorf("pair %v accepted", args)
		}
	}
}
