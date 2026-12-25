package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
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

func TestGrantJSONEntriesAndDecimalFields(t *testing.T) {
	grants := []*apppb.ExitGrant{
		{Entries: []*apppb.ExitEntry{{Agent: "a"}, {Agent: "b", Provider: "p"}},
			ExpiresMs: 101, RedeemByMs: 99, Turns: 1<<63 + 1, InputTokens: 1<<53 + 1, OutputTokens: 35, CacheWriteTokens: 37,
			CacheHour: &apppb.CacheWindow{Requests: 1, CacheRead: 2, CacheWrite: 3},
			CacheDay:  &apppb.CacheWindow{Requests: 4, CacheRead: 5, CacheWrite: 6}},
		{},
	}
	var out bytes.Buffer
	if err := writeExitGrantsJSON(&out, grants, 100); err != nil {
		t.Fatal(err)
	}
	type window struct{ Requests, CacheRead, CacheWrite string }
	var rows []struct {
		Entries                                                                   []map[string]string
		ExpiresMs, RedeemByMs, Turns, InputTokens, OutputTokens, CacheWriteTokens string
		CacheHour, CacheDay                                                       window
	}
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[1].Entries == nil || len(rows[1].Entries) != 0 {
		t.Fatal(out.String())
	}
	first := rows[0]
	want := []map[string]string{{"agent": "a", "provider": ""}, {"agent": "b", "provider": "p"}}
	if !reflect.DeepEqual(first.Entries, want) {
		t.Fatalf("entries: %v", first.Entries)
	}
	if first.ExpiresMs != "101" || first.RedeemByMs != "99" || first.Turns != "9223372036854775809" ||
		first.InputTokens != "9007199254740993" || first.OutputTokens != "35" || first.CacheWriteTokens != "37" ||
		first.CacheHour != (window{"1", "2", "3"}) || first.CacheDay != (window{"4", "5", "6"}) {
		t.Fatal(out.String())
	}
}
