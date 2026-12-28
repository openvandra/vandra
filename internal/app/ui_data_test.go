package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func dataEnvelope(c any) string {
	b, _ := json.Marshal(c)
	return fmt.Sprintf(`{"version":"1.0","createSurface":{"surfaceId":"metrics","catalogId":"urn:agentui:data:1","components":[%s]}}`, b)
}

func TestUIShowDataPreservesTextForReaders(t *testing.T) {
	for _, kind := range []string{"line", "bar", "Table"} {
		t.Run(kind, func(t *testing.T) {
			comp := map[string]any{"id": "root", "component": "Chart", "title": "Daily totals", "kind": kind,
				"labels": []string{"Mon", "Tue", "Wed"}, "series": []any{map[string]any{"name": "East", "values": []any{-15, nil, 3.5}}, map[string]any{"name": "West", "values": []any{0, 1e300, 1e-300}}}}
			if kind == "Table" {
				comp = map[string]any{"id": "root", "component": "Table", "title": "Daily totals", "columns": []string{"Day", "East", "West"}, "rows": [][]any{{"Mon", -15, 0}, {"Tue", nil, 1e300}, {"Wed", 3.5, 1e-300}}}
			}
			out, err := validateShowUI(dataEnvelope(comp), "A short hint")
			if err != nil {
				t.Fatal(err)
			}
			for _, word := range []string{"A short hint", "Daily totals", "Mon", "Tue", "Wed", "West", "East", "-15", "3.5", "1e+300", "1e-300", "—"} {
				if !strings.Contains(out.Text, word) {
					t.Errorf("missing %s in %s", word, out.Text)
				}
			}
			legacy, _ := json.Marshal(out.A2UI.Messages)
			if !strings.Contains(string(legacy), `"component":"Text"`) || !strings.Contains(string(legacy), "Daily totals") {
				t.Errorf("legacy result %s", legacy)
			}
			b, _ := json.Marshal(out)
			if !strings.Contains(string(b), `"catalogMessages"`) {
				t.Error("missing native stream")
			}
			turn, ok := readCardResult(&apppb.Item{Kind: &apppb.Item_ToolResult{ToolResult: &apppb.ToolResult{Output: string(b)}}})
			if !ok || turn.GetText() != out.Text {
				t.Errorf("bad reader output %v", turn)
			}
		})
	}
}

func TestUIShowDataLimitsAndSecurity(t *testing.T) {
	names := func(n int) []string {
		a := make([]string, n)
		for i := range a {
			a[i] = fmt.Sprint("Day ", i)
		}
		return a
	}
	group := map[string]any{"name": "East", "values": []any{2}}
	for _, tc := range []struct {
		key   string
		value any
		want  string
	}{
		{"columns", names(7), "6"}, {"columns", []string{}, "6"}, {"rows", make([]any, 41), "40"}, {"rows", [][]any{{1, 2}}, "column"},
		{"labels", names(65), "64"}, {"series", []any{group, group, group, group}, "3"}, {"series", []any{map[string]any{"name": "A", "values": []any{"NaN"}}}, "number"},
		{"series", []any{map[string]any{"name": "A", "values": []any{}}}, "values"},
		{"series", []any{map[string]any{"name": "A", "values": []any{1}, "color": "red"}}, "color"},
		{"title", strings.Repeat("界", 97), "96"}, {"style", "x", "style"}, {"code", "x", "code"}, {"kind", "pie", "kind"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			c := map[string]any{"id": "root", "component": "Chart", "title": "Growth", "labels": []string{"M"}, "kind": "bar", "series": []any{group}}
			if tc.key == "columns" || tc.key == "rows" {
				c = map[string]any{"id": "root", "component": "Table", "title": "Summary", "columns": []string{"Count"}, "rows": [][]any{{1}}}
			}
			c[tc.key] = tc.value
			if _, err := validateShowUI(dataEnvelope(c), ""); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q for %s, got %v", tc.want, tc.key, err)
			}
		})
	}
	table := map[string]any{"id": "root", "component": "Table", "columns": []string{"East", "West"}, "rows": []any{}, "title": "Report"}
	raw := dataEnvelope(table)
	for _, bad := range []string{"NaN", "Infinity", "1e9999"} {
		if _, err := validateShowUI(strings.Replace(raw, `"rows":[]`, `"rows":[[1,`+bad+`]]`, 1), ""); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, bad := range []string{strings.Replace(raw, "urn:agentui:data:1", "urn:agentui:data:2", 1), strings.Replace(raw, "urn:agentui:data:1", "basic", 1), raw + "\n" + raw, `{"version":"1.0","createSurface":{"surfaceId":"s","components":[{"id":"root","component":"TextField","variant":"password"}]}}`} {
		if _, err := validateShowUI(bad, ""); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if out, err := validateShowUI(raw, ""); err != nil || !strings.Contains(out.Text, "No data") {
		t.Errorf("empty table %v %v", out, err)
	}
	rows := [][]string{}
	for i := 0; i < 40; i++ {
		rows = append(rows, []string{strings.Repeat("x", 60), fmt.Sprint("Row ", i)})
	}
	table["rows"] = rows
	if out, err := validateShowUI(dataEnvelope(table), ""); err != nil {
		t.Fatal(err)
	} else {
		b, _ := json.Marshal(out)
		turn, _ := readCardResult(&apppb.Item{Kind: &apppb.Item_ToolResult{ToolResult: &apppb.ToolResult{Output: string(b)}}})
		if !strings.Contains(turn.GetText(), "Row 39") {
			t.Fatal("reader cut the last row")
		}
	}
	for _, r := range rows {
		r[1] = strings.Repeat("w", 80)
	}
	if _, err := validateShowUI(dataEnvelope(table), ""); err == nil || !strings.Contains(err.Error(), "4096") {
		t.Errorf("missing total character error %v", err)
	}
}

func TestUIShowGuestHasNoTools(t *testing.T) {
	f, _ := newMessagingFixture(t)
	if len(f.app.offeredTools(nil, true)) != 0 {
		t.Fatal("guest tools must be empty")
	}
}
