package webui

import (
	"compress/gzip"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
)

func Handler(files fs.FS) http.Handler {
	assets := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept-Encoding")
		if r.Header.Get("Range") != "" || !acceptsGzip(r.Header.Values("Accept-Encoding")) {
			assets.ServeHTTP(w, r)
			return
		}
		response := &assetResponse{ResponseWriter: w, head: r.Method == http.MethodHead}
		assets.ServeHTTP(response, r)
		if response.gzip != nil {
			_ = response.gzip.Close()
		}
	})
}

func acceptsGzip(headers []string) bool {
	wildcard := false
	for _, header := range headers {
		for coding := range strings.SplitSeq(header, ",") {
			name, parameter, hasParameter := strings.Cut(coding, ";")
			name = strings.ToLower(strings.TrimSpace(name))
			if name != "gzip" && name != "*" {
				continue
			}
			allowed := true
			if hasParameter {
				name, value, found := strings.Cut(parameter, "=")
				quality, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				allowed = found && strings.EqualFold(strings.TrimSpace(name), "q") && err == nil && quality > 0 && quality <= 1
			}
			if name == "gzip" {
				return allowed
			}
			wildcard = wildcard || allowed
		}
	}
	return wildcard
}

type assetResponse struct {
	http.ResponseWriter
	head bool
	gzip *gzip.Writer
}

func (w *assetResponse) WriteHeader(status int) {
	header := w.Header()
	length, _ := strconv.ParseInt(header.Get("Content-Length"), 10, 64)
	mediaType, _, _ := strings.Cut(header.Get("Content-Type"), ";")
	if status == http.StatusOK && length >= 1024 && header.Get("Content-Encoding") == "" && compressibleAsset(mediaType) {
		header.Set("Content-Encoding", "gzip")
		header.Del("Content-Length")
		header.Del("Accept-Ranges")
		if !w.head {
			w.gzip = gzip.NewWriter(w.ResponseWriter)
		}
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *assetResponse) Write(p []byte) (int, error) {
	if w.gzip != nil {
		return w.gzip.Write(p)
	}
	return w.ResponseWriter.Write(p)
}

func compressibleAsset(mediaType string) bool {
	if strings.HasPrefix(mediaType, "text/") {
		return true
	}
	switch mediaType {
	case "application/javascript", "application/json", "application/manifest+json", "application/wasm", "image/svg+xml":
		return true
	}
	return false
}
