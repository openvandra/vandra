package main

import (
	"flag"
	"slices"
	"testing"
)

func TestLANFlagsAndServiceArguments(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{"default", nil, false},
		{"enabled", []string{"--lan"}, true},
		{"disabled", []string{"--lan=false"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fl := flag.NewFlagSet("node", flag.ContinueOnError)
			opts := nodeFlags(fl)
			if err := fl.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			if *opts.lan != tc.want {
				t.Fatalf("LAN flag = %v, want %v", *opts.lan, tc.want)
			}
			s, _ := testService(t, nil)
			if err := s.configureNode(opts); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(s.args, "--lan") != tc.want {
				t.Fatalf("service LAN arguments: %q", s.args)
			}
		})
	}
}
