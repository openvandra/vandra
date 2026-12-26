package provideregress

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/broker"
	"github.com/openvandra/vandra/internal/provider"
)

func TestInprocGrantDestination(t *testing.T) {
	template := provider.EndpointModels()
	for _, raw := range []string{"https://example.org", "https://example.org:443", "http://127.0.0.1", "http://127.0.0.1:80", "https://[2001:db8::1]", "http://[::1]:80", "https://EXAMPLE.org:8443/api"} {
		dest, err := Parse(raw, true, false)
		if err != nil {
			t.Fatal(raw, err)
		}
		want, err := dest.Digest(template)
		if err != nil {
			t.Fatal(raw, err)
		}
		if got, err := template.Digest(raw, true); err != nil || got != want {
			t.Error(raw, "grant mismatch", err)
		}
	}
}

func TestInprocReplaceAtCapacity(t *testing.T) {
	host, entry, _, _ := fixture(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	entered := make(chan struct{}, broker.Slots)
	release := make(chan struct{})
	process, err := host.Inproc(provider.Endpoint, func(string, uint64) (provider.View, bool) {
		entered <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return provider.View{}, false
		}
		return provider.View{Destination: entry.Destination.base.String(), Credential: true}, true
	})
	if err != nil {
		t.Fatal(err)
	}
	defer process.Close()
	const calls = 16 * broker.Slots
	done := make(chan error, broker.Slots)
	prepare := func() {
		attempt := Attempt{ID: "try", Agent: "sample", Dialect: "openai.chat", Model: "sample"}
		_, err := process.Prepare(ctx, entry, attempt, "session", []Destination{entry.Destination}, nil, 5*time.Second)
		done <- err
	}
	// Hold all other calls in lookup while replacing each completed call.
	for i := range calls {
		go prepare()
		select {
		case <-entered:
		case err := <-done:
			t.Fatal("premature completion", i, err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if i < broker.Slots-1 {
			continue
		}
		select {
		case release <- struct{}{}:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if err := <-done; err != nil {
			t.Fatal(i, err)
		}
	}
	close(release)
	for range broker.Slots - 1 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestInproc(t *testing.T) {
	host, entry, _, _ := fixture(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+fixtureKey {
			t.Error("missing host credential")
		}
		_, _ = io.WriteString(writer, `{"object":"list","data":[{"id":"sample"}]}`)
	})
	base := entry.Destination.base.String()
	digest, err := entry.Templates[0].Digest(base, true)
	granted, _ := entry.Destination.Digest(entry.Templates[0])
	if err != nil || digest != granted {
		t.Fatal("grant mismatch", err)
	}
	process, err := host.Inproc(provider.Endpoint, func(id string, revision uint64) (provider.View, bool) {
		return provider.View{Destination: base, Credential: true}, id == entry.ID && revision == entry.Revision
	})
	if err != nil {
		t.Fatal(err)
	}
	defer process.Close()
	attempt := Attempt{ID: "try", Agent: "sample", Dialect: "openai.chat", Model: "sample"}
	prepared, err := process.Prepare(t.Context(), entry, attempt, "session", []Destination{entry.Destination}, nil, 0)
	if err != nil || !prepared.Credential || prepared.Destination != base {
		t.Fatal(prepared, err)
	}
	result, err := process.refresh(t.Context(), entry, attempt.Dialect, 0)
	if err != nil {
		t.Fatal(err)
	}
	models, err := DecodeModels(result.raw)
	if err != nil || len(models.Models) != 1 || models.Models[0].ID != "sample" {
		t.Fatal(models, err)
	}
	if _, err = process.refresh(t.Context(), entry, "", 0); err != nil {
		t.Fatal(err)
	}
}

func TestInprocPanic(t *testing.T) {
	host, entry, _, _ := fixture(t, nil)
	process, err := host.Inproc(provider.Bridge, func(string, uint64) (provider.View, bool) { panic("synthetic") })
	if err != nil {
		t.Fatal(err)
	}
	defer process.Close()
	for range 3 {
		if _, err = process.refresh(t.Context(), entry, "", 0); err != broker.ErrUnavailable {
			t.Fatal(err)
		}
	}
	if _, err = process.refresh(t.Context(), entry, "", 0); err != broker.ErrOpen {
		t.Fatal("breaker", err)
	}
}

func TestInprocWithoutFetch(t *testing.T) {
	for _, kind := range []string{provider.ClaudeAccount, provider.Bridge} {
		host, entry, _, _ := fixture(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected network request") })
		entry.Templates = nil
		process, err := host.Inproc(kind, func(string, uint64) (provider.View, bool) {
			return provider.View{Credential: kind == provider.ClaudeAccount, Models: []string{"sample"}, Status: []byte(`{"health":"ok","observed_at_ms":1,"windows":[]}`)}, true
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(process.Close)
		result, err := process.refresh(t.Context(), entry, "anthropic.messages", 0)
		if err != nil {
			t.Fatal(err)
		}
		models, err := DecodeModels(result.raw)
		if err != nil || len(models.Models) != 1 || models.Models[0].ID != "sample" {
			t.Fatal(models, err)
		}
		status, err := process.refresh(t.Context(), entry, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		report, err := DecodeStatus(status.raw, status.updated)
		if err != nil || (report.Health == "ok") != (kind == provider.ClaudeAccount) {
			t.Fatal(report, err)
		}
	}
}
