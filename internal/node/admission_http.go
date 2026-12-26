package node

import (
	"context"
	"encoding/hex"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/admission"
)

func (a *admissions) hasHTTP() bool {
	for _, v := range a.plugins {
		if v.enabled() && v.plugin.SupportsHTTP() {
			return true
		}
	}
	return false
}

func registerAdmissionHTTP(mux *http.ServeMux, id identity, a *admissions) {
	for _, v := range a.plugins {
		plugin := v.plugin
		if !plugin.SupportsHTTP() {
			continue
		}
		prefix := "/auth/" + plugin.ID() + "/"
		slot := make(chan struct{}, 1)
		mux.HandleFunc(prefix, func(w http.ResponseWriter, r *http.Request) {
			if !v.enabled() {
				http.NotFound(w, r)
				return
			}
			select {
			case slot <- struct{}{}:
				defer func() { <-slot }()
			default:
				http.Error(w, "admission busy", http.StatusServiceUnavailable)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			r = r.WithContext(ctx)
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			if !slices.Contains([]string{"GET", "POST", "OPTIONS"}, r.Method) {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if !strings.HasPrefix(r.URL.Path, prefix) {
				http.NotFound(w, r)
				return
			}
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(3 * time.Second))
			defer func() { _ = http.NewResponseController(w).SetReadDeadline(time.Time{}) }()
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, admission.MaxHTTPBody))
			if err != nil {
				http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
				return
			}
			version := plugin.ConfigurationVersion()
			reply, err := plugin.HTTP(r.Context(), admission.HTTPRequest{Method: r.Method, URI: r.URL.RequestURI(), Host: r.Host, Secure: pairingOverHTTPS(r), RemoteAddr: r.RemoteAddr, Header: admission.BrowserHeaders(r.Header), Body: body})
			if err != nil {
				http.Error(w, "admission unavailable", http.StatusServiceUnavailable)
				return
			}
			if !v.enabled() || !plugin.ConfigurationCurrent(version) {
				http.NotFound(w, r)
				return
			}
			for name, values := range reply.Header {
				w.Header()[name] = values
			}
			w.Header().Set("Cache-Control", "no-store")
			// Public handshake targets are supplied by the Node, never by a plugin.
			w.Header().Set("Vandra-Network", hex.EncodeToString(id.Network[:]))
			w.Header().Set("Vandra-Node", hex.EncodeToString(id.Keypair.Public[:]))
			w.Header().Set("Access-Control-Expose-Headers", "Vandra-Network, Vandra-Node")
			w.WriteHeader(reply.Status)
			_, _ = w.Write(reply.Body)
		})
	}
}
