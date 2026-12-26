package provideregress

import (
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/provider"
)

const fixtureKey = "sample?key+9"

func fixture(t *testing.T, handler http.HandlerFunc) (*Host, Entry, *atomic.Bool, chan Audit) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	dest, err := Parse(server.URL, true, false)
	if err != nil {
		t.Fatal(err)
	}
	template := provider.EndpointModels()
	template.Credential = true
	entry := Entry{strings.Repeat("a", 26), 1, dest, []provider.Template{template}}
	digest, err := dest.Digest(template)
	if err != nil {
		t.Fatal(err)
	}
	audits := make(chan Audit, 16)
	private := new(atomic.Bool)
	private.Store(true)
	policy := Policy{
		Access: func(scope Scope, got [32]byte) Access {
			return Access{Placed: true, Serve: scope.Entry == entry.ID, Revision: 1, Fetch: got == digest, Private: private.Load()}
		},
		Secret: func(context.Context, Scope) (string, error) { return fixtureKey, nil },
		Audit:  func(record Audit) { audits <- record },
	}
	host := NewHost("fixture", plugin.NewGeneration(), policy, new(Cache))
	t.Cleanup(func() { host.Restrict("") })
	return host, entry, private, audits
}

func TestReflected(t *testing.T) {
	for _, mode := range []string{"raw", "gzip", "escaped", "base64", "url", "hex", "percent", "header", "basic"} {
		t.Run(mode, func(t *testing.T) {
			host, entry, _, audits := fixture(t, func(writer http.ResponseWriter, request *http.Request) {
				if request.Header.Get("Authorization") != "Bearer "+fixtureKey || request.Header.Get("Accept-Encoding") != "identity, gzip" {
					t.Error("request headers")
				}
				var output io.Writer = writer
				value := fixtureKey
				switch mode {
				case "gzip":
					writer.Header().Set("Content-Encoding", "gzip")
					compressed := gzip.NewWriter(writer)
					defer func() { _ = compressed.Close() }()
					output = compressed
				case "escaped":
					value = `\u0073ample?key+9`
				case "base64":
					value = base64.StdEncoding.EncodeToString([]byte(value))
				case "url":
					value = base64.RawURLEncoding.EncodeToString([]byte(value))
				case "hex":
					value = strings.ToUpper(hex.EncodeToString([]byte(value)))
				case "percent":
					value = "%73ample%3fkey%2B9"
				case "header":
					writer.Header().Set("X-Detail", "Bearer "+value)
					value = "safe"
				case "basic":
					writer.Header().Set("X-Detail", "Basic "+base64.StdEncoding.EncodeToString([]byte("user:"+value)))
					value = "safe"
				}
				_, _ = fmt.Fprintf(output, `{"data":[],"detail":"%s"}`, value)
			})
			process := &Process{host: host, id: "process"}
			live, err := process.begin(t.Context(), entry, "models")
			if err != nil {
				t.Fatal(err)
			}
			defer live.end()
			request := fetchRequest{Context: live.scope.Call, Template: "models"}
			for _, want := range []error{ErrReflected, ErrDenied, ErrReflected} {
				result, err := process.fetch(t.Context(), request)
				if err != want || result.Projection != nil {
					t.Fatal(mode, err)
				}
				if want == ErrDenied {
					host.Enable(entry.ID, "models")
					continue
				}
				select {
				case audit := <-audits:
					digest, _ := entry.Destination.Digest(entry.Templates[0])
					if audit != (Audit{"PROVIDER_CREDENTIAL_REFLECTED", entry.ID, hex.EncodeToString(digest[:])}) {
						t.Fatal("unsafe audit")
					}
				default:
					t.Fatal("missing audit")
				}
			}
		})
	}
}

