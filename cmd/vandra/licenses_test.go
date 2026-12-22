package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestLicenses(t *testing.T) {
	var out strings.Builder
	if err := runLicenses(nil, &out); err != nil {
		t.Fatal(err)
	}
	for _, notice := range []string{
		"Vandra (AGPL-3.0)", "GNU AFFERO GENERAL PUBLIC LICENSE",
		"Apache License, Version 2.0", "go.etcd.io/raft/v3", "The etcd Authors",
		"Copyright 2026 Charmbracelet, Inc.", "This product includes software developed at CoreOS, Inc.",
	} {
		if !strings.Contains(out.String(), notice) {
			t.Errorf("missing %q", notice)
		}
	}
	// Match the complete upstream raft LICENSE, including the appendix.
	const digest = "cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30"
	for section := range strings.SplitSeq(out.String(), "\n\n\n") {
		if fmt.Sprintf("%x", sha256.Sum256([]byte("\n"+section+"\n"))) == digest {
			return
		}
	}
	t.Error("missing complete Apache License 2.0")
}

func TestLicensesRejectsArguments(t *testing.T) {
	if err := runLicenses([]string{"extra"}, io.Discard); err == nil {
		t.Fatal("accepted unexpected argument")
	}
}
