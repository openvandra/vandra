package main

import (
	"flag"
	"slices"
	"testing"
)

func TestExitFlagPreservesOmissionAndServiceSetting(t *testing.T) {
	for _, value := range []string{"", "true", "false"} {
		t.Run(value, func(t *testing.T) {
			fl := flag.NewFlagSet("node", flag.ContinueOnError)
			opts := nodeFlags(fl)
			var args []string
			if value != "" {
				args = []string{"--exit=" + value}
			}
			if err := fl.Parse(args); err != nil {
				t.Fatal(err)
			}
			if (opts.exit.value == nil) != (value == "") {
				t.Fatal("omission not preserved")
			}
			service := &service{}
			if err := service.configureNode(opts); err != nil {
				t.Fatal(err)
			}
			if value != "" && !slices.Contains(service.args, "--exit="+value) {
				t.Fatalf("service lost setting: %v", service.args)
			}
			if value == "" && (slices.Contains(service.args, "--exit=true") || slices.Contains(service.args, "--exit=false")) {
				t.Fatal("service fixed the default")
			}
		})
	}
}
