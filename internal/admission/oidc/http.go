package oidc

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/admission"
)

type response struct {
	header   http.Header
	body     bytes.Buffer
	status   int
	overflow bool
}

func (w *response) Header() http.Header { return w.header }
func (w *response) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *response) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	if len(b) > admission.MaxHTTPBody-w.body.Len() {
		w.overflow = true
		return 0, errors.New("HTTP response too large")
	}
	return w.body.Write(b)
}

func (a *oidcPairing) http(q admission.HTTPRequest, mux *http.ServeMux) (admission.HTTPResponse, error) {
	r, err := http.NewRequest(q.Method, "https://"+q.Host+q.URI, strings.NewReader(string(q.Body)))
	if err != nil {
		return admission.HTTPResponse{}, errors.New("invalid HTTP request")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	r = r.WithContext(ctx)
	r.Header = q.Header
	r.RemoteAddr = q.RemoteAddr
	if q.Secure {
		r.TLS = &tls.ConnectionState{}
	}
	w := &response{header: http.Header{}}
	mux.ServeHTTP(w, r)
	if w.overflow {
		return admission.HTTPResponse{}, errors.New("HTTP response too large")
	}
	// Error replies get the same fixed nosniff header at the Node.
	w.header.Del("X-Content-Type-Options")
	return admission.HTTPResponse{Status: w.status, Header: w.header, Body: w.body.Bytes()}, nil
}
