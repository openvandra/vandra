package plugin

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Config is compiled only from a shipped manifest. Each view contains
// just the declaration a caller at that scope can see.
type Config struct {
	Revision      string
	Node, Session *ConfigView
}

type ConfigView struct {
	JSON   []byte
	Names  []string
	Fields map[string]*ConfigField
}

type configSchema struct {
	Type       string                  `json:"type"`
	Properties map[string]*ConfigField `json:"properties"`
	Required   []string                `json:"required,omitempty"`
	UI         struct {
		Version int           `json:"version"`
		Groups  []configGroup `json:"groups,omitempty"`
	} `json:"x-ui"`
}

type configGroup struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Advanced bool   `json:"advanced,omitempty"`
}

type ConfigField struct {
	Type        string   `json:"type"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Default     any      `json:"default,omitempty"`
	Minimum     *int64   `json:"minimum,omitempty"`
	Maximum     *int64   `json:"maximum,omitempty"`
	MaxLength   *int     `json:"maxLength,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Secret      bool     `json:"secret,omitempty"`
	Required    bool     `json:"-"`
	UI          struct {
		Group       string   `json:"group,omitempty"`
		Advanced    bool     `json:"advanced,omitempty"`
		Scopes      []string `json:"scopes"`
		Unit        string   `json:"unit,omitempty"`
		Table       *Table   `json:"table,omitempty"`
		Control     string   `json:"control,omitempty"`
		Provider    string   `json:"provider,omitempty"`
		VisibleWhen *struct {
			Field  string `json:"field"`
			Equals any    `json:"equals"`
		} `json:"visibleWhen,omitempty"`
	} `json:"x-ui"`
}

// Keep the flat subset within admission's limits. With no nested
// properties this also bounds the schema to 25 nodes and depth one.
const (
	maxConfigSchema = 4096
	maxConfigFields = 24
	MaxConfigBytes  = 6000
	safeInteger     = 1<<53 - 1
)

