package app

import (
	"encoding/json"
	"github.com/openvandra/vandra/internal/apppb"
	"os"
	"strings"
	"testing"
)

func TestUIShowSharedVectors(t *testing.T) {
	b, err := os.ReadFile("../../testdata/a2ui/v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name    string
		Raw     string
		OK      bool
		Caption string
	}
	if err = json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			out, err := validateShowUI(c.Raw, "")
			if (err == nil) != c.OK {
				t.Fatalf("want valid %v, error %v", c.OK, err)
			}
			if err == nil {
				if c.Caption != "" && out.Text != "Actions: "+c.Caption {
					t.Fatalf("rendered %q, expected %q", out.Text, c.Caption)
				}
				data, _ := json.Marshal(out)
				if len(data) > 65536 {
					t.Fatal("oversized encoded result")
				}
			}
		})
	}
}
func TestUIShowOnlyMatchingResults(t *testing.T) {
	raw := `{"text":"not a result","a2ui":{"version":"1.0"}}`
	it := &apppb.Item{Kind: &apppb.Item_ToolResult{ToolResult: &apppb.ToolResult{CallId: "other", Output: raw}}}
	if turn, _ := readTurn(it); turn.GetText() != raw {
		t.Fatal("unrelated result replaced")
	}
	calls := uiCalls{}
	calls.note(&apppb.ToolCall{CallId: "card", NodeTool: "ui_show"})
	calls.note(&apppb.ToolCall{CallId: "other", Tool: "something_ui_show", NodeTool: "read"})
	if turn, _ := calls.render(it); turn.GetText() != raw {
		t.Fatal("wrong call ID consumed")
	}
	it.GetToolResult().CallId = "card"
	it.GetToolResult().Running = true
	if turn, _ := calls.render(it); turn.GetText() != raw {
		t.Fatal("running result replaced")
	}
	it.GetToolResult().Running = false
	if turn, _ := calls.render(it); turn.GetText() != "not a result" {
		t.Fatal("matching result was not summarized")
	}
}
func TestUIShowProgressiveText(t *testing.T) {
	f, _ := newMessagingFixture(t)
	call := func(raw string) string {
		got := f.call(sidA, "ui_show", map[string]any{"messages": raw})
		return got["text"].(string)
	}
	call(`[{"version":"1.0","createSurface":{"surfaceId":"order"}},{"version":"1.0","updateDataModel":{"surfaceId":"order","path":"/q","value":"Choose a city"}}]`)
	text := call(`{"version":"1.0","updateComponents":{"surfaceId":"order","components":[{"id":"root","component":"ChoicePicker","label":{"@path":"/q"},"options":[{"value":"one","label":"Boston"},{"value":"two","label":"Paris"}]}]}}`)
	for _, word := range []string{"Choose a city", "Boston", "Paris"} {
		if !strings.Contains(text, word) {
			t.Errorf("missing %s in %s", word, text)
		}
	}
}

func readCardResult(it *apppb.Item) (*apppb.ReadTurn, bool) {
	calls := uiCalls{}
	it.GetToolResult().CallId = "matched"
	calls.render(&apppb.Item{Kind: &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{CallId: "matched", NodeTool: "ui_show"}}})
	return calls.render(it)
}
func TestUIShowAtomicUpdate(t *testing.T) {
	var a App
	apply := func(payload string) (string, error) {
		out, err := validateShowUI(payload, "")
		if err != nil {
			t.Fatal(err)
		}
		err = a.foldUI(t.Context(), sidA, out)
		return out.Text, err
	}
	initial := `{"version":"1.0","createSurface":{"surfaceId":"s","dataModel":{"q":"Original"},"components":[{"id":"root","component":"Text","text":{"@path":"/q"}}]}}`
	if _, err := apply(initial); err != nil {
		t.Fatal(err)
	}
	update := func(value string) string {
		return `{"version":"1.0","updateDataModel":{"surfaceId":"s","path":"/other","value":"` + value + `"}}`
	}
	if _, err := apply(update(strings.Repeat("x", 32650))); err == nil {
		t.Fatal("accepted oversized combined stream")
	}
	if text, err := apply(update("ok")); err != nil || text != "Original" {
		t.Fatalf("lost original %q %v", text, err)
	}
	if _, err := apply("[" + initial + `,{"version":"1.0","deleteSurface":{"surfaceId":"s"}}]`); err != nil {
		t.Fatal(err)
	}
	if text, err := apply(update("after")); err == nil || text == "Original" {
		t.Fatal("restored deleted surface")
	}
}

func TestUIShowProjectedArrayDoesNotMutateHistory(t *testing.T) {
	raw := `[{"version":"1.0","createSurface":{"surfaceId":"s","dataModel":{"choices":["Original"]},"components":[{"id":"root","component":"Text","text":{"@path":"/choices/0"}}]}},{"version":"1.0","updateDataModel":{"surfaceId":"s","path":"/choices/0","value":"New"}}]`
	out, err := validateShowUI(raw, "")
	if err != nil || out.Text != "New" {
		t.Fatalf("wrong projection %+v %v", out, err)
	}
	first, _ := json.Marshal(out.A2UI.Messages[0])
	if !strings.Contains(string(first), "Original") {
		t.Fatal("mutated original envelope")
	}
}

