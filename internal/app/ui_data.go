package app

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const uiDataCatalog = "urn:agentui:data:1"
const uiBasicCatalog = "https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json"

// The data catalog is closed. Never silently accept a styling or executable field.
func dataKeys(o map[string]any, keys ...string) error {
	for k := range o {
		if !slices.Contains(keys, k) {
			return invalid(fmt.Sprintf("unexpected data field %q", k))
		}
	}
	for _, k := range keys {
		if _, ok := o[k]; !ok {
			return invalid("missing data field " + k)
		}
	}
	return nil
}

type dataBudget struct{ chars int }

func (d *dataBudget) text(v any, field string) (string, error) {
	s, ok := v.(string)
	n := utf8.RuneCountInString(s)
	if !ok || field != "cell" && strings.TrimSpace(s) == "" || n > 96 || strings.IndexFunc(s, unicode.IsControl) >= 0 || strings.ContainsAny(s, "\u2028\u2029") {
		return "", invalid(field + " must be single-line text of at most 96 characters (labels cannot be blank)")
	}
	d.chars += n
	if d.chars > 4096 {
		return "", invalid("data text exceeds 4096 characters in total")
	}
	return s, nil
}

func (d *dataBudget) cell(v any, table bool) (string, error) {
	if v == nil {
		return "—", nil
	}
	if n, ok := v.(float64); ok && !math.IsInf(n, 0) && !math.IsNaN(n) {
		b, _ := json.Marshal(n)
		return string(b), nil
	}
	if table {
		return d.text(v, "cell")
	}
	return "", invalid("chart values must be a finite number or null")
}

func (d *dataBudget) table(c map[string]any) ([][]string, error) {
	if err := dataKeys(c, "id", "component", "title", "columns", "rows"); err != nil {
		return nil, err
	}
	columns, _ := c["columns"].([]any)
	rows, ok := c["rows"].([]any)
	if len(columns) == 0 || len(columns) > 6 {
		return nil, invalid("table needs 1 to 6 columns")
	}
	if !ok || len(rows) > 40 {
		return nil, invalid("table rows must be an array with at most 40 rows")
	}
	header := make([]string, len(columns))
	for j, v := range columns {
		s, err := d.text(v, "column")
		if err != nil {
			return nil, err
		}
		header[j] = s
	}
	grid := [][]string{header}
	for i, v := range rows {
		row, _ := v.([]any)
		if len(row) != len(columns) {
			return nil, invalid(fmt.Sprintf("row %d must match all %d columns", i+1, len(columns)))
		}
		fields := make([]string, len(columns))
		for j, x := range row {
			s, err := d.cell(x, true)
			if err != nil {
				return nil, err
			}
			fields[j] = s
		}
		grid = append(grid, fields)
	}
	return grid, nil
}

func (d *dataBudget) chart(c map[string]any) ([][]string, error) {
	if err := dataKeys(c, "id", "component", "title", "kind", "labels", "series"); err != nil {
		return nil, err
	}
	if c["kind"] != "line" && c["kind"] != "bar" {
		return nil, invalid("chart kind must be line or bar")
	}
	labels, ok := c["labels"].([]any)
	if !ok || len(labels) > 64 {
		return nil, invalid("chart labels must be an array with at most 64 points")
	}
	series, ok := c["series"].([]any)
	if !ok || len(series) > 3 || len(series) == 0 && len(labels) > 0 {
		return nil, invalid("chart needs 1 to 3 series or an empty dataset")
	}
	grid := [][]string{{"Label"}}
	for _, v := range labels {
		s, err := d.text(v, "label")
		if err != nil {
			return nil, err
		}
		grid = append(grid, []string{s})
	}
	for i, v := range series {
		item, _ := v.(map[string]any)
		if err := dataKeys(item, "name", "values"); err != nil {
			return nil, err
		}
		name, err := d.text(item["name"], "series name")
		if err != nil {
			return nil, err
		}
		grid[0] = append(grid[0], name)
		values, ok := item["values"].([]any)
		if !ok || len(values) != len(labels) {
			return nil, invalid(fmt.Sprintf("series %d needs %d values, one per label (maximum 64)", i+1, len(labels)))
		}
		for j, v := range values {
			s, err := d.cell(v, false)
			if err != nil {
				return nil, err
			}
			grid[j+1] = append(grid[j+1], s)
		}
	}
	return grid, nil
}

func dataSurface(envs []map[string]any, body map[string]any, sid string) (*uiToolOutput, error) {
	if len(envs) != 1 {
		return nil, invalid("the data catalog requires one complete createSurface message")
	}
	if err := dataKeys(body, "surfaceId", "catalogId", "components"); err != nil {
		return nil, err
	}
	parts, _ := body["components"].([]any)
	if len(parts) != 1 {
		return nil, invalid("the data catalog needs one component")
	}
	c, _ := parts[0].(map[string]any)
	if c["id"] != "root" {
		return nil, invalid("data component id must be root")
	}
	var d dataBudget
	title, err := d.text(c["title"], "title")
	if err != nil {
		return nil, err
	}
	var grid [][]string
	switch c["component"] {
	case "Table":
		grid, err = d.table(c)
	case "Chart":
		grid, err = d.chart(c)
		if err == nil {
			title += " (" + c["kind"].(string) + " chart)"
		}
	default:
		return nil, invalid("data component must be Table or Chart")
	}
	if err != nil {
		return nil, err
	}
	lines := []string{title}
	missing := false
	for _, r := range grid {
		missing = missing || slices.Contains(r, "—")
		lines = append(lines, strings.Join(r, " | "))
	}
	if len(grid) == 1 {
		lines = append(lines, "No data")
	}
	if missing {
		lines = append(lines, "— = missing")
	}
	text := strings.Join(lines, "\n")
	// Legacy renderers see a Basic Text surface. Native consumers opt in
	// to the richer data stream, without parsing the fallback.
	basic := map[string]any{"version": "1.0", "createSurface": map[string]any{"surfaceId": sid, "components": []any{map[string]any{"id": "root", "component": "Text", "text": text}}}}
	result := &uiToolOutput{Text: text, A2UI: uiToolPayload{Version: "1.0", SurfaceID: sid, Messages: []map[string]any{basic}, CatalogMessages: envs}}
	b, _ := json.Marshal(result)
	if len(b) > 64<<10 {
		return nil, invalid("data and text exceed 65536 encoded bytes, shorten the report")
	}
	return result, nil
}
