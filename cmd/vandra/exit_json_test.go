package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestExitStatusSeparatesPortWarningsAndRedactsErrors(t *testing.T) {
	rows := []exitAgentStatus{
		{Agent: "a", State: "signed out"},
		{Agent: "b", State: "not installed"},
		{Agent: "c", State: "sign-in unknown"},
		{Agent: "d", State: "failed to open /private/synthetic"},
		{Agent: "exit", State: "Listen port changed"},
	}
	var out bytes.Buffer
	if err := writeExitStatusJSON(&out, rows, nil); err != nil {
		t.Fatal(err)
	}
	var status struct {
		Engines     []struct{ Agent, State string }
		PortChanged bool
	}
	if err := json.Unmarshal(out.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	want := []string{"signed out", "not installed", "sign-in unknown", "unavailable"}
	if !status.PortChanged || len(status.Engines) != len(want) || bytes.Contains(out.Bytes(), []byte("private")) {
		t.Fatal(out.String())
	}
	for i, e := range status.Engines {
		if e.Agent != rows[i].Agent || e.State != want[i] {
			t.Fatal(out.String())
		}
	}
}

func TestExitStatusWithoutEnginesOrRequests(t *testing.T) {
	var out bytes.Buffer
	if err := writeExitStatusJSON(&out, nil, nil); err != nil {
		t.Fatal(err)
	}
	type window struct {
		Requests, CacheRead, CacheWrite string
		RewriteRate                     json.RawMessage
	}
	var status struct {
		Engines             json.RawMessage
		PortChanged         json.RawMessage
		CacheHour, CacheDay window
	}
	if err := json.Unmarshal(out.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if string(status.Engines) != "[]" || string(status.PortChanged) != "false" {
		t.Fatal(out.String())
	}
	for _, w := range []window{status.CacheHour, status.CacheDay} {
		if w.Requests != "0" || w.CacheRead != "0" || w.CacheWrite != "0" || string(w.RewriteRate) != "null" {
			t.Fatal(out.String())
		}
	}
}
