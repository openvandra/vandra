package admission

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"unicode/utf8"
)

// Schema is the bounded configuration vocabulary shared with admission plugins.
type Schema struct {
	Type        string             `json:"type"`
	Title       string             `json:"title,omitempty"`
	Description string             `json:"description,omitempty"`
	Properties  map[string]*Schema `json:"properties,omitempty"`
	Required    []string           `json:"required,omitempty"`
	Items       *Schema            `json:"items,omitempty"`
	Enum        []string           `json:"enum,omitempty"`
	MaxLength   int                `json:"maxLength,omitempty"`
	MaxItems    int                `json:"maxItems,omitempty"`
	Secret      bool               `json:"secret,omitempty"`
}

var fieldName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,47}$`)
var ErrConfiguration = errors.New("admission: invalid configuration")

func DecodeSchema(raw []byte) (*Schema, error) {
	if len(raw) > 4096 {
		return nil, errors.New("admission: schema too large")
	}
	var s Schema
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&s) != nil || d.Decode(new(any)) != io.EOF {
		return nil, errors.New("admission: invalid schema")
	}
	count := 0
	if s.Type != "object" || validateSchema(&s, 0, &count) != nil {
		return nil, errors.New("admission: invalid schema")
	}
	return &s, nil
}
func validateSchema(s *Schema, depth int, count *int) error {
	*count++
	if s == nil || depth > 3 || *count > 48 || len(s.Title) > 128 || len(s.Description) > 256 || !utf8.ValidString(s.Title+s.Description) {
		return ErrConfiguration
	}
	if s.Type != "object" && (len(s.Properties) > 0 || len(s.Required) > 0) || s.Type != "array" && (s.Items != nil || s.MaxItems != 0) || s.Type != "string" && (s.MaxLength != 0 || s.Secret || len(s.Enum) > 0) {
		return ErrConfiguration
	}
	switch s.Type {
	case "object":
		if len(s.Properties) > 24 || depth > 0 && depth != 2 {
			return ErrConfiguration
		}
		for k, v := range s.Properties {
			if !fieldName.MatchString(k) || validateSchema(v, depth+1, count) != nil {
				return ErrConfiguration
			}
		}
		seen := map[string]bool{}
		for _, k := range s.Required {
			if s.Properties[k] == nil || seen[k] {
				return ErrConfiguration
			}
			seen[k] = true
		}
	case "array":
		if depth != 1 || s.Items == nil || s.Items.Type != "object" || s.MaxItems < 1 || s.MaxItems > 16 {
			return ErrConfiguration
		}
		return validateSchema(s.Items, depth+1, count)
	case "string":
		if s.MaxLength < 1 || s.MaxLength > 4096 || len(s.Enum) > 16 || s.Secret && len(s.Enum) > 0 {
			return ErrConfiguration
		}
		seen := map[string]bool{}
		for _, v := range s.Enum {
			if !utf8.ValidString(v) || len(v) > s.MaxLength || seen[v] {
				return ErrConfiguration
			}
			seen[v] = true
		}
	case "boolean", "integer":
	default:
		return ErrConfiguration
	}
	return nil
}

type Configuration struct {
	Values map[string]any `json:"values"`
	// Secrets uses JSON pointer paths. Missing preserves; an empty string clears.
	Secrets map[string]string `json:"secrets"`
}
type ConfigurationStatus struct {
	Secrets map[string]bool `json:"secrets"`
}

func (s *Schema) Validate(c Configuration) error {
	b, err := json.Marshal(c)
	if err != nil || len(b) > 6000 {
		return ErrConfiguration
	}
	paths := map[string]*Schema{}
	if err := validateValues(s, c.Values, "", paths); err != nil {
		return err
	}
	for path, value := range c.Secrets {
		f := paths[path]
		if f == nil || len(value) > f.MaxLength || !utf8.ValidString(value) {
			return ErrConfiguration
		}
	}
	return nil
}
func validateValues(s *Schema, value any, path string, secrets map[string]*Schema) error {
	switch s.Type {
	case "object":
		m, ok := value.(map[string]any)
		if !ok {
			return ErrConfiguration
		}
		for k, v := range m {
			f := s.Properties[k]
			if f == nil || f.Secret {
				return ErrConfiguration
			}
			if err := validateValues(f, v, path+"/"+k, secrets); err != nil {
				return err
			}
		}
		for k, f := range s.Properties {
			if f.Secret {
				secrets[path+"/"+k] = f
			} else if slices.Contains(s.Required, k) {
				if _, ok := m[k]; !ok {
					return fmt.Errorf("%w: required %s", ErrConfiguration, k)
				}
			}
		}
	case "array":
		rows, ok := value.([]any)
		if !ok || len(rows) > s.MaxItems {
			return ErrConfiguration
		}
		for i, row := range rows {
			if err := validateValues(s.Items, row, path+"/"+strconv.Itoa(i), secrets); err != nil {
				return err
			}
		}
	case "string":
		v, ok := value.(string)
		if !ok || !utf8.ValidString(v) || len(v) > s.MaxLength || len(s.Enum) > 0 && !slices.Contains(s.Enum, v) {
			return ErrConfiguration
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return ErrConfiguration
		}
	case "integer":
		v, ok := value.(float64)
		if !ok || math.Trunc(v) != v || math.Abs(v) > 9007199254740991 {
			return ErrConfiguration
		}
	}
	return nil
}
