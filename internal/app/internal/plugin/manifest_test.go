package plugin

import (
	"encoding/json"
	"strings"
	"testing"
)

const digest = "0000000000000000000000000000000000000000000000000000000000000000"

// packaged is a valid packaged manifest, which each case breaks one way.
func packaged() map[string]any {
	return map[string]any{
		"manifest": 1, "id": "webpush", "name": "Web Push", "version": "0.1.0",
		"publisher": "ed25519:" + strings.Repeat("A", 43) + "=", "vandra": ">=0.3.0",
		"driver":       "envelope/1",
		"run":          map[string]any{"linux-amd64": map[string]any{"path": "linux-amd64/webpush"}},
		"files":        map[string]any{"linux-amd64/webpush": digest, "LICENSE": digest},
		"data_version": 1, "start": "eager", "placement": "every",
		"contributes": map[string]any{"channels": []any{map[string]any{"id": "webpush"}}},
		"permissions": []any{"notices.deliver", map[string]any{"name": "events.read", "types": []any{"turn.ended"}}},
		"declares":    []any{"network.outbound"},
	}
}

func encode(t *testing.T, m map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestShippedManifestsAreValid(t *testing.T) {
	got, err := Shipped()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"claude", "codex", "pi", "agy", "agy-acp", "omp", "sticky", "dangerous", "password", "oidc"} {
		if got[id] == nil {
			t.Errorf("no shipped manifest for %s", id)
		}
	}
}

