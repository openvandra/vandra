package provideregress

import (
	"io"
	"net/http"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/broker"
	"github.com/Bowl42/vandra/internal/provider"
)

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
	if _, err = process.refresh(t.Context(), entry, "", 0); err != broker.ErrUnavailable {
		t.Fatal(err)
	}
}
