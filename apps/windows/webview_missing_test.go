package main

import (
	"errors"
	"testing"
)

func TestOnlyALookupThatFoundNothingMeansNoRuntime(t *testing.T) {
	if !webviewMissing("", nil) {
		t.Error("a PC with no runtime passed")
	}
	if webviewMissing("159.0.4402.78", nil) {
		t.Error("an installed runtime was taken for missing")
	}
	if webviewMissing("", errors.New("access is denied")) {
		t.Error("a failed lookup was taken for a missing runtime")
	}
}
