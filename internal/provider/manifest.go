package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	Endpoint      = "endpoint"
	ClaudeAccount = "claude-account"
	Bridge        = "bridge"
)

var ErrManifest = errors.New("invalid provider manifest")
var identifier = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
var atom = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,128}$`)

type Property struct {
	Type        string `json:"type"`
	Destination bool   `json:"destination,omitempty"`
	Secret      bool   `json:"secret,omitempty"`
	Credential  bool   `json:"credential,omitempty"`
}
type Schema struct {
	Type       string              `json:"type"`
	Properties map[string]Property `json:"properties"`
}
type Manifest struct {
	Kind        string     `json:"kind"`
	Transport   string     `json:"transport,omitempty"`
	Dialects    []string   `json:"dialects"`
	Models      string     `json:"models"`
	Status      string     `json:"status"`
	EntrySchema Schema     `json:"entry_schema"`
	Fetch       []Template `json:"fetch"`
}

func Shipped(kind string) (Manifest, error) {
	properties := map[string]Property{}
	manifest := Manifest{Kind: kind, Transport: "lease", Dialects: []string{"anthropic.messages", "openai.responses", "openai.chat"}, EntrySchema: Schema{"object", properties}, Fetch: []Template{}}
	switch kind {
	case Endpoint:
		manifest.Models, manifest.Status = "fetched", "none"
		properties["base"] = Property{Type: "string", Destination: true}
		properties["key"] = Property{Type: "string", Secret: true, Credential: true}
		models := EndpointModels()
		models.Credential = true
		manifest.Fetch = []Template{models}
	case ClaudeAccount:
		manifest.Dialects = []string{"anthropic.messages"}
		manifest.Models, manifest.Status = "observed", "observed"
		properties["token"] = Property{Type: "string", Secret: true, Credential: true}
	case Bridge:
		manifest.Transport, manifest.Models, manifest.Status = "bridge", "configured", "none"
	default:
		return Manifest{}, ErrManifest
	}
	return manifest, manifest.Validate()
}

func strict(data []byte, target any) bool {
	if len(data) > 1<<20 || !utf8.Valid(data) || !json.Valid(data) {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil {
		return false
	}
	decoder = json.NewDecoder(bytes.NewReader(data))
	return unique(decoder, 0)
}

func unique(decoder *json.Decoder, depth int) bool {
	token, err := decoder.Token()
	if err != nil || token == nil || depth > 32 {
		return false
	}
	if token != json.Delim('{') && token != json.Delim('[') {
		return true
	}
	keys := map[string]bool{}
	for decoder.More() {
		if token == json.Delim('{') {
			key, err := decoder.Token()
			name, ok := key.(string)
			if err != nil || !ok || keys[strings.ToLower(name)] {
				return false
			}
			keys[strings.ToLower(name)] = true
		}
		if !unique(decoder, depth+1) {
			return false
		}
	}
	_, err = decoder.Token()
	return err == nil
}

func ParseManifest(data []byte) (Manifest, error) {
	var manifest Manifest
	if !strict(data, &manifest) {
		return Manifest{}, ErrManifest
	}
	return manifest, manifest.Validate()
}

var forbidden = regexp.MustCompile(`(?i)(command|cmd|env|header|argv|entry|entries|executable|script)`)

func (schema Schema) validate(kind string) error {
	if schema.Type != "object" || schema.Properties == nil || len(schema.Properties) > 64 {
		return ErrManifest
	}
	destination, credential := false, false
	for name, field := range schema.Properties {
		if !atom.MatchString(name) || forbidden.MatchString(name) || field.Secret != field.Credential || field.Credential && field.Destination {
			return ErrManifest
		}
		if !slices.Contains([]string{"string", "boolean", "integer", "number"}, field.Type) || (field.Credential || field.Destination) && field.Type != "string" {
			return ErrManifest
		}
		if field.Destination && destination || field.Credential && credential {
			return ErrManifest
		}
		destination = destination || field.Destination
		credential = credential || field.Credential
	}
	if kind == Bridge && (credential || destination) || kind == ClaudeAccount && (destination || !credential) {
		return ErrManifest
	}
	return nil
}

func (manifest Manifest) Validate() error {
	if !identifier.MatchString(manifest.Kind) || len(manifest.Dialects) == 0 || len(manifest.Dialects) > 64 || len(manifest.Fetch) > 8 || manifest.EntrySchema.validate(manifest.Kind) != nil {
		return ErrManifest
	}
	for index, name := range manifest.Dialects {
		if !atom.MatchString(name) || slices.Contains(manifest.Dialects[:index], name) {
			return ErrManifest
		}
	}
	if !slices.Contains([]string{"configured", "observed", "fetched"}, manifest.Models) || !slices.Contains([]string{"none", "observed", "fetched"}, manifest.Status) {
		return ErrManifest
	}
	if manifest.Kind == Bridge {
		if manifest.Transport != "bridge" || len(manifest.Fetch) != 0 {
			return ErrManifest
		}
	} else if manifest.Transport != "" && manifest.Transport != "lease" {
		return ErrManifest
	}
	if manifest.Kind == ClaudeAccount && (manifest.Models != "observed" || manifest.Status != "observed" || len(manifest.Fetch) != 0) {
		return ErrManifest
	}
	seen := map[string]bool{}
	purposes := map[string]bool{}
	for _, template := range manifest.Fetch {
		if seen[template.ID] || template.Validate() != nil {
			return ErrManifest
		}
		seen[template.ID] = true
		purposes[template.Purpose] = true
	}
	if purposes["models"] != (manifest.Models == "fetched") || purposes["status"] != (manifest.Status == "fetched") {
		return ErrManifest
	}
	return nil
}
