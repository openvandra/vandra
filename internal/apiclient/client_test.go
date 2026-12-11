package apiclient

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestNewRefusesSendingATokenInTheClear(t *testing.T) {
	for _, base := range []string{"http://192.168.1.2:7878", "http://example.com", "ftp://x", "https://u:p@host", "nonsense"} {
		if _, err := New(base, "vandra_x"); err == nil {
			t.Errorf("%s accepted", base)
		}
	}
	for _, base := range []string{"http://127.0.0.1:7878", "http://localhost:7878", "https://node.example:7443"} {
		if _, err := New(base, "vandra_x"); err != nil {
			t.Errorf("%s: %v", base, err)
		}
	}
	if _, err := New("https://node.example", "ghp_x"); err == nil {
		t.Error("a token of another kind accepted")
	}
}

// The MCP server lists the methods the Node's document gives the token,
// but the catalogue, whose answer no model's context holds, and calls
// each as the API, with the token, answering refusals as tool errors.
func TestServeMCPListsAndCallsTheTokensMethods(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer vandra_ok" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"code":"unauthenticated","message":"no"}`)
			return
		}
		switch r.URL.Path {
		case "/api/openapi.json":
			_, _ = io.WriteString(w, `{"paths":{
				"/api/session.read":{"post":{"operationId":"session_read","description":"Reads.","requestBody":{"content":{"application/json":{"schema":{"type":"object"}}}}}},
				"/api/session.send":{"post":{"operationId":"session_send","description":"Sends.","requestBody":{"content":{"application/json":{"schema":{"type":"object"}}}}}},
				"/api/api.catalogue":{"post":{"operationId":"api_catalogue","description":"Answers the API.","requestBody":{"content":{"application/json":{"schema":{"type":"object"}}}}}},
				"/api/events":{"get":{"operationId":"events"}}}}`)
		case "/api/session.read":
			b, _ := io.ReadAll(r.Body)
			calls = append(calls, string(b))
			_, _ = io.WriteString(w, `{"session":{"title":"t"}}`)
		default:
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"code":"forbidden","message":"out of scope"}`)
		}
	}))
	defer srv.Close()
	cl, err := New(strings.Replace(srv.URL, "127.0.0.1", "localhost", 1), "vandra_ok")
	if err != nil {
		t.Fatal(err)
	}
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"session_read","arguments":{"session":"s1"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"session_send","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"device_revoke","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"api_catalogue","arguments":{}}}`,
	}, "\n")
	var out bytes.Buffer
	if err := cl.ServeMCP(t.Context(), strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	answers := map[string]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatal(err)
		}
		answers[string(mustJSON(m["id"]))] = m
	}
	if len(answers) != 6 {
		t.Fatalf("%d answers to 6 requests: %s", len(answers), out.String())
	}
	var listed []string
	for _, tool := range answers["2"]["result"].(map[string]any)["tools"].([]any) {
		listed = append(listed, tool.(map[string]any)["name"].(string))
	}
	slices.Sort(listed)
	if !slices.Equal(listed, []string{"session_read", "session_send"}) {
		t.Fatalf("listed %q, want the token's methods but the catalogue", listed)
	}
	isError := func(id string) bool { return answers[id]["result"].(map[string]any)["isError"].(bool) }
	if isError("3") || !isError("4") || !isError("5") || !isError("6") {
		t.Fatalf("errors: read %v, refused send %v, unknown %v, catalogue %v", isError("3"), isError("4"), isError("5"), isError("6"))
	}
	if len(calls) != 1 || calls[0] != `{"session":"s1"}` {
		t.Fatalf("calls made: %q", calls)
	}
	bad, _ := New(strings.Replace(srv.URL, "127.0.0.1", "localhost", 1), "vandra_bad")
	if err := bad.ServeMCP(t.Context(), strings.NewReader(""), io.Discard); err == nil {
		t.Fatal("a refused token served tools")
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// What the Node says of a refusal is printed without its control
// characters, so it cannot drive the terminal it is printed to.
func TestARefusalPrintsNoControlCharacters(t *testing.T) {
	e := &Error{Code: "forbidden\x1b[2J", Message: "no\x1b]0;owned\x07 \u202eway\r\n" + strings.Repeat("x", 5000)}
	got := e.Error()
	if strings.ContainsAny(got, "\x1b\x07\r\n\u202e") || len(got) > 1100 {
		t.Fatalf("printed %q", got[:min(len(got), 80)])
	}
}

// A Node's answer is printed only if it is JSON, and with no character a
// terminal acts on: those within its strings are escaped, keeping what
// the JSON says.
func TestAnAnswerPrintsAsJSONWithNoControlCharacters(t *testing.T) {
	answer := []byte("{\"title\":\"a\u009b2Jb\u202ec\U000e0001\",\"n\":1}\n")
	got, err := Printable(answer)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(got, "\u009b\u202e\U000e0001") {
		t.Fatalf("printed %q", got)
	}
	var was, now map[string]any
	if json.Unmarshal(answer, &was) != nil || json.Unmarshal([]byte(got), &now) != nil || now["title"] != was["title"] {
		t.Fatalf("escaping changed the answer: %q", got)
	}
	for _, bad := range []string{"\x1b[2J", "not json", "{\"a\":\"\x1b\"}"} {
		if _, err := Printable([]byte(bad)); err == nil {
			t.Errorf("%q was printed", bad)
		}
	}
}
