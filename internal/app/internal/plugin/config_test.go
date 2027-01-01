package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

const exampleConfig = `{"type":"object","x-ui":{"version":1,"groups":[{"id":"main","title":"Main","advanced":true}]},"properties":{
"a":{"type":"boolean","title":"Show","default":false,"x-ui":{"scopes":["node"]}},
"b":{"type":"integer","title":"Count","minimum":0,"maximum":5,"default":0,"x-ui":{"group":"main","unit":"items","scopes":["node"],"visibleWhen":{"field":"a","equals":true}}},
"c":{"type":"string","title":"Color","maxLength":5,"enum":["blue","green"],"x-ui":{"scopes":["node"]}},
"d":{"type":"string","title":"Password","maxLength":32,"secret":true,"x-ui":{"scopes":["node"]}}}}`

func TestConfigManifestRefusesUnsupportedRules(t *testing.T) {
	parse := func(raw string) (*Manifest, error) {
		return ParseManifest([]byte(`{"manifest":1,"id":"example","name":"Example","version":"1.0.0","vandra":">=0.0.0","driver":"inproc/1","start":"eager","placement":"every","contributes":{"notice_policy":{}},"config":`+raw+`}`), true)
	}
	if _, err := parse(`{"invalid":true},"config":` + exampleConfig); err == nil {
		t.Fatal("duplicate declaration")
	}
	m, err := parse(exampleConfig)
	if err != nil || m.Settings.Node == nil || m.Settings.Session != nil {
		t.Fatalf("valid config: %v", err)
	}
	for _, tc := range [][2]string{
		{`"version":1`, `"version":2`},
		{`"version":1`, `"version":1,"actions":[]`},
		{`"type":"object"`, `"Type":"object"`},
		{`"title":"Main"`, `"title":"Main","title":"Override"`},
		{`"title":"Main"`, `"title":"\u202eMain"`},
		{`"title":"Show"`, `"title":"Show","format":"html"`},
		{`"default":false`, `"default":null`},
		{`"default":false`, `"default":"false"`},
		{`"maximum":5`, `"maximum":-1`},
		{`"maximum":5`, `"maximum":9007199254740992`},
		{`"default":0`, `"default":1.1`},
		{`"default":0`, `"default":-0`},
		{`"default":0`, `"default":6`},
		{`"group":"main"`, `"group":"missing"`},
		{`"field":"a"`, `"field":"missing"`},
		{`"field":"a"`, `"field":"d"`},
		{`"equals":true`, `"equals":1`},
		{`"scopes":["node"]`, `"scopes":["node","node"]`},
		{`"scopes":["node"]`, `"scopes":["project"]`},
		{`"scopes":["node"]`, `"scopes":["session"]`},
		{`"scopes":["node"]`, `"scopes":["node"],"visibleWhen":{"field":"b","equals":0}`},
		{`"enum":["blue","green"]`, `"enum":["blue","blue"]`},
		{`"secret":true`, `"secret":true,"default":"leak"`},
		{`"properties":{`, `"required":["d"],"properties":{`},
		{`"maxLength":32,"secret":true,"x-ui":{`, `"maxLength":32,"x-ui":{"control":"model","provider":"c",`},
		{`"maxLength":32,"secret":true,"x-ui":{`, `"maxLength":32,"x-ui":{"control":"unknown",`},
		{`"secret":true`, `"secret":true,"enum":["leak"]`},
		{`"maxLength":32`, `"maxLength":4097`},
		{`"maxLength":32`, `"maxLength":0`},
		{`"version":1`, `"version":1` + strings.Repeat(" ", 4096)},
	} {
		raw := strings.Replace(exampleConfig, tc[0], tc[1], 1)
		if raw == exampleConfig {
			t.Fatalf("missing pattern %s", tc[0])
		}
		if _, err := parse(raw); err == nil {
			t.Errorf("accepted %s", tc[1])
		}
	}
	fields := make([]string, 25)
	for i := range fields {
		fields[i] = fmt.Sprintf(`"p%d":{"type":"boolean","title":"Flag","x-ui":{"scopes":["node"]}}`, i)
	}
	if _, err := parse(`{"type":"object","x-ui":{"version":1},"properties":{` + strings.Join(fields, ",") + `}}`); err == nil {
		t.Fatal("more than 24 properties")
	}
}