func TestLiveFetch(t *testing.T) {
	var requests atomic.Int32
	var remote string
	host, entry, private, _ := fixture(t, func(writer http.ResponseWriter, request *http.Request) {
		if requests.Add(1) == 1 {
			remote = request.RemoteAddr
		} else if remote != request.RemoteAddr {
			t.Error("connection not reused")
		}
		_, _ = io.WriteString(writer, `{"object":"list","data":[]}`)
	})
	process := &Process{host: host, id: "first"}
	if _, err := process.begin(t.Context(), entry, "prepare"); err != ErrDenied {
		t.Fatal("prepare")
	}
	live, err := process.begin(t.Context(), entry, "models")
	if err != nil {
		t.Fatal(err)
	}
	defer live.end()
	request := fetchRequest{Context: live.scope.Call, Template: "models"}
	other := &Process{host: host, id: "other"}
	if _, err := other.fetch(t.Context(), request); err != ErrDenied {
		t.Fatal("wrong process")
	}
	changed := entry
	changed.Templates = []provider.Template{provider.EndpointModels()}
	upgrade, err := process.begin(t.Context(), changed, "models")
	if err != nil {
		t.Fatal(err)
	}
	defer upgrade.end()
	if _, err := process.fetch(t.Context(), fetchRequest{Context: upgrade.scope.Call, Template: "models"}); err != ErrDenied {
		t.Fatal("digest mismatch")
	}
	for range 2 {
		if _, err := process.fetch(t.Context(), request); err != nil {
			t.Fatal(err)
		}
	}
	private.Store(false)
	if _, err := process.fetch(t.Context(), request); err != ErrDenied || requests.Load() != 2 {
		t.Fatal("private reuse")
	}
	private.Store(true)
	for range 8 {
		if _, err := process.fetch(t.Context(), request); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := process.fetch(t.Context(), request); err != ErrLimited {
		t.Fatal("burst")
	}
	host.Restrict(entry.ID)
	if _, err := process.fetch(t.Context(), request); err != ErrDenied {
		t.Fatal("revocation")
	}
}

func TestConcurrencyAndCancel(t *testing.T) {
	started := make(chan struct{}, 5)
	host, entry, _, _ := fixture(t, func(writer http.ResponseWriter, request *http.Request) {
		started <- struct{}{}
		<-request.Context().Done()
	})
	process := &Process{host: host, id: "fixture"}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	live, err := process.begin(ctx, entry, "models")
	if err != nil {
		t.Fatal(err)
	}
	defer live.end()
	request := fetchRequest{Context: live.scope.Call, Template: "models"}
	done := make(chan error, 4)
	for range 4 {
		go func() { _, err := process.fetch(ctx, request); done <- err }()
	}
	for range 4 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("start timeout")
		}
	}
	if _, err := process.fetch(ctx, request); err != ErrLimited {
		t.Fatal("parallel limit")
	}
	cancel()
	for range 4 {
		if err := <-done; err != context.Canceled {
			t.Fatal(err)
		}
	}
}

