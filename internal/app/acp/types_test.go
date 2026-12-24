package acp

import (
	"encoding/json"
	"testing"
)

// A group is a heading, not a value one could choose.
func TestGroupedSelectValuesAreTheValuesInThem(t *testing.T) {
	var o ConfigOption
	if err := json.Unmarshal([]byte(`{"id":"model","type":"select","options":[
		{"value":"auto","name":"Auto"},
		{"group":"pro","name":"Pro","options":[{"value":"planner","name":"Planner","description":"Plans"},{"value":"fast","name":"Fast"}]}]}`), &o); err != nil {
		t.Fatal(err)
	}
	got := o.Options
	if len(got) != 3 || got[0].Value != "auto" || got[1].Value != "planner" || got[1].Description != "Plans" || got[2].Value != "fast" {
		t.Fatalf("values %+v", got)
	}
}
