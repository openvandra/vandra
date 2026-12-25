package api

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

// commented are the descriptors read from source, which keep the comments the
// compiled ones drop.
var commented = sync.OnceValue(func() *protoregistry.Files {
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(descriptors(), &set); err != nil {
		panic(err)
	}
	files, err := protodesc.NewFiles(&set)
	if err != nil {
		panic(err)
	}
	return files
})

// Doc is the comment written above the message, field or enum value
// named name in its proto file, on one line.
func Doc(name protoreflect.FullName) string {
	d, err := commented().FindDescriptorByName(name)
	if err != nil {
		return ""
	}
	loc := d.ParentFile().SourceLocations().ByDescriptor(d)
	return strings.Join(strings.Fields(loc.LeadingComments), " ")
}

// ArgName is the name a field goes by in a request's JSON form, as tools
// take it: its JSON name where api.proto's files give one, else its own.
func ArgName(f protoreflect.FieldDescriptor) string {
	if f.HasJSONName() {
		return f.JSONName()
	}
	return string(f.Name())
}

// Schema is the JSON Schema of the JSON form of md, as a tool takes its
// arguments: every field with its comment, nested messages as objects.
func Schema(md protoreflect.MessageDescriptor) json.RawMessage { return schema(md, request) }

// TokenSchema is Schema as a token's caller is given it: without the
// fields only devices or sessions' agents set.
func TokenSchema(md protoreflect.MessageDescriptor) json.RawMessage { return schema(md, tokenRequest) }

func schema(md protoreflect.MessageDescriptor, as form) json.RawMessage {
	b, err := json.Marshal(object(md, 0, as))
	if err != nil {
		panic(err)
	}
	return b
}

// form is what a schema describes.
type form uint8

const (
	request form = iota
	tokenRequest
	answer
)

// AnswerSchema is the JSON Schema of the JSON form a method's answer md
// takes over HTTP: protobuf's canonical one, its fields by JSON name and
// 64-bit integers as strings.
func AnswerSchema(md protoreflect.MessageDescriptor) map[string]any { return object(md, 0, answer) }

// maxDepth bounds how deep nested messages are described.
const maxDepth = 4

// object describes md in the form as.
func object(md protoreflect.MessageDescriptor, depth int, as form) map[string]any {
	out := map[string]any{"type": "object"}
	if depth > maxDepth {
		return out
	}
	props := map[string]any{}
	var required []string
	fields := md.Fields()
	for i := range fields.Len() {
		f := fields.Get(i)
		if omit, _ := proto.GetExtension(f.Options(), apppb.E_TokenOmit).(bool); omit && as == tokenRequest {
			continue
		}
		s := field(f, depth, as)
		if doc := Doc(f.FullName()); doc != "" {
			s["description"] = doc
		}
		name := ArgName(f)
		if as == answer {
			name = f.JSONName()
		}
		props[name] = s
		if on, _ := proto.GetExtension(f.Options(), apppb.E_Required).(bool); on && as != answer {
			required = append(required, name)
		}
	}
	out["properties"] = props
	out["additionalProperties"] = false
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func field(f protoreflect.FieldDescriptor, depth int, as form) map[string]any {
	switch {
	case f.IsMap():
		return map[string]any{"type": "object", "additionalProperties": kind(f.MapValue(), depth, as)}
	case f.IsList():
		return map[string]any{"type": "array", "items": kind(f, depth, as)}
	}
	return kind(f, depth, as)
}

func kind(f protoreflect.FieldDescriptor, depth int, as form) map[string]any {
	switch f.Kind() {
	case protoreflect.Int64Kind, protoreflect.Uint64Kind, protoreflect.Sint64Kind,
		protoreflect.Fixed64Kind, protoreflect.Sfixed64Kind:
		if as == answer {
			return map[string]any{"type": "string", "format": "int64"}
		}
	case protoreflect.BoolKind:
		return map[string]any{"type": "boolean"}
	case protoreflect.StringKind:
		return map[string]any{"type": "string"}
	case protoreflect.BytesKind:
		return map[string]any{"type": "string", "contentEncoding": "base64"}
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return map[string]any{"type": "number"}
	case protoreflect.EnumKind:
		var names []string
		values := f.Enum().Values()
		for i := range values.Len() {
			// limits.list emits default values, including an unknown usage status.
			if v := values.Get(i); v.Number() != 0 || as == answer && f.Enum().FullName() == "vandra.app.v1.LimitStatus" {
				names = append(names, string(v.Name()))
			}
		}
		return map[string]any{"type": "string", "enum": names}
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return object(f.Message(), depth+1, as)
	}
	return map[string]any{"type": "integer"}
}

// Decode reads a tool's arguments, args, as the JSON form of req.
func Decode(args []byte, req proto.Message) error {
	if s := strings.TrimSpace(string(args)); s == "" || s == "null" {
		args = []byte("{}")
	}
	return protojson.Unmarshal(args, req)
}