var configName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,47}$`)
var (
	errConfig            = errors.New("invalid plugin configuration")
	ErrSecretNotEditable = errors.New("this setting cannot be changed here yet")
)

func compileConfig(raw []byte) (*Config, error) {
	var s configSchema
	if len(raw) > maxConfigSchema || !configJSON(raw, &s, true) || s.Type != "object" || s.UI.Version != 1 ||
		len(s.Properties) == 0 || len(s.Properties) > maxConfigFields || len(s.UI.Groups) > maxConfigFields {
		return nil, errConfig
	}
	groups := map[string]bool{}
	for _, g := range s.UI.Groups {
		if groups[g.ID] || !configName.MatchString(g.ID) || !validName(g.Title) {
			return nil, errConfig
		}
		groups[g.ID] = true
	}
	for name, f := range s.Properties {
		if !configName.MatchString(name) || !f.valid(groups) {
			return nil, fmt.Errorf("%w: property %q", errConfig, name)
		}
	}
	for _, name := range s.Required {
		f := s.Properties[name]
		if f == nil || f.Required || f.Secret {
			return nil, errConfig
		}
		f.Required = true
	}
	sum := sha256.Sum256(raw)
	cfg := &Config{Revision: hex.EncodeToString(sum[:])}
	var err error
	if cfg.Node, err = s.view("node"); err != nil {
		return nil, err
	}
	if cfg.Session, err = s.view("session"); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (s configSchema) view(scope string) (*ConfigView, error) {
	fields := map[string]*ConfigField{}
	groups := map[string]bool{}
	s.Required = nil
	for name, f := range s.Properties {
		if slices.Contains(f.UI.Scopes, scope) {
			fields[name] = f
			groups[f.UI.Group] = true
			if f.Required {
				s.Required = append(s.Required, name)
			}
		}
	}
	if len(fields) == 0 {
		return nil, nil
	}
	slices.Sort(s.Required)
	s.Properties = fields
	s.UI.Groups = slices.DeleteFunc(slices.Clone(s.UI.Groups), func(g configGroup) bool { return !groups[g.ID] })
	for _, f := range fields {
		if f.UI.Control == "model" {
			p := fields[f.UI.Provider]
			if p == nil || p.UI.Control != "provider" {
				return nil, errConfig
			}
		}
		// Follow each chain in this view, rejecting missing links and cycles.
		for n := 0; f.UI.VisibleWhen != nil; n++ {
			when := f.UI.VisibleWhen
			f = fields[when.Field]
			if n >= len(fields) || f == nil || f.Secret || !f.Accepts(when.Equals) {
				return nil, errConfig
			}
		}
	}
	b, err := json.Marshal(s)
	if err != nil || len(b) > maxConfigSchema {
		return nil, errConfig
	}
	return &ConfigView{JSON: b, Names: slices.Sorted(maps.Keys(fields)), Fields: fields}, nil
}

func plain(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	})
}

func (f *ConfigField) valid(groups map[string]bool) bool {
	ui := f.UI
	if (ui.Control == "table") != (ui.Table != nil) || ui.Table != nil && !ui.Table.valid() {
		return false
	}
	if !validName(f.Title) || len(f.Description) > 256 || !plain(f.Description) ||
		ui.Group != "" && !groups[ui.Group] || !unique(ui.Scopes, 2) ||
		ui.Provider != "" && ui.Control != "model" || ui.Unit != "" && (f.Type != "integer" || !validName(ui.Unit)) {
		return false
	}
	for _, scope := range ui.Scopes {
		if scope != "node" && scope != "session" {
			return false
		}
	}
	if f.Type != "integer" && (f.Minimum != nil || f.Maximum != nil) ||
		f.Type != "string" && (f.Secret || f.Enum != nil || f.MaxLength != nil || ui.Control != "") {
		return false
	}
	switch f.Type {
	case "boolean":
	case "integer":
		lo, hi := int64(-safeInteger), int64(safeInteger)
		if f.Minimum != nil {
			lo = *f.Minimum
		}
		if f.Maximum != nil {
			hi = *f.Maximum
		}
		if lo < -safeInteger || hi > safeInteger || lo > hi {
			return false
		}
	case "string":
		if f.MaxLength == nil || *f.MaxLength < 1 || *f.MaxLength > 4096 {
			return false
		}
		if f.Secret && (f.Default != nil || f.Enum != nil || ui.Control != "") {
			return false
		}
		if ui.Control != "" && (ui.Control != "provider" && ui.Control != "model" && ui.Control != "table" || f.Enum != nil || f.Default != nil) {
			return false
		}
		if f.Enum != nil && !unique(f.Enum, 16) {
			return false
		}
		for _, v := range f.Enum {
			if len(v) > *f.MaxLength || !plain(v) {
				return false
			}
		}
	default:
		return false
	}
	return f.Default == nil || f.Accepts(f.Default)
}

func unique(items []string, limit int) bool {
	if len(items) == 0 || len(items) > limit {
		return false
	}
	for i, s := range items {
		if slices.Contains(items[:i], s) {
			return false
		}
	}
	return true
}

// Accepts checks a non-secret scalar. Numbers retain their exact decimal
// representation until their integer syntax and bounds have been checked.
func (f *ConfigField) Accepts(value any) bool {
	switch v := value.(type) {
	case bool:
		return f.Type == "boolean"
	case json.Number:
		n, err := v.Int64()
		return err == nil && string(v) == strconv.FormatInt(n, 10) && f.Type == "integer" &&
			n >= -safeInteger && n <= safeInteger &&
			(f.Minimum == nil || n >= *f.Minimum) && (f.Maximum == nil || n <= *f.Maximum)
	case string:
		return f.Type == "string" && !f.Secret && len(v) <= *f.MaxLength && plain(v) &&
			(len(f.Enum) == 0 || slices.Contains(f.Enum, v)) && (f.UI.Control == "" || f.UI.Control == "table" || v != "") && (f.UI.Table == nil || f.UI.Table.accepts(v))
	}
	return false
}

func (v *ConfigView) Visible(name string, effective map[string]any) bool {
	for f := v.Fields[name]; f.UI.VisibleWhen != nil; {
		w := f.UI.VisibleWhen
		if effective[w.Field] != w.Equals {
			return false
		}
		f = v.Fields[w.Field]
	}
	return true
}

func (v *ConfigView) Patch(raw []byte, unset []string) (map[string]any, error) {
	set := map[string]any{}
	if len(raw) > MaxConfigBytes || len(raw) > 0 && !configJSON(raw, &set, false) ||
		len(set)+len(unset) == 0 || len(set)+len(unset) > len(v.Fields) {
		return nil, errConfig
	}
	for name, value := range set {
		f := v.Fields[name]
		if f == nil {
			return nil, errConfig
		}
		if f.Secret {
			return nil, ErrSecretNotEditable
		}
		if !f.Accepts(value) {
			return nil, errConfig
		}
	}
	for _, name := range unset {
		_, dup := set[name]
		f := v.Fields[name]
		if dup || f == nil {
			return nil, errConfig
		}
		if f.Secret {
			return nil, ErrSecretNotEditable
		}
		set[name] = nil
	}
	return set, nil
}

// The standard decoder otherwise accepts null, duplicate keys and
// case-insensitive matches for struct tags.
func configJSON(raw []byte, dst any, schema bool) bool {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if !configTokens(d, 0, schema) {
		return false
	}
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	d.UseNumber()
	return d.Decode(dst) == nil
}

func configTokens(d *json.Decoder, depth int, rules bool) bool {
	t, err := d.Token()
	if err != nil || t == nil || depth > 8 {
		return false
	}
	if t != json.Delim('{') && t != json.Delim('[') {
		return true
	}
	seen := map[string]bool{}
	for d.More() {
		var key string
		if t == json.Delim('{') {
			k, _ := d.Token()
			key = k.(string)
			if seen[key] {
				return false
			}
			seen[key] = true
			if rules {
				switch key {
				case "properties", "type", "required", "x-ui", "version", "groups", "id", "title", "advanced", "description", "minimum", "maximum", "maxLength", "secret", "enum", "default", "scopes", "unit", "control", "group", "provider", "visibleWhen", "field", "equals", "table", "columns", "maxRows", "initial", "separator":
				default:
					return false
				}
			}
		}
		// Property names and localized column titles use plugin-defined keys.
		freeKeys := key == "properties" && depth == 0 || key == "title" && depth == 6
		if !configTokens(d, depth+1, !freeKeys) {
			return false
		}
	}
	_, err = d.Token()
	return err == nil
}
