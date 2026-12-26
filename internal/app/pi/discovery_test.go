package pi

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestModelMovingToNativeConfigurationKeepsOnlyTheNewOffer(t *testing.T) {
	base := []availableModel{{Provider: "native", ID: "one", Name: "New"}}
	extensions := []availableModel{
		{Provider: "native", ID: "one", Name: "Old"},
		{Provider: "other", ID: "one", Name: "Another"},
	}
	catalog := (&Agent{}).catalog(append(base, withoutModels(extensions, base)...))
	if len(catalog.Models) != 2 || catalog.Models[0].Name != "New" || catalog.Models[1].Id != "other/one" {
		t.Fatalf("offered %v", catalog.Models)
	}
}

func TestLongModelIDsCannotSelectAnotherModelByTruncation(t *testing.T) {
	id := strings.Repeat("x", app.MaxOfferedModelID-len("sample/"))
	catalog := (&Agent{}).catalog([]availableModel{
		{Provider: "sample", ID: id + "2", Name: "Long"},
		{Provider: "sample", ID: id, Name: "Short"},
	})
	if len(catalog.Models) != 1 || catalog.Models[0].Name != "Short" || catalog.Models[0].Id != "sample/"+id {
		t.Fatalf("offered %v", catalog.Models)
	}
}

func TestPickerCanStopWaitingForAnotherDiscovery(t *testing.T) {
	a := &Agent{discovering: &discovery{done: make(chan struct{})}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := a.DiscoverModels(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled discovery: %v", err)
	}
}

func TestTypedModelCannotBeAnOption(t *testing.T) {
	a := &Agent{}
	for _, model := range []string{"--no-extensions", "-e"} {
		err := a.Turn(t.Context(), app.SessionRef{Model: model}, app.Prompt{}, &recorder{})
		if err == nil || !strings.Contains(err.Error(), "model ID") {
			t.Fatalf("model %q: %v", model, err)
		}
	}
}