func TestUIShowNeedsLiveBasicSurface(t *testing.T) {
	var a App
	apply := func(raw string) error {
		out, err := validateShowUI(raw, "")
		if err != nil {
			t.Fatal(err)
		}
		return a.foldUI(t.Context(), sidA, out)
	}
	for _, kind := range []string{"updateDataModel", "updateComponents"} {
		delta := `{"version":"1.0","` + kind + `":{"surfaceId":"metrics","path":"/q","value":"new","components":[{"id":"root","component":"Text","text":"new"}]}}`
		if err := apply(delta); err == nil || !strings.Contains(err.Error(), "createSurface") {
			t.Errorf("%s without base: %v", kind, err)
		}
		raw := dataEnvelope(map[string]any{"id": "root", "component": "Table", "title": "Totals", "columns": []string{"Day"}, "rows": [][]string{{"Tue"}}})
		if err := apply(raw); err != nil {
			t.Fatal(err)
		}
		if err := apply(delta); err == nil || !strings.Contains(err.Error(), "data card") {
			t.Errorf("changed a data card: %v", err)
		}
		if err := apply(`{"version":"1.0","deleteSurface":{"surfaceId":"metrics"}}`); err != nil {
			t.Fatal(err)
		}
		if err := apply(delta); err == nil {
			t.Error("updated a deleted card")
		}
	}
}
func TestUIShowTextReflectsVisibleDefaults(t *testing.T) {
	raw := `{"version":"1.0","createSurface":{"surfaceId":"form","dataModel":{"enable":true,"pick":["a","b","opaque"],"note":"Ready","name":"East"},"components":[
 {"id":"root","component":"Column","children":["c","pick","note","off","go"]},
 {"id":"c","component":"CheckBox","label":"Notify","value":{"@path":"/enable"}},
 {"id":"off","component":"CheckBox","label":"Share","value":false},
 {"id":"pick","component":"ChoicePicker","variant":"multipleSelection","value":{"@path":"/pick"},"options":[{"label":{"@path":"/name"},"value":"a"},{"label":"West","value":"b"},{"value":"opaque"},{"value":"blank","label":"  "}]},
 {"id":"note","component":"TextField","label":"Note","value":{"@path":"note"}},
 {"id":"go","component":"Button","child":"title"},{"id":"title","component":"Text","text":"Continue"},
 {"id":"hidden","component":"Text","text":"invisible"}
 ]}}`
	for _, hint := range []string{"", "Choose an option."} {
		out, err := validateShowUI(raw, hint)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(out.Text, hint) {
			t.Error("missing prefix")
		}
		for _, part := range []string{"[x] Notify", "[ ] Share", "- East (selected)", "- West (selected)", "Note: Ready", "Actions: Continue"} {
			if !strings.Contains(out.Text, part) {
				t.Errorf("missing %q in %q", part, out.Text)
			}
		}
		for _, bad := range []string{"opaque", "blank", "invisible"} {
			if strings.Contains(out.Text, bad) {
				t.Errorf("exposed %s", bad)
			}
		}
	}
	var a App
	first, _ := validateShowUI(raw, "")
	if err := a.foldUI(t.Context(), sidA, first); err != nil {
		t.Fatal(err)
	}
	next, err := validateShowUI(`{"version":"1.0","updateDataModel":{"surfaceId":"form","path":"/enable","value":false}}`, "Check again.")
	if err != nil {
		t.Fatal(err)
	}
	if err = a.foldUI(t.Context(), sidA, next); err != nil || !strings.HasPrefix(next.Text, "Check again.") || !strings.Contains(next.Text, "[ ] Notify") || !strings.Contains(next.Text, "Note: Ready") {
		t.Fatalf("merged summary %q %v", next.Text, err)
	}
}
func TestUIShowDescribesFreshQuestions(t *testing.T) {
	for _, tool := range New().offeredTools(nil, false) {
		if tool.Name == "ui_show" && strings.Contains(tool.Description, "new createSurface") && strings.Contains(tool.Description, "answered") {
			return
		}
	}
	t.Error("missing guidance on asking again")
}

func TestUIShowButtonCaptionLimitAndSummary(t *testing.T) {
	const raw = `{"version":"1.0","createSurface":{"surfaceId":"title","dataModel":{"action":"\u00a0  Preview\r\nrelease\n "},"components":[{"id":"root","component":"Button","child":"label"},{"id":"label","component":"Text","text":{"@path":"/action"}}]}}`
	out, err := validateShowUI(raw, "")
	if err != nil {
		t.Fatal(err)
	}
	if out.Text != "Actions: Preview release" {
		t.Errorf("unexpected caption %q", out.Text)
	}
	var app App
	if err = app.foldUI(t.Context(), sidA, out); err != nil {
		t.Fatal(err)
	}
	send := func(n int) error {
		v := strings.Repeat("界", n)
		next, e := validateShowUI(`{"version":"1.0","updateDataModel":{"surfaceId":"title","path":"/action","value":"`+v+`"}}`, "")
		if e != nil {
			return e
		}
		return app.foldUI(t.Context(), sidA, next)
	}
	if err = send(61); err == nil || !strings.Contains(err.Error(), "60") {
		t.Errorf("expected explicit limit on merged button, got %v", err)
	}
	if err = send(60); err != nil {
		t.Error(err)
	}
	for _, tool := range New().offeredTools(nil, false) {
		if tool.Name == "ui_show" && strings.Contains(tool.Description, "60 characters") {
			return
		}
	}
	t.Error("missing button length guidance")
}
