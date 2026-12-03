package admission

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSchemaAndSecretBoundaries(t *testing.T) {
	raw := []byte(`{"type":"object","required":["items"],"properties":{"items":{"type":"array","maxItems":2,"items":{"type":"object","properties":{"name":{"type":"string","maxLength":8},"secret":{"type":"string","maxLength":16,"secret":true}}}}}}`)
	s, err := DecodeSchema(raw)
	if err != nil {
		t.Fatal(err)
	}
	var c Configuration
	_ = json.Unmarshal([]byte(`{"values":{"items":[{"name":"example"}]},"secrets":{"/items/0/secret":"synthetic"}}`), &c)
	if err = s.Validate(c); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*Configuration){
		func(c *Configuration) { c.Values["items"].([]any)[0].(map[string]any)["secret"] = "leak" },
		func(c *Configuration) { c.Secrets["/items/2/secret"] = "synthetic" },
		func(c *Configuration) { c.Secrets["/items/0/secret"] = strings.Repeat("x", 17) },
	} {
		var q Configuration
		b, _ := json.Marshal(c)
		_ = json.Unmarshal(b, &q)
		mutate(&q)
		if s.Validate(q) == nil {
			t.Fatal("invalid values accepted")
		}
	}
	for _, bad := range []string{
		`{"type":"object","additionalProperties":true}`,
		`{"type":"object","required":["missing"]}`,
		`{"type":"object","properties":{"x":{"type":"array","maxItems":17,"items":{"type":"object"}}}}`,
		`{"type":"object","properties":{"x":{"type":"string","maxLength":4097}}}`,
		`{"type":"object","properties":{"x":{"type":"boolean","secret":true}}}`,
		`{"type":"object","properties":{"x":{"type":"object"}}}`,
		string(raw) + strings.Repeat(" ", 4096),
	} {
		if _, err := DecodeSchema([]byte(bad)); err == nil {
			t.Fatal("invalid schema accepted")
		}
	}
}
