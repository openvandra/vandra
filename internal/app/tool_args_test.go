package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

// A tool's arguments are its method's request: what the request does not
// have is refused, naming what to pass instead where the argument was
// renamed, and the schema the agent is given names the request's fields.
func TestToolArgumentsAreTheMethodsRequest(t *testing.T) {
	var q apppb.BrowserAct
	if err := toolRequest("browser_act", json.RawMessage(`{"page":"p1","click":{"target":{"ref":"e3"}}}`), &q); err != nil || q.GetTab() != "p1" || q.GetClick().GetTarget().GetRef() != "e3" {
		t.Fatalf("decoded %v, %v", &q, err)
	}
	if err := toolRequest("browser_act", json.RawMessage(`{"page":"p1","action":"click"}`), &q); err == nil || !strings.Contains(err.Error(), "click") {
		t.Fatalf("renamed argument: %v", err)
	}
	if err := toolRequest("browser_outline", json.RawMessage(`{"page":"p1","nonsense":1}`), &apppb.BrowserOutlineRequest{}); err == nil || !strings.Contains(err.Error(), `"nonsense"`) {
		t.Fatalf("unknown argument: %v", err)
	}
	a := New()
	var schema struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	for _, tool := range a.offeredTools(nil, false) {
		if tool.Name != "browser_media" {
			continue
		}
		if err := json.Unmarshal(tool.Schema, &schema); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := schema.Properties["page"]; !ok || schema.Properties["camera"].Description == "" || len(schema.Required) != 1 || schema.Required[0] != "page" {
		t.Fatalf("browser_media schema: %+v", schema)
	}
}
