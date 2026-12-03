package webui

import (
	"compress/gzip"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestBrandAssetContentTypes(t *testing.T) {
	files := fstest.MapFS{
		"site.webmanifest": {Data: []byte(`{"name":"Vandra"}`)},
		"favicon.ico":      {Data: []byte{0, 0, 1, 0}},
		"favicon-auto.svg": {Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)},
	}
	handler := Handler(files)
	for _, tc := range []struct {
		path       string
		mediaTypes []string
	}{
		{"/site.webmanifest", []string{"application/manifest+json"}},
		{"/favicon.ico", []string{"image/vnd.microsoft.icon", "image/x-icon"}},
		{"/favicon-auto.svg", []string{"image/svg+xml"}},
	} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			t.Run(method+tc.path, func(t *testing.T) {
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, httptest.NewRequest(method, tc.path, nil))
				mediaType, _, err := mime.ParseMediaType(response.Header().Get("Content-Type"))
				if response.Code != http.StatusOK || err != nil || !slices.Contains(tc.mediaTypes, mediaType) {
					t.Fatalf("status %d, Content-Type %q, error %v", response.Code, response.Header().Get("Content-Type"), err)
				}
			})
		}
	}
}

func TestAssetCompression(t *testing.T) {
	js := strings.Repeat("console.log('Vandra');\n", 128)
	handler := Handler(fstest.MapFS{"app.js": {Data: []byte(js)}})
	for _, tc := range []struct {
		name, method, accept, byteRange, encoding, body string
		status                                          int
	}{
		{"gzip", http.MethodGet, "br, gzip", "", "gzip", js, http.StatusOK},
		{"identity", http.MethodGet, "gzip;q=0, *;q=1", "", "", js, http.StatusOK},
		{"head", http.MethodHead, "gzip", "", "gzip", "", http.StatusOK},
		{"range", http.MethodGet, "gzip", "bytes=0-6", "", js[:7], http.StatusPartialContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(tc.method, "/app.js", nil)
			request.Header.Set("Accept-Encoding", tc.accept)
			if tc.byteRange != "" {
				request.Header.Set("Range", tc.byteRange)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.status || response.Header().Get("Content-Encoding") != tc.encoding ||
				response.Header().Get("Vary") != "Accept-Encoding" {
				t.Fatalf("status %d, headers %v", response.Code, response.Header())
			}
			var body io.Reader = response.Body
			if tc.method == http.MethodGet && tc.encoding == "gzip" {
				zipped, err := gzip.NewReader(body)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = zipped.Close() }()
				body = zipped
			}
			if data, err := io.ReadAll(body); err != nil || string(data) != tc.body {
				t.Fatalf("unexpected response body (%d bytes): %v", len(data), err)
			}
		})
	}
}
