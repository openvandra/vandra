package provideregress

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Bowl42/modelwire/dialect"
)

type field struct {
	At     *string  `json:"at"`
	Type   string   `json:"type"`
	Values []string `json:"values,omitempty"`
}

type projection struct {
	models string
	Fields map[string]field `json:"json"`
}

func parseProjection(raw []byte) (projection, error) {
	if len(raw) > 64<<10 || scanJSON(raw, nil) != nil {
		return projection{}, ErrDenied
	}
	var name string
	if json.Unmarshal(raw, &name) == nil {
		vendor, ok := strings.CutPrefix(name, "models.")
		if !ok {
			return projection{}, ErrDenied
		}
		name = vendor + ".models"
		if _, err := dialect.Lookup[*dialect.Models](name); err != nil {
			return projection{}, ErrDenied
		}
		return projection{models: name}, nil
	}
	var project projection
	if !strict(raw, &project, 64<<10) || len(project.Fields) == 0 || len(project.Fields) > 16 {
		return projection{}, ErrDenied
	}
	for key, spec := range project.Fields {
		if !atom.MatchString(key) || spec.At == nil || len(*spec.At) > 512 || (*spec.At != "" && !strings.HasPrefix(*spec.At, "/")) {
			return projection{}, ErrDenied
		}
		if strings.Contains(strings.NewReplacer("~0", "", "~1", "").Replace(*spec.At), "~") {
			return projection{}, ErrDenied
		}
		switch spec.Type {
		case "number", "bool", "time", "string":
			if spec.Values != nil {
				return projection{}, ErrDenied
			}
		case "enum":
			if len(spec.Values) == 0 || len(spec.Values) > 64 {
				return projection{}, ErrDenied
			}
			for _, value := range spec.Values {
				if len(value) > 64 {
					return projection{}, ErrDenied
				}
			}
		default:
			return projection{}, ErrDenied
		}
	}
	return project, nil
}

func (spec field) selectValue(value any) (any, error) {
	for _, part := range strings.Split(*spec.At, "/")[1:] {
		key := strings.NewReplacer("~1", "/", "~0", "~").Replace(part)
		switch node := value.(type) {
		case map[string]any:
			value = node[key]
		case []any:
			index, err := strconv.Atoi(key)
			if err != nil || index < 0 || index >= len(node) || strconv.Itoa(index) != key {
				return nil, ErrResponse
			}
			value = node[index]
		default:
			return nil, ErrResponse
		}
	}
	switch typed := value.(type) {
	case json.Number:
		if spec.Type == "number" {
			return typed, nil
		}
		if stamp, err := typed.Int64(); spec.Type == "time" && err == nil && stamp >= 0 {
			return stamp, nil
		}
	case bool:
		if spec.Type == "bool" {
			return typed, nil
		}
	case string:
		if len(typed) > 64 {
			return nil, ErrResponse
		}
		if spec.Type == "string" || spec.Type == "enum" && slices.Contains(spec.Values, typed) {
			return typed, nil
		}
		if spec.Type == "time" {
			if stamp, err := time.Parse(time.RFC3339Nano, typed); err == nil {
				return stamp.UTC(), nil
			}
		}
	}
	return nil, ErrResponse
}

func (project projection) apply(body []byte, secret guard) (json.RawMessage, error) {
	var result any
	if project.models != "" {
		ids, err := modelIDs(body, project.models)
		if err != nil {
			return nil, err
		}
		result = ids
	} else {
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.UseNumber()
		var root any
		if decoder.Decode(&root) != nil {
			return nil, ErrResponse
		}
		output := map[string]any{}
		for name, spec := range project.Fields {
			value, err := spec.selectValue(root)
			if err != nil {
				return nil, err
			}
			output[name] = value
		}
		result = output
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, ErrResponse
	}
	if secret.contains(string(encoded)) {
		return nil, ErrReflected
	}
	if err := scanJSON(encoded, secret); err != nil {
		return nil, err
	}
	if len(encoded) > 64<<10 {
		return nil, ErrResponse
	}
	return encoded, nil
}
