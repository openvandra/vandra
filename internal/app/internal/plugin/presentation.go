package plugin

import "strings"

type Presentation struct {
	SettingsPage string            `json:"settingsPage,omitempty"`
	Category     string            `json:"category"`
	Icon         string            `json:"icon"`
	Description  map[string]string `json:"description"`
	Note         map[string]string `json:"note,omitempty"`
}

func validLabels(labels map[string]string, limit int) bool {
	if len(labels) > 16 || labels["en"] == "" {
		return false
	}
	for locale, text := range labels {
		if !validName(locale) || text == "" || len(text) > limit || !plain(text) {
			return false
		}
	}
	return true
}

func (p *Presentation) valid() bool {
	return (p.SettingsPage == "" || p.SettingsPage == "providers") && configName.MatchString(p.Category) && configName.MatchString(p.Icon) && validLabels(p.Description, 256) && (p.Note == nil || validLabels(p.Note, 512))
}

// Table edits a bounded list of comma-separated rows in a scalar setting.
// A separator starts its column, so a later column may contain earlier separators.
type Table struct {
	MaxRows int `json:"maxRows"`
	Columns []struct {
		Title     map[string]string `json:"title"`
		Initial   string            `json:"initial,omitempty"`
		Separator string            `json:"separator,omitempty"`
	} `json:"columns"`
}

func (t *Table) valid() bool {
	if t.MaxRows < 1 || t.MaxRows > 64 || len(t.Columns) < 2 || len(t.Columns) > 8 {
		return false
	}
	reserved := ","
	for i := len(t.Columns) - 1; i >= 0; i-- {
		c := t.Columns[i]
		if !validLabels(c.Title, 128) || len(c.Initial) > 128 || !plain(c.Initial) || strings.ContainsAny(c.Initial, reserved) {
			return false
		}
		if i == 0 {
			return c.Separator == ""
		}
		if len(c.Separator) != 1 || !strings.Contains("/=|:;", c.Separator) || strings.Contains(reserved, c.Separator) {
			return false
		}
		reserved += c.Separator
	}
	return true
}

func (t *Table) accepts(value string) bool {
	if value == "" {
		return true
	}
	if strings.Count(value, ",") >= t.MaxRows {
		return false
	}
	for row := range strings.SplitSeq(value, ",") {
		for _, c := range t.Columns[1:] {
			var ok bool
			_, row, ok = strings.Cut(row, c.Separator)
			if !ok {
				return false
			}
		}
	}
	return true
}
