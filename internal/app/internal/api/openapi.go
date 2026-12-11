package api

import (
	_ "embed"
	"encoding/json"
	"strings"

	"github.com/Bowl42/vandra/internal/apppb"
)

// openAPI is the OpenAPI document of the Node's HTTP API, made from the
// catalogue by OpenAPI when make gen runs, and committed.
//
//go:embed openapi.json
var openAPI []byte

// levelNames are the token levels as the document names them.
var levelNames = map[apppb.TokenLevel]string{
	apppb.TokenLevel_TOKEN_LEVEL_READ:    "read",
	apppb.TokenLevel_TOKEN_LEVEL_MESSAGE: "message",
	apppb.TokenLevel_TOKEN_LEVEL_CONTROL: "control",
	apppb.TokenLevel_TOKEN_LEVEL_MANAGE:  "manage",
}

// OpenAPI makes the OpenAPI 3.1 document of the HTTP API from the
// catalogue: every method tokens may call, as POST /api/<name>, its
// request and answer as JSON and its description from api.proto, and the
// events feed. Each method's x-vandra-level is the least token level it
// needs; its operationId is its tool's name.
func OpenAPI() ([]byte, error) {
	paths := map[string]any{}
	for _, m := range Node.Methods() {
		if !m.Callers.Has(ByToken) {
			continue
		}
		paths["/api/"+m.Name] = map[string]any{"post": map[string]any{
			"operationId":    m.Tool(),
			"summary":        summary(m.ForToken()),
			"description":    m.ForToken(),
			"x-vandra-level": levelNames[m.TokenLevel],
			"requestBody": map[string]any{"required": true, "content": map[string]any{
				"application/json": map[string]any{"schema": json.RawMessage(TokenSchema(m.Input))},
			}},
			"responses": map[string]any{
				"200": map[string]any{"description": "Done.", "content": map[string]any{
					"application/json": map[string]any{"schema": answerSchema(m)},
				}},
				"default": map[string]any{"$ref": "#/components/responses/Error"},
			},
		}}
	}
	if s, ok := Node.Surface(apppb.SurfaceKind_SURFACE_KIND_FEED, "events"); ok && s.Callers.Has(ByToken) {
		paths["/api/events"] = map[string]any{"get": eventsOperation(s)}
	}
	doc := map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":   "Vandra Node API",
			"version": "1",
			"description": "The API a Vandra Node serves to callers outside its Network, each with a " +
				"personal access token a device of the Network made. A token reaches the methods " +
				"its level reaches, on the sessions its scope reaches; /api/openapi.json lists " +
				"those of the token that asks.",
		},
		"security": []any{map[string]any{"bearer": []any{}}},
		"paths":    paths,
		"components": map[string]any{
			"securitySchemes": map[string]any{"bearer": map[string]any{
				"type": "http", "scheme": "bearer",
				"description": "A personal access token: vandra_ and 60 letters and digits.",
			}},
			"schemas": map[string]any{"Error": map[string]any{
				"type":     "object",
				"required": []string{"code", "message"},
				"properties": map[string]any{
					"code": map[string]any{"type": "string", "description": "What went wrong, for a program: " +
						"unauthenticated, forbidden, not_local, invalid, not_found, conflict, busy, too_large, " +
						"timeout, unavailable, insecure, internal, or a method's own refusal."},
					"message": map[string]any{"type": "string", "description": "What went wrong, for a person."},
				},
			}},
			"responses": map[string]any{"Error": map[string]any{
				"description": "Refused or failed.",
				"content": map[string]any{"application/json": map[string]any{
					"schema": map[string]any{"$ref": "#/components/schemas/Error"},
				}},
			}},
		},
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	return append(b, '\n'), err
}

// answerSchema is m's answer's schema; protobuf's own descriptors, which
// api.catalogue answers, are described only by name.
func answerSchema(m *Method) map[string]any {
	if m.Output.FullName() == "google.protobuf.FileDescriptorSet" {
		return map[string]any{"type": "object", "description": "A google.protobuf.FileDescriptorSet, in its JSON form."}
	}
	return AnswerSchema(m.Output)
}

func eventsOperation(s *Surface) map[string]any {
	event := AnswerSchema((&apppb.Event{}).ProtoReflect().Descriptor())
	return map[string]any{
		"operationId":    "events",
		"summary":        "Reads what happened on the Node.",
		"description":    s.Description + " Only the events of the sessions the token's scope reaches. With Accept: text/event-stream, a stream of them, each event's id the cursor past it.",
		"x-vandra-level": levelNames[apppb.TokenLevel_TOKEN_LEVEL_READ],
		"parameters": []any{
			map[string]any{"name": "cursor", "in": "query", "schema": map[string]any{"type": "string"},
				"description": "Where to read from: a cursor an earlier answer gave; the feed's start if none."},
			map[string]any{"name": "limit", "in": "query", "schema": map[string]any{"type": "integer", "minimum": 1, "maximum": 500},
				"description": "At most this many events; 100 if none."},
			map[string]any{"name": "Last-Event-ID", "in": "header", "schema": map[string]any{"type": "string"},
				"description": "As cursor, for a stream resumed."},
		},
		"responses": map[string]any{
			"200": map[string]any{"description": "The events.", "content": map[string]any{
				"application/json": map[string]any{"schema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"events": map[string]any{"type": "array", "items": event},
						"cursor": map[string]any{"type": "string", "description": "Where to read from next."},
						"reset":  map[string]any{"type": "boolean", "description": "The cursor named another life of the feed: events follow from its start."},
						"missed": map[string]any{"type": "integer", "description": "Events dropped before they were read."},
					},
				}},
				"text/event-stream": map[string]any{"schema": map[string]any{"type": "string"}},
			}},
			"default": map[string]any{"$ref": "#/components/responses/Error"},
		},
	}
}

// summary is the first sentence of description.
func summary(description string) string {
	if i := strings.Index(description, ". "); i >= 0 {
		return description[:i+1]
	}
	return description
}

// OpenAPIFor is the document as far as a token of level reaches: the
// methods above its level left out.
func OpenAPIFor(level apppb.TokenLevel) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(openAPI, &doc); err != nil {
		return nil, err
	}
	paths, _ := doc["paths"].(map[string]any)
	for p, item := range paths {
		for _, op := range item.(map[string]any) {
			name, _ := op.(map[string]any)["x-vandra-level"].(string)
			if rank(name) > level {
				delete(paths, p)
			}
		}
	}
	return json.Marshal(doc)
}

func rank(name string) apppb.TokenLevel {
	for l, n := range levelNames {
		if n == name {
			return l
		}
	}
	return apppb.TokenLevel_TOKEN_LEVEL_MANAGE + 1
}
