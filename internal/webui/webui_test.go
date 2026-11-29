package webui

import (
	"mime"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"testing/fstest"
)

func TestBrandAssetContentTypes(t *testing.T) {
	files := fstest.MapFS{
		"site.webmanifest": {Data: []byte(`{"name":"Vandra"}`)},
		"favicon.ico":      {Data: []byte{0, 0, 1, 0}},
		"favicon-auto.svg": {Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)},
	}
	handler := http.FileServerFS(files)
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