func TestProviderEnvelope(t *testing.T) {
	host, entry, _, _ := fixture(t, func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.WriteString(writer, `{"object":"list","data":[{"id":"test-model"}]}`)
	})
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	_ = server.SetDeadline(time.Now().Add(5 * time.Second))
	process := host.Connect(client)
	defer process.Close()
	done := make(chan error, 1)
	go func() { _, err := process.refresh(t.Context(), entry, "openai.chat", 0); done <- err }()
	decoder := json.NewDecoder(server)
	var call struct {
		ID     uint64
		Method string
		Params struct{ Context string }
	}
	if err := decoder.Decode(&call); err != nil || call.Method != "provider/models" || call.Params.Context == "" {
		t.Fatal(err)
	}
	for index := range 2 {
		_, _ = fmt.Fprintf(server, "{\"jsonrpc\":\"2.0\",\"id\":8,\"method\":\"host/egress.fetch\",\"params\":{\"context\":%q,\"template\":\"models\"}}\n", call.Params.Context)
		var reply struct {
			Result FetchResult
			Error  json.RawMessage
		}
		if err := decoder.Decode(&reply); err != nil {
			t.Fatal(err)
		}
		if index == 1 {
			if reply.Error == nil || reply.Result.Projection != nil {
				t.Fatal("expired context")
			}
			break
		}
		if string(reply.Result.Projection) != `["test-model"]` {
			t.Fatal(string(reply.Error))
		}
		_, _ = fmt.Fprintf(server, "{\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":{\"models\":[],\"fresh_ms\":60000}}\n", call.ID)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestPrivateWithdrawalAtCheckout(t *testing.T) {
	var requests atomic.Int32
	host, entry, private, _ := fixture(t, func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(writer, `{"object":"list","data":[]}`)
	})
	var withdraw atomic.Bool
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{GetConn: func(string) {
		if withdraw.Load() {
			private.Store(false)
		}
	}})
	process := &Process{host: host, id: "fixture"}
	live, err := process.begin(ctx, entry, "models")
	if err != nil {
		t.Fatal(err)
	}
	defer live.end()
	request := fetchRequest{Context: live.scope.Call, Template: "models"}
	if _, err := process.fetch(ctx, request); err != nil {
		t.Fatal(err)
	}
	withdraw.Store(true)
	if _, err := process.fetch(ctx, request); err != ErrDenied || requests.Load() != 1 {
		t.Fatal("pooled request sent after withdrawal", err)
	}
}

func TestPrepareEnvelope(t *testing.T) {
	host, entry, _, _ := fixture(t, nil)
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	_ = server.SetDeadline(time.Now().Add(5 * time.Second))
	process := host.Connect(client)
	defer process.Close()
	decoder := json.NewDecoder(server)
	done := make(chan error, 1)
	const session = "fixture-session"
	var tag string
	for index := range 2 {
		go func() {
			_, err := process.Prepare(t.Context(), entry, Attempt{ID: "attempt", Agent: "example", Dialect: "openai.chat", Model: "model"}, session, []Destination{entry.Destination}, &entry.Destination, 0)
			done <- err
		}()
		var request struct {
			ID     int
			Method string
			Params map[string]any
		}
		if err := decoder.Decode(&request); err != nil {
			t.Fatal(err)
		}
		got, _ := request.Params["session_tag"].(string)
		if request.Method != "provider/prepare" || request.Params["context"] != nil || len(got) != 64 || strings.Contains(got, session) || index > 0 && got != tag {
			t.Fatal("prepare scope")
		}
		tag = got
		_, _ = fmt.Fprintf(server, "{\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":{\"destination\":%q,\"credential\":true}}\n", request.ID, entry.Destination.base.String())
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestEntryRetirement(t *testing.T) {
	host, entry, _, _ := fixture(t, nil)
	host.policy.Access = func(Scope, [32]byte) Access { return Access{Serve: true, Placed: true, Revision: 1} }
	process := &Process{host: host, id: "process"}
	for i := range 64 {
		entry.ID = fmt.Sprintf("%c%c", 'a'+i/26, 'a'+i%26) + strings.Repeat("a", 24)
		live, err := process.begin(t.Context(), entry, "status")
		if err != nil {
			t.Fatal(err)
		}
		live.end()
	}
	replacement := entry
	replacement.ID = strings.Repeat("z", 26)
	host.Restrict(entry.ID)
	if _, err := process.begin(t.Context(), replacement, "status"); err != ErrLimited {
		t.Fatal("restriction released entry", err)
	}
	live, err := process.begin(t.Context(), entry, "status")
	if err != nil {
		t.Fatal(err)
	}
	defer live.end()
	if err := process.Schedule(entry, Demand{Pinned: true, Dialect: "openai.chat"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	host.DeleteEntry(entry.ID)
	if live.ctx.Err() == nil || len(host.cache.queue) > 0 {
		t.Fatal("deleted entry still active")
	}
	next, err := process.begin(t.Context(), replacement, "status")
	if err != nil {
		t.Fatal(err)
	}
	next.end()
}