func TestManifestRefusesWhatCouldRunUnchecked(t *testing.T) {
	if _, err := ParseManifest(encode(t, packaged()), false); err != nil {
		t.Fatalf("valid manifest refused: %v", err)
	}
	cases := map[string]func(m map[string]any){
		"reserved id":        func(m map[string]any) { m["id"] = "manual" },
		"kernel prefix":      func(m map[string]any) { m["id"] = "session" },
		"shipped id":         func(m map[string]any) { m["id"] = "sticky" },
		"double hyphen":      func(m map[string]any) { m["id"] = "web--push" },
		"build metadata":     func(m map[string]any) { m["version"] = "0.1.0+abc" },
		"bad range":          func(m map[string]any) { m["vandra"] = "~0.3" },
		"unknown driver":     func(m map[string]any) { m["driver"] = "envelope/2" },
		"inproc not shipped": func(m map[string]any) { m["driver"] = "inproc/1" },
		"no publisher":       func(m map[string]any) { delete(m, "publisher") },
		"legacy state path":  func(m map[string]any) { m["state"] = "agents/x" },
		"unknown field":      func(m map[string]any) { m["exec"] = "sh" },
		"unknown permission": func(m map[string]any) { m["permissions"] = []any{"root"} },
		"permission twice":   func(m map[string]any) { m["permissions"] = []any{"api.read", "api.read"} },
		"non-string value": func(m map[string]any) {
			m["permissions"] = []any{map[string]any{"name": "api.read", "methods": []any{"session.list", 1}}}
		},
		"null value list": func(m map[string]any) {
			m["permissions"] = []any{map[string]any{"name": "api.read", "methods": nil}}
		},
		"constraint not a list": func(m map[string]any) {
			m["permissions"] = []any{map[string]any{"name": "api.read", "methods": "session.list"}}
		},
		"too many values": func(m map[string]any) {
			many := make([]string, maxValues+1)
			for i := range many {
				many[i] = "m"
			}
			m["permissions"] = []any{map[string]any{"name": "api.read", "methods": many}}
		},
		"unknown declaration": func(m map[string]any) { m["declares"] = []any{"kernel"} },
		"downgrade not newer": func(m map[string]any) { m["data_downgrade"] = []any{1} },
		"unknown kind":        func(m map[string]any) { m["contributes"] = map[string]any{"kernel": map[string]any{}} },
		"legacy with two": func(m map[string]any) {
			m["driver"] = "router/1"
			m["contributes"] = map[string]any{"router": map[string]any{}, "tools": []any{map[string]any{"name": "a"}}}
		},
		"legacy wrong kind": func(m map[string]any) {
			m["driver"] = "router/1"
			m["contributes"] = map[string]any{"agent": map[string]any{}}
		},
		"too many tools":       func(m map[string]any) { m["contributes"] = map[string]any{"tools": tools(33)} },
		"run outside platform": func(m map[string]any) { m["run"] = map[string]any{"linux-amd64": map[string]any{"path": "LICENSE"}} },
		"run not listed": func(m map[string]any) {
			m["run"] = map[string]any{"linux-amd64": map[string]any{"path": "linux-amd64/other"}}
		},
		"dot dot":        func(m map[string]any) { m["files"].(map[string]any)["linux-amd64/../x"] = digest },
		"absolute":       func(m map[string]any) { m["files"].(map[string]any)["/etc/passwd"] = digest },
		"backslash":      func(m map[string]any) { m["files"].(map[string]any)[`linux-amd64\x`] = digest },
		"case duplicate": func(m map[string]any) { m["files"].(map[string]any)["license"] = digest },
		"signature":      func(m map[string]any) { m["files"].(map[string]any)["SIGNATURE"] = digest },
		"bad digest":     func(m map[string]any) { m["files"].(map[string]any)["LICENSE"] = "ABC" },
		"unknown platform": func(m map[string]any) {
			m["run"] = map[string]any{"plan9-386": map[string]any{"path": "plan9-386/x"}}
			m["files"].(map[string]any)["plan9-386/x"] = digest
		},
		"too large":       func(m map[string]any) { m["name"] = strings.Repeat("x", MaxManifest) },
		"C1 in name":      func(m map[string]any) { m["name"] = "Web\u0085Push" },
		"bidi in name":    func(m map[string]any) { m["name"] = "Web\u202ePush" },
		"isolate in name": func(m map[string]any) { m["name"] = "Web\u2067Push" },
		"envelope agent":  func(m map[string]any) { m["contributes"] = map[string]any{"agent": map[string]any{}} },
		"legacy permission": func(m map[string]any) {
			m["driver"] = "admission/1"
			m["contributes"] = map[string]any{"admission": map[string]any{}}
			m["permissions"] = []any{"admission.vouch", "approvals.decide"}
		},
		"legacy cleanup": func(m map[string]any) {
			m["driver"] = "router/1"
			m["contributes"] = map[string]any{"router": map[string]any{}}
			delete(m, "permissions")
			m["cleanup"] = true
		},
		"tool by id": func(m map[string]any) {
			m["contributes"] = map[string]any{"tools": []any{map[string]any{"id": "search"}}}
		},
		"tool with hyphen": func(m map[string]any) {
			m["contributes"] = map[string]any{"tools": []any{map[string]any{"name": "web-search"}}}
		},
		"tool with __": func(m map[string]any) {
			m["contributes"] = map[string]any{"tools": []any{map[string]any{"name": "web__search"}}}
		},
		"tool name too long": func(m map[string]any) {
			m["contributes"] = map[string]any{"tools": []any{map[string]any{"name": "t" + strings.Repeat("a", 64-len("webpush__"))}}}
		},
		"channel by name": func(m map[string]any) {
			m["contributes"] = map[string]any{"channels": []any{map[string]any{"name": "webpush"}}}
		},
	}
	for name, b := range map[string]string{"trailing bracket": "]", "trailing object": "{}", "trailing value": " 1"} {
		if _, err := ParseManifest(append(encode(t, packaged()), b...), false); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	ok := packaged()
	ok["contributes"] = map[string]any{"tools": []any{map[string]any{"name": "web_search"}, map[string]any{"name": "t" + strings.Repeat("a", 63-len("webpush__"))}}}
	if _, err := ParseManifest(encode(t, ok), false); err != nil {
		t.Errorf("underscored and longest tool names: %v", err)
	}
	for name, breakIt := range cases {
		m := packaged()
		breakIt(m)
		if _, err := ParseManifest(encode(t, m), false); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func tools(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = map[string]any{"name": "t" + strings.Repeat("a", i)}
	}
	return out
}

func TestManifestSaysWhereItCannotRun(t *testing.T) {
	m, err := ParseManifest(encode(t, packaged()), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ platform, version, want string }{
		{"linux-amd64", "0.3.0", ""},
		{"linux-amd64", "0.2.9", "vandra"},
		{"linux-amd64", "devel", ""},
		{"linux-amd64", "0123456789ab", ""},
		{"linux-amd64", "dev", "vandra"},
		{"linux-amd64", "0.3", "vandra"},
		{"linux-amd64", "v0.3.0", "vandra"},
		{"linux-amd64", "0123456789AB", "vandra"},
		{"darwin-arm64", "0.4.0", "platform"},
	} {
		if got := m.RunsOn(c.platform, c.version); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.platform, c.version, got, c.want)
		}
	}
}