func TestConfigPatchIsStrictAndBounded(t *testing.T) {
	c, err := compileConfig([]byte(exampleConfig))
	if err != nil {
		t.Fatal(err)
	}
	v := c.Node
	if set, err := v.Patch([]byte(`{"a":false,"b":0}`), []string{"c"}); err != nil || set["a"] != false || set["b"] != json.Number("0") || len(set) != 3 {
		t.Fatal(set, err)
	}
	for _, raw := range []string{`{}`, `null`, `1`, `{"a":true}{}`, `{"a":false,"a":true}`, `{"a":null}`, `{"d":"value"}`, `{"c":"red"}`, `{"c":"longer"}`, `{"b":-0}`, `{"b":1e1}`, `{"b":0.0}`, `{"b":-1}`, `{"b":1.5}`, `{"b":6}`, `{"b":false}`, `{"A":true}`, `{"b":0}` + strings.Repeat(" ", 6000)} {
		if _, err := v.Patch([]byte(raw), nil); err == nil {
			t.Errorf("accepted %.36s", raw)
		}
	}
	if _, err := v.Patch([]byte(`{"d":"value"}`), nil); !errors.Is(err, ErrSecretNotEditable) {
		t.Fatalf("secret set error: %v", err)
	}
	if _, err := v.Patch(nil, []string{"d"}); !errors.Is(err, ErrSecretNotEditable) {
		t.Fatalf("secret unset error: %v", err)
	}
	for _, unset := range [][]string{{"a"}, {"b", "b"}, {"d"}, {"e"}} {
		if _, err := v.Patch([]byte(`{"a":true}`), unset); err == nil {
			t.Errorf("accepted unset %v", unset)
		}
	}
	// Reject -0 in an integer visibleWhen condition and verify canonical 0 matches.
	intCond := `{"type":"object","x-ui":{"version":1},"properties":{
		"n":{"type":"integer","title":"N","minimum":0,"maximum":5,"default":0,"x-ui":{"scopes":["node"]}},
		"extra":{"type":"boolean","title":"Extra","x-ui":{"scopes":["node"],"visibleWhen":{"field":"n","equals":0}}}
	}}`
	if _, err := compileConfig([]byte(strings.Replace(intCond, `"equals":0`, `"equals":-0`, 1))); err == nil {
		t.Fatal("accepted -0 in visibleWhen")
	}
	ic, err := compileConfig([]byte(intCond))
	if err != nil {
		t.Fatal(err)
	}
	if !ic.Node.Visible("extra", map[string]any{"n": json.Number("0")}) || ic.Node.Visible("extra", map[string]any{"n": json.Number("1")}) {
		t.Fatal("canonical integer visibleWhen mismatch")
	}
}

func TestConfigTableBounds(t *testing.T) {
	const raw = `{"type":"object","x-ui":{"version":1},"properties":{"routes":{"type":"string","title":"Routes","maxLength":100,"x-ui":{"scopes":["node"],"control":"table","table":{"maxRows":2,"columns":[{"title":{"en":"Route"}},{"title":{"en":"Name"},"separator":"|"}]}}}}}`
	config, err := compileConfig([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	field := config.Node.Fields["routes"]
	if !field.Accepts("a|vendor/model, b|x|y") || field.Accepts("a|1,b|2,c|3") || field.Accepts("missing") {
		t.Fatal("invalid table bounds or separator handling")
	}
	for _, bad := range []string{strings.Replace(raw, `"maxRows":2`, `"maxRows":65`, 1), strings.Replace(raw, `"separator":"|"`, `"separator":","`, 1), strings.Replace(raw, `"Route"`, `"\u202eRoute"`, 1)} {
		if _, err := compileConfig([]byte(bad)); err == nil {
			t.Fatal("accepted unsafe table declaration")
		}
	}
}
