package provideregress

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Bowl42/vandra/internal/provider"
)

func TestModelsCall(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		if request.Method != "GET" || request.RequestURI != "/api/v1/models" || request.Header.Get("Authorization") != "" {
			t.Error("unexpected request")
		}
		writer.Header().Set("Content-Encoding", "gzip")
		compressed := gzip.NewWriter(writer)
		_, _ = io.WriteString(compressed, `{"object":"list","data":[{"id":"model-a","object":"model","owned_by":"fixture"}]}`)
		_ = compressed.Close()
	}))
	defer server.Close()
	dest, err := Parse(server.URL+"/api", true, false)
	if err != nil {
		t.Fatal(err)
	}
	template := provider.EndpointModels()
	digest, err := dest.Digest(template)
	if err != nil {
		t.Fatal(err)
	}
	template.Path = "/v1/messages"
	if _, err := dest.Digest(template); err != ErrDenied {
		t.Fatal("accepted a generating endpoint")
	}
	call := ModelsCall{Entry: dest, Authorize: func(got [32]byte, private bool) bool { return got == digest && !private }}
	if _, err := provider.Models(t.Context(), call); err != ErrDenied {
		t.Fatalf("missing private grant: %v", err)
	}
	call.Authorize = func(got [32]byte, private bool) bool { return got == digest }
	if _, err := call.Fetch(t.Context(), "other"); err != ErrDenied {
		t.Fatal("accepted unknown template")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := provider.Models(ctx, call); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	ids, err := provider.Models(t.Context(), call)
	if err != nil || !slices.Equal(ids, []string{"model-a"}) || requests.Load() != 1 {
		t.Fatalf("models: %v, %v, requests %d", ids, err, requests.Load())
	}
	granted := call.Authorize
	call.Authorize = func([32]byte, bool) bool { return requests.Load() == 1 }
	if ids, err := provider.Models(t.Context(), call); err != ErrDenied || ids != nil || requests.Load() != 2 {
		t.Fatal("released projection after grant withdrawal")
	}
	call.Authorize = granted
	call.Entry, err = Parse(server.URL, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Models(t.Context(), call); err != ErrDenied {
		t.Fatal("grant survived destination change")
	}
}

func TestNoRedirect(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		http.Redirect(writer, request, "/other", http.StatusFound)
	}))
	defer server.Close()
	dest, err := Parse(server.URL, true, false)
	if err != nil {
		t.Fatal(err)
	}
	call := ModelsCall{Entry: dest, Authorize: func([32]byte, bool) bool { return true }}
	if _, err := provider.Models(t.Context(), call); err != ErrResponse || requests.Load() != 1 {
		t.Fatal("redirect followed or accepted")
	}
}

func TestResponseLimits(t *testing.T) {
	for _, test := range []struct{ encoding, body string }{
		{"br", `{"data":[]}`},
		{"identity", strings.Repeat(" ", maxRaw) + `{"data":[]}`},
		{"gzip", strings.Repeat(" ", maxDecoded) + `{"data":[]}`},
		{"identity", `{"data":[],"extra":` + strings.Repeat("[", 32) + strings.Repeat("]", 32) + `}`},
	} {
		var body strings.Builder
		if test.encoding == "gzip" {
			compressed := gzip.NewWriter(&body)
			_, _ = io.WriteString(compressed, test.body)
			_ = compressed.Close()
		} else {
			body.WriteString(test.body)
		}
		response := &http.Response{Body: io.NopCloser(strings.NewReader(body.String())), Header: http.Header{"Content-Encoding": {test.encoding}}}
		if _, err := projectModels(response); err != ErrResponse {
			t.Fatalf("accepted invalid %s response", test.encoding)
		}
	}
}
