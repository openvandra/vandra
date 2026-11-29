// Package fakemodel serves scripted model APIs for tests.
package fakemodel

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
)

const recordingLimit = 256
const bodyLimit = 32 << 20

type server[T any] struct {
	srv       *httptest.Server
	mu        sync.Mutex
	requests  []T
	unhandled []string
	paths     []string
	clone     func(T) T
	sequence  atomic.Uint64
}

func (s *server[T]) start(t testing.TB, handler http.HandlerFunc) {
	t.Helper()
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.paths = boundedAppend(s.paths, r.Method+" "+r.URL.Path)
		s.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(s.srv.Close)
}

// URL returns the base URL without /v1.
func (s *server[T]) URL() string { return s.srv.URL }

// Requests returns independent copies of the latest model requests.
func (s *server[T]) Requests() []T {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]T, len(s.requests))
	for i, r := range s.requests {
		result[i] = s.clone(r)
	}
	return result
}

// Unhandled returns the latest unknown methods and paths.
func (s *server[T]) Unhandled() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.unhandled)
}

// Paths returns the latest methods and paths, including auxiliary requests.
func (s *server[T]) Paths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.paths)
}

func (s *server[T]) record(r T) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = boundedAppend(s.requests, s.clone(r))
}

func (s *server[T]) unknown(w http.ResponseWriter, r *http.Request, fail func(http.ResponseWriter, int, string)) {
	s.mu.Lock()
	s.unhandled = boundedAppend(s.unhandled, r.Method+" "+r.URL.Path)
	s.mu.Unlock()
	fail(w, http.StatusNotFound, "unknown endpoint")
}

func boundedAppend[T any](items []T, item T) []T {
	if len(items) == recordingLimit {
		copy(items, items[1:])
		items[len(items)-1] = item
		return items
	}
	return append(items, item)
}

func readBody(w http.ResponseWriter, r *http.Request, fail func(http.ResponseWriter, int, string)) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, bodyLimit)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		status := http.StatusBadRequest
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			status = http.StatusRequestEntityTooLarge
		}
		fail(w, status, err.Error())
		return nil, false
	}
	return body, true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func marshal(value any) json.RawMessage {
	b, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return b
}

func chunks(text string, count int) []string {
	runes := []rune(text)
	parts := make([]string, count)
	for i := range parts {
		parts[i] = string(runes[len(runes)*i/count : len(runes)*(i+1)/count])
	}
	return parts
}
