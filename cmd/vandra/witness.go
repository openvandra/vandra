package main

import (
	"flag"
	"fmt"
	"slices"
)

// notForWitness are the flags that start what a witness does not run.
var notForWitness = []string{"agents", "plugin", "acp", "router-plugin", "admission-plugin", "provider-plugin", "provider-proxy-addr", "exit"}

// witnessOnly refuses a witness given a flag for what it does not run.
func witnessOnly(fl *flag.FlagSet) error {
	var err error
	fl.Visit(func(f *flag.Flag) {
		if err == nil && slices.Contains(notForWitness, f.Name) {
			err = fmt.Errorf("--witness runs no agents, Exit or plugins: drop --%s", f.Name)
		}
	})
	return err
}
